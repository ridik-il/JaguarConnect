# Pinned inputs and helpers shared by the image, bundle, release and kernel-module scripts.
# Source this file; do not run it.
# shellcheck shell=bash disable=SC2034  # variables are used by the scripts that source this

VERSION=v0.1.0-rc1
BASE_IMG=2025-05-13-raspios-bookworm-arm64-lite.img.xz
BASE_URL=https://downloads.raspberrypi.com/raspios_lite_arm64/images/raspios_lite_arm64-2025-05-13/$BASE_IMG
BASE_SHA256=62d025b9bc7ca0e1facfec74ae56ac13978b6745c58177f081d39fbb8041ed45
KVER=6.12.119+rpt-rpi-v8
KPKG=1:6.12.119-1+rpt1
K2712="${KVER%-v8}-2712"   # the Pi 5 kernel, also in the base image
# Exact versions installed on top of the base image; apt adds the missing dependencies.
# The 2712 packages are pinned and held too: linux-image-rpi-2712 ships DTBs and overlays
# (bcm2710-rpi-zero-2-w.dtb, dwc2.dtbo), and the firmware hook copies the newest kernel's
# set to /boot/firmware on upgrade.
APT_PINS=("linux-image-rpi-v8=$KPKG" "linux-headers-rpi-v8=$KPKG"
          "linux-image-rpi-2712=$KPKG" "linux-headers-rpi-2712=$KPKG"
          bluez-alsa-utils=4.0.0-2 libasound2-plugins=1.2.7.1-1)
HELD=(linux-image-rpi-v8 linux-headers-rpi-v8 "linux-image-$KVER" "linux-headers-$KVER"
      linux-image-rpi-2712 linux-headers-rpi-2712 "linux-image-$K2712" "linux-headers-$K2712")
MODULES=(g_ipod_audio g_ipod_hid g_ipod_gadget)
IPOD_GADGET_URL=https://github.com/oandrew/ipod-gadget
IPOD_GADGET_SHA=ece6b7b0b29dacb7be0cf9f6436fc390892969e8

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

die() { echo "error: $*" >&2; exit 1; }
step() { printf '==> %s\n' "$*"; }

# git_state ALLOW_DIRTY: set COMMIT, DIRTY (0/1) and LABEL; refuse a dirty tree unless allowed.
git_state() {
    local g=(git -c "safe.directory=$repo" -C "$repo")
    COMMIT="$("${g[@]}" rev-parse HEAD)"
    DIRTY=0
    [ -z "$("${g[@]}" status --porcelain)" ] || DIRTY=1
    if [ "$DIRTY" -eq 1 ] && [ "$1" -eq 0 ]; then
        die "git tree is dirty; commit first or pass --allow-dirty (marks the build dev)"
    fi
    LABEL="$VERSION"
    [ "$DIRTY" -eq 0 ] || LABEL="$VERSION-dev"
    SOURCE_DATE_EPOCH="$("${g[@]}" log -1 --format=%ct)"
    export SOURCE_DATE_EPOCH
}

# fetch_base WORK: download the base image once into WORK/cache and verify it. Rootless.
fetch_base() {
    local f="$1/cache/$BASE_IMG"
    mkdir -p "$1/cache"
    if [ ! -f "$f" ]; then
        step "Download $BASE_IMG"
        curl -fL --retry 3 -o "$f.part" "$BASE_URL"
        mv "$f.part" "$f"
    fi
    step "Verify SHA-256 of $BASE_IMG"
    echo "$BASE_SHA256  $f" | sha256sum -c - || die "checksum mismatch: delete $f and retry"
}

# part IMG N: print "OFFSET SIZE" in bytes of partition N of a raw image.
part() {
    local s z
    read -r s z < <(sfdisk -d "$1" | awk -v dev="$1$2" '$1 == dev { gsub(/,/, ""); print $4, $6 }')
    echo "$((s * 512)) $((z * 512))"   # shell arithmetic: awk prints large products as 3.8e+09
}

# unpack_base WORK: decompress the verified base image once to WORK/base.img (read-only use).
unpack_base() {
    [ -f "$1/base.img" ] || { step "Decompress base image"; xz -dc "$1/cache/$BASE_IMG" >"$1/base.img.part"; mv "$1/base.img.part" "$1/base.img"; }
}
