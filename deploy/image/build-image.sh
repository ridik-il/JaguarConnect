#!/bin/bash
# Build the flashable JaguarConnect image: pinned Raspberry Pi OS Lite base + the offline
# install bundle, installed in an arm64 chroot with install.sh --image.
# Needs root (loop devices, mounts, chroot) and an aarch64 binfmt handler with the F flag;
# run it with sudo on a Debian/Ubuntu host or through build-in-docker.sh (docs/image-build.md).
# --dry-run and --fetch-only are rootless.
# Usage: build-image.sh [--allow-dirty] [--dry-run | --fetch-only] [--work DIR] [--bundle FILE]
set -euo pipefail
# shellcheck source=common.sh
. "$(dirname "${BASH_SOURCE[0]}")/common.sh"

allow_dirty=0 dry=0 fetch_only=0 work="$repo/build" bundle="$repo/dist/jaguarconnect-install.tar.gz"
GROW_MIB=1536      # room for the new kernel and packages before the final shrink
SPARE_MIB=64       # free space left in the shrunk root; first boot grows it to the card
while [ $# -gt 0 ]; do
    case "$1" in
        --allow-dirty) allow_dirty=1 ;;
        --dry-run) dry=1 ;;
        --fetch-only) fetch_only=1 ;;
        --work) work="${2:?--work needs a directory}"; shift ;;
        --bundle) bundle="${2:?--bundle needs a file}"; shift ;;
        *) die "unknown option: $1" ;;
    esac
    shift
done

git_state "$allow_dirty"
img="$work/jaguarconnect.img" mnt="$work/mnt"
name="jaguarconnect-$LABEL-arm64"
out="$repo/dist/$name.img.xz"

if [ "$dry" -eq 1 ]; then
    cat <<PLAN
Image $LABEL (commit $COMMIT, dirty=$DIRTY) -> $out
  1. download $BASE_IMG to $work/cache if absent; verify SHA-256 $BASE_SHA256   [rootless]
  2. check root, aarch64 binfmt (F flag), $bundle against its .sha256, this commit and tree
  3. decompress to $img, grow by $GROW_MIB MiB, grow partition 2 and its ext4
  4. loop-mount root at $mnt and the FAT partition at $mnt/boot/firmware; bind dev, proc, sys
  5. chroot: install.sh --image --kernel $KVER from the bundle (local .debs, holds
     ${HELD[*]}, prebuilt modules + depmod, units enabled, nothing started)
  6. first-boot defaults: hostname jaguarconnect, sshd keys only; cmdline.txt, firstboot,
     userconfig and Imager hooks untouched; deploy tree copied to /opt/jaguarconnect
  7. check kernel8.img and initramfs8 are the $KVER files; record package versions and holds
  8. clean apt caches and lists, SSH host keys (regenerated on first boot), machine-id
  9. shrink root to used + $SPARE_MIB MiB, truncate, xz -> $out, .sha256, .manifest
PLAN
    exit 0
fi

fetch_base "$work"
[ "$fetch_only" -eq 0 ] || exit 0

[ "$(id -u)" -eq 0 ] || die "needs root: use sudo or deploy/image/build-in-docker.sh"
grep -q '^flags:.*F' /proc/sys/fs/binfmt_misc/qemu-aarch64 2>/dev/null \
    || die "no aarch64 binfmt handler with the F flag; see docs/image-build.md"
(cd "$(dirname "$bundle")" && sha256sum -c "$(basename "$bundle").sha256")
bundle_manifest="$(tar -xzOf "$bundle" jaguarconnect-install/MANIFEST)"
if ! grep -qx "commit=$COMMIT" <<<"$bundle_manifest" || ! grep -qx "dirty=$DIRTY" <<<"$bundle_manifest"; then
    die "bundle was built from another commit or tree state; rebuild it with build-bundle.sh"
fi
# A dirty tree can change without the commit changing: compare the files themselves.
tar -xzOf "$bundle" jaguarconnect-install/SHA256SUMS | grep -vE '  (dist/debs/|MANIFEST$)' \
    | (cd "$repo" && sha256sum -c --quiet --strict) || die "bundle differs from the tree; rebuild it with build-bundle.sh"

loops=()
cleanup() {
    umount -R "$mnt" 2>/dev/null || true
    local l
    for l in "${loops[@]}"; do losetup -d "$l" 2>/dev/null || true; done
}
trap cleanup EXIT
attach() { # attach PARTITION-NUMBER: set $dev to a loop device for that partition of $img
    local off size
    read -r off size < <(part "$img" "$1")
    dev="$(losetup --find --show --offset "$off" --sizelimit "$size" "$img")"
    loops+=("$dev")
}
if [ -f /.dockerenv ]; then # container /dev does not get loop nodes created after start
    for i in $(seq 0 63); do [ -e "/dev/loop$i" ] || mknod -m 0660 "/dev/loop$i" b 7 "$i"; done
fi

step "Copy the base image and grow it by $GROW_MIB MiB"
xz -dc "$work/cache/$BASE_IMG" >"$img"
truncate -s "+${GROW_MIB}M" "$img"
echo ', +' | sfdisk --no-reread --no-tell-kernel -q -N 2 "$img"
attach 2
rootdev="$dev"
e2fsck -fy "$rootdev" || [ $? -le 1 ]
resize2fs "$rootdev"

step "Mount root, boot and the API file systems"
mkdir -p "$mnt"
mount "$rootdev" "$mnt"
attach 1
mount "$dev" "$mnt/boot/firmware"
mount --bind /dev "$mnt/dev"
mount --bind /dev/pts "$mnt/dev/pts"
mount -t proc proc "$mnt/proc"
mount -t sysfs sys "$mnt/sys"
mount -t tmpfs tmpfs "$mnt/run"
printf '#!/bin/sh\nexit 101\n' >"$mnt/usr/sbin/policy-rc.d"   # start no services in the chroot
chmod 0755 "$mnt/usr/sbin/policy-rc.d"

step "Install JaguarConnect with install.sh --image"
mkdir -p "$mnt/tmp/jc"
tar -xzf "$bundle" -C "$mnt/tmp/jc"
b=/tmp/jc/jaguarconnect-install
chroot "$mnt" "$b/deploy/install.sh" --image --kernel "$KVER"

step "First-boot and headless defaults"
echo jaguarconnect >"$mnt/etc/hostname"
sed -i -E 's/^(127\.0\.1\.1[[:space:]]+)raspberrypi$/\1jaguarconnect/' "$mnt/etc/hosts"
install -m 0644 "$mnt$b/deploy/etc/sshd-jaguarconnect.conf" "$mnt/etc/ssh/sshd_config.d/10-jaguarconnect.conf"
install -d "$mnt/opt/jaguarconnect"
cp -r "$mnt$b/deploy" "$mnt$b/MANIFEST" "$mnt$b/LICENSE" "$mnt$b/THIRD_PARTY.md" "$mnt/opt/jaguarconnect/"

step "Check the firmware partition boots $KVER"
cmp "$mnt/boot/firmware/kernel8.img" "$mnt/boot/vmlinuz-$KVER" || die "kernel8.img is not $KVER"
cmp "$mnt/boot/firmware/initramfs8" "$mnt/boot/initrd.img-$KVER" || die "initramfs8 is not $KVER"
# shellcheck disable=SC2016 # dpkg-query format, not shell
packages="$(chroot "$mnt" dpkg-query -W -f '${Package}=${Version} ' bluez bluez-alsa-utils \
    libasound2-plugins alsa-utils openssh-server raspberrypi-sys-mods "${HELD[@]}")"
held="$(chroot "$mnt" apt-mark showhold | tr '\n' ' ')"

step "Clean apt caches, SSH host keys and machine-id"
chroot "$mnt" apt-get clean
rm -rf "$mnt/tmp/jc" "$mnt/var/lib/apt/lists/"*
rm -f "$mnt/usr/sbin/policy-rc.d" "$mnt/etc/ssh/ssh_host_"* "$mnt/var/lib/dbus/machine-id" \
    "$mnt/var/cache/debconf/"*-old "$mnt/var/lib/dpkg/"*-old
: >"$mnt/etc/machine-id"   # empty, as in the base image: systemd fills it on first boot
umount -R "$mnt"

step "Shrink the root file system to used + $SPARE_MIB MiB"
e2fsck -fy -E discard "$rootdev" || [ $? -le 1 ]
resize2fs -M "$rootdev"
bs="$(dumpe2fs -h "$rootdev" 2>/dev/null | awk '/^Block size:/ {print $3}')"
blocks="$(dumpe2fs -h "$rootdev" 2>/dev/null | awk '/^Block count:/ {print $3}')"
blocks=$((blocks + SPARE_MIB * 1024 * 1024 / bs))
resize2fs "$rootdev" "$blocks"
cleanup
loops=()
read -r start _ < <(part "$img" 2)
sectors=$((blocks * bs / 512))
echo "start=$((start / 512)), size=$sectors" | sfdisk --no-reread --no-tell-kernel -q -N 2 "$img"
truncate -s $((start + sectors * 512)) "$img"

step "Compress to $out"
extract_size="$(stat -c %s "$img")"
extract_sha256="$(sha256sum "$img" | cut -d' ' -f1)"
xz -T0 -6 -c "$img" >"$out.part"
mv "$out.part" "$out"
rm -f "$img"
(cd "$(dirname "$out")" && sha256sum "$(basename "$out")" >"$(basename "$out").sha256")
cat >"$repo/dist/$name.manifest" <<MANIFEST
label=$LABEL
commit=$COMMIT
dirty=$DIRTY
source_date=$(date -u -d "@$SOURCE_DATE_EPOCH" +%Y-%m-%dT%H:%M:%SZ)
base_image=$BASE_IMG
base_image_sha256=$BASE_SHA256
kernel=$KVER
bundle_sha256=$(cut -d' ' -f1 "$bundle.sha256")
image_xz_sha256=$(cut -d' ' -f1 "$out.sha256")
extract_size=$extract_size
extract_sha256=$extract_sha256
packages=$packages
held=$held
builder=${JC_BUILDER:-host}
binfmt=$(sed -n 's/^interpreter //p' /proc/sys/fs/binfmt_misc/qemu-aarch64)
MANIFEST
cat "$out.sha256"
