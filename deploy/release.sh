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

# Peak use in MiB. Bundle: the raw base image, .debs and archive. Image: the grown copy of
# the base image, the bundle, the output and the build container.
need=5000; [ "$skip_image" -eq 0 ] || need=3000
mkdir -p "$work"
free="$(df --output=avail -BM "$work" | tail -n1 | tr -dc 0-9)"
[ "$free" -ge "$need" ] || die "needs $need MiB free in $work, has $free MiB; $dist/old can be deleted"

check_modules "$dist/modules/$KVER" "$KVER" || die "stale or damaged modules: run deploy/kernel/build-modules.sh"

step "Move the previous build's files to $dist/old"
mkdir -p "$dist/old"
for f in "$dist"/jaguarconnect-*-arm64.{img.xz,img.xz.sha256,manifest,rpi-imager-manifest} \
    "$dist"/jaguarconnect-install.tar.gz{,.sha256} "$dist"/{SHA256SUMS,manifest.json}; do
    [ ! -e "$f" ] || mv -f "$f" "$dist/old/"
done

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
FACTS="$facts" VERSION="$LABEL" SKIP_IMAGE="$skip_image" DIRTY="$DIRTY" KVER="$KVER" KPKG="$KPKG" HELD="${HELD[*]}" \
BUILT="$(date -u +%Y-%m-%dT%H:%M:%SZ)" GO="$(go env GOVERSION)" DIST="$dist" \
python3 -I - "${artifacts[@]}" <<'PY'
import json, os, re, sys
env = os.environ
facts = dict(l.split("=", 1) for l in env["FACTS"].splitlines() if "=" in l)
installed = dict(p.split("=", 1) for p in facts.get("packages", "").split())
pins = dict(p.split("=", 1) for p in facts.get("apt_pins", "").split())

# BUILDINFO: "key: value" lines, one "patch: <file> <sha256>" line per patch, module checksums
info = open(env["DIST"] + "/modules/" + env["KVER"] + "/BUILDINFO").read()
build = dict(re.findall(r"^(vermagic|headers package|kernel compiler|gcc): (.+)$", info, re.M))
modules = {
    "kernel": env["KVER"],
    **build,
    "source": " ".join(re.search(r"^ipod-gadget: (\S+) (\S+)$", info, re.M).groups()),
    "patches": dict(re.findall(r"^patch: (\S+) ([0-9a-f]{64})$", info, re.M)),
    "files": {name: sha for sha, name in re.findall(r"^\s+([0-9a-f]{64})\s+(\S+\.ko)$", info, re.M)},
}

sums = dict(reversed(l.split("  ", 1)) for l in open(env["DIST"] + "/SHA256SUMS").read().splitlines())
artifacts = {a: {"sha256": sums[a], "size": os.path.getsize(os.path.join(env["DIST"], a))}
             for a in sys.argv[1:]}
if env["SKIP_IMAGE"] == "0":  # what Raspberry Pi Imager checks after writing
    artifacts[sys.argv[-1]].update(extract_size=int(facts["extract_size"]), extract_sha256=facts["extract_sha256"])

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
        "ipod-gadget": modules["source"].split()[1],
    },
}
with open(env["DIST"] + "/manifest.json", "w") as f:
    json.dump(manifest, f, indent=2)
    f.write("\n")
PY
(cd "$dist" && sha256sum -c SHA256SUMS)
