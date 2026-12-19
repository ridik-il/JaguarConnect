#!/bin/bash
# Build the offline install bundle dist/jaguarconnect-install.tar.gz. Rootless.
# The .debs are what the pinned packages need on top of the pinned base image: apt resolves
# them against the base image's own dpkg status, sources and keys (read with debugfs).
# Usage: deploy/bundle/build-bundle.sh [--allow-dirty] [--dry-run] [--work DIR]
set -euo pipefail
# shellcheck source=../image/common.sh
. "$(dirname "${BASH_SOURCE[0]}")/../image/common.sh"

allow_dirty=0 dry=0 work="$repo/build"
while [ $# -gt 0 ]; do
    case "$1" in
        --allow-dirty) allow_dirty=1 ;;
        --dry-run) dry=1 ;;
        --work) work="${2:?--work needs a directory}"; shift ;;
        *) die "unknown option: $1" ;;
    esac
    shift
done

out="$repo/dist/jaguarconnect-install.tar.gz"
bin="$repo/dist/jaguarconnect-linux-arm64"
mods="$repo/dist/modules/$KVER"
git_state "$allow_dirty"

if [ "$dry" -eq 1 ]; then
    cat <<PLAN
Bundle $LABEL (commit $COMMIT, dirty=$DIRTY) -> $out
  1. check $bin: .sha256, aarch64, built from this commit; check ${MODULES[*]} in $mods
     against BUILDINFO, and BUILDINFO against deploy/pins.sh and deploy/kernel/patches
  2. download $BASE_IMG to $work/cache if absent; verify SHA-256 $BASE_SHA256
  3. read dpkg status, apt sources and keys from the base image (debugfs, no mount)
  4. apt-get --download-only (arm64, base package set): ${APT_PINS[*]}
  5. stage deploy/{install.sh,pins.sh,bin,etc,systemd,kernel/patches}, dist/{binary,modules/$KVER,debs}, MANIFEST, SHA256SUMS
  6. write $out (reproducible tar: sorted, mtime=$SOURCE_DATE_EPOCH, root owner) and $out.sha256
PLAN
    exit 0
fi

step "Check inputs"
(cd "$(dirname "$bin")" && sha256sum -c "$(basename "$bin").sha256")
check_binary "$bin"
check_modules "$mods" "$KVER" || die "stale or damaged modules: run deploy/kernel/build-modules.sh"

fetch_base "$work"
unpack_base "$work"

step "Read the base image's package state"
apt="$work/apt" stage="$work/stage" top=jaguarconnect-install
rm -rf "$apt" "$stage"
mkdir -p "$apt/etc/apt/apt.conf.d" "$apt/etc/apt/preferences.d" "$apt/var/lib/dpkg" \
    "$apt/var/lib/apt/lists/partial" "$stage/$top/dist/debs/partial"
rootfs="$work/base.img?offset=$(part "$work/base.img" 2 | cut -d' ' -f1)"
debugfs -R "dump /var/lib/dpkg/status $apt/var/lib/dpkg/status" "$rootfs" 2>/dev/null
debugfs -R "dump /etc/apt/sources.list $apt/etc/apt/sources.list" "$rootfs" 2>/dev/null
debugfs -R "rdump /etc/apt/sources.list.d /etc/apt/trusted.gpg.d $apt/etc/apt" "$rootfs" 2>/dev/null
[ -s "$apt/var/lib/dpkg/status" ] || die "could not read dpkg status from the base image"
cat >"$apt/apt.conf" <<CONF
Dir "$apt/";
Dir::State::status "$apt/var/lib/dpkg/status";
Dir::Cache::archives "$stage/$top/dist/debs/";
APT::Architecture "arm64";
APT::Architectures { "arm64"; };
APT::Install-Recommends "false";
Acquire::Languages "none";
Debug::NoLocking "true";
CONF
export APT_CONFIG="$apt/apt.conf"

step "Download pinned packages and missing dependencies: ${APT_PINS[*]}"
apt-get -q update
apt-get -q -y --download-only install "${APT_PINS[@]}"
rm -rf "$stage/$top/dist/debs/partial" "$stage/$top/dist/debs/lock"
# apt names files with the epoch as "1%3a"; apt-get install <path> URL-decodes that and then
# cannot find the file. Drop the epoch from the name (apt reads versions from the package).
for f in "$stage/$top"/dist/debs/*%3a*.deb; do
    [ -e "$f" ] && mv "$f" "$(dirname "$f")/$(basename "$f" | sed 's/_[0-9]*%3a/_/')"
done

step "Stage the bundle"
s="$stage/$top"
mkdir -p "$s/deploy/kernel" "$s/dist/modules/$KVER"
cp -r "$repo/deploy/kernel/patches" "$s/deploy/kernel/"
cp -r "$repo/deploy/install.sh" "$repo/deploy/pins.sh" "$repo/deploy/bin" "$repo/deploy/etc" "$repo/deploy/systemd" "$s/deploy/"
cp "$repo/LICENSE" "$repo/THIRD_PARTY.md" "$s/"
cp "$bin" "$s/dist/"
for m in "${MODULES[@]}"; do cp "$mods/$m.ko" "$s/dist/modules/$KVER/"; done
cp "$mods/BUILDINFO" "$s/dist/modules/$KVER/"
{
    echo "label=$LABEL"
    echo "commit=$COMMIT"
    echo "dirty=$DIRTY"
    echo "source_date=$(date -u -d "@$SOURCE_DATE_EPOCH" +%Y-%m-%dT%H:%M:%SZ)"
    echo "base_image=$BASE_IMG"
    echo "base_image_sha256=$BASE_SHA256"
    echo "kernel=$KVER"
    echo "apt_pins=${APT_PINS[*]}"
    echo "debs=$(find "$s/dist/debs" -name '*.deb' | wc -l)"
} >"$s/MANIFEST"
(cd "$s" && find . -type f -printf '%P\n' | LC_ALL=C sort | xargs sha256sum >"$stage/SHA256SUMS")
mv "$stage/SHA256SUMS" "$s/SHA256SUMS"

step "Write $out"
tar --sort=name --mtime="@$SOURCE_DATE_EPOCH" --owner=0 --group=0 --numeric-owner \
    -C "$stage" -cf - "$top" | gzip -n -9 >"$out"
step "Check the bundle listing"
listing="$(tar -tzf "$out")"
for f in LICENSE THIRD_PARTY.md MANIFEST SHA256SUMS deploy/install.sh deploy/pins.sh \
    deploy/kernel/patches/README.md "dist/$(basename "$bin")" \
    "dist/modules/$KVER/BUILDINFO" "${MODULES[@]/%/.ko}"; do
    case "$f" in *.ko) f="dist/modules/$KVER/$f" ;; esac
    grep -qx "$top/$f" <<<"$listing" || die "bundle lacks $f"
done
(cd "$(dirname "$out")" && sha256sum "$(basename "$out")" >"$(basename "$out").sha256")
# Intermediate output; the verified download in $work/cache is kept.
rm -rf "$stage" "$apt" "$work/base.img"
cat "$out.sha256"
echo "label $LABEL, $(du -h "$out" | cut -f1)"
