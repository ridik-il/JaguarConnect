#!/bin/bash
# Build a release candidate: arm64 binary, offline bundle, image, then dist/SHA256SUMS and
# dist/manifest.json. The image step runs a privileged container (build-in-docker.sh).
# Usage: deploy/release.sh [--allow-dirty] [--skip-image] [--work DIR]
set -euo pipefail
# shellcheck source=image/common.sh
. "$(dirname "${BASH_SOURCE[0]}")/image/common.sh"

allow_dirty=0 skip_image=0 work="$repo/build"
while [ $# -gt 0 ]; do
    case "$1" in
        --allow-dirty) allow_dirty=1 ;;
        --skip-image) skip_image=1 ;;
        --work) work="${2:?--work needs a directory}"; shift ;;
        *) die "unknown option: $1" ;;
    esac
    shift
done
git_state "$allow_dirty"
flags=(--work "$work")
[ "$allow_dirty" -eq 0 ] || flags+=(--allow-dirty)

dist="$repo/dist"
image="jaguarconnect-$LABEL-arm64.img.xz"
artifacts=(jaguarconnect-linux-arm64 jaguarconnect-install.tar.gz)

step "Build the arm64 binary"
make -C "$repo" build-arm64
"$repo/deploy/bundle/build-bundle.sh" "${flags[@]}"
if [ "$skip_image" -eq 0 ]; then
    "$repo/deploy/image/build-in-docker.sh" "${flags[@]}"
    artifacts+=("$image")
fi

step "Write $dist/SHA256SUMS"
(cd "$dist" && sha256sum "${artifacts[@]}" > SHA256SUMS)

step "Write $dist/manifest.json"
# Build facts come from the manifest build-image.sh wrote; with --skip-image, from the
# bundle's MANIFEST (same keys, no installed-package list).
if [ "$skip_image" -eq 0 ]; then
    facts="$(cat "$dist/jaguarconnect-$LABEL-arm64.manifest")"
else
    facts="$(tar -xzOf "$dist/jaguarconnect-install.tar.gz" jaguarconnect-install/MANIFEST)"
fi
FACTS="$facts" VERSION="$LABEL" SKIP_IMAGE="$skip_image" DIRTY="$DIRTY" KPKG="$KPKG" HELD="${HELD[*]}" \
BUILT="$(date -u +%Y-%m-%dT%H:%M:%SZ)" GO="$(go env GOVERSION)" DIST="$dist" \
python3 -I - "${artifacts[@]}" <<'PY'
import glob, json, os, re, sys
env = os.environ
facts = dict(l.split("=", 1) for l in env["FACTS"].splitlines() if "=" in l)
installed = dict(p.split("=", 1) for p in facts.get("packages", "").split())
pins = dict(p.split("=", 1) for p in facts.get("apt_pins", "").split())

modules, gadget = {}, None
for info in sorted(glob.glob(env["DIST"] + "/modules/*/BUILDINFO")):
    text = open(info).read()
    kver = os.path.basename(os.path.dirname(info))
    modules[kver] = {m[1]: m[0] for m in re.findall(r"^\s+([0-9a-f]{64})\s+(\S+\.ko)$", text, re.M)}
    gadget = re.search(r"^ipod-gadget: (\S+) ([0-9a-f]{40})$", text, re.M).group(2)

sums = dict(reversed(l.split("  ", 1)) for l in open(env["DIST"] + "/SHA256SUMS").read().splitlines())
artifacts = {a: {"sha256": sums[a], "size": os.path.getsize(os.path.join(env["DIST"], a))}
             for a in sys.argv[1:]}

manifest = {
    "version": env["VERSION"],
    "commit": facts["commit"],
    "dirty": env["DIRTY"] == "1",
    "built_utc": env["BUILT"],
    "go": env["GO"],
    "base_image": {"name": facts["base_image"], "sha256": facts["base_image_sha256"]},
    "kernel": facts["kernel"],
    # versions read from the built image; with --skip-image only the pins are known
    "held": ({p: installed[p] for p in env["HELD"].split()} if env["SKIP_IMAGE"] == "0"
             else {p: env["KPKG"] + " pinned (not verified, no image)" for p in env["HELD"].split()}),
    "modules": modules,
    "artifacts": artifacts,
    "pins": {
        "bluez": installed.get("bluez", "5.66 (base image package)"),
        "bluez-alsa-utils": installed.get("bluez-alsa-utils", pins.get("bluez-alsa-utils")),
        "libasound2-plugins": installed.get("libasound2-plugins", pins.get("libasound2-plugins")),
        "ipod-gadget": gadget,
    },
}
with open(env["DIST"] + "/manifest.json", "w") as f:
    json.dump(manifest, f, indent=2)
    f.write("\n")
PY
(cd "$dist" && sha256sum -c SHA256SUMS)
