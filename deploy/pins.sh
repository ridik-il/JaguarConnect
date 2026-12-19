# Pins and checks shared by install.sh and the build scripts. Shipped in the bundle and in
# /opt/jaguarconnect, so every install path uses the same kernel, module sources and patches.
# Source this file; do not run it.
# shellcheck shell=bash disable=SC2034  # variables are used by the scripts that source this

KVER=6.12.119+rpt-rpi-v8
KPKG=1:6.12.119-1+rpt1
K2712="${KVER%-v8}-2712"   # the Pi 5 kernel, also in the base image
# The 2712 packages are held too: linux-image-rpi-2712 ships DTBs and overlays
# (bcm2710-rpi-zero-2-w.dtb, dwc2.dtbo), and the firmware hook copies the newest kernel's
# set to /boot/firmware on upgrade.
HELD=(linux-image-rpi-v8 linux-headers-rpi-v8 "linux-image-$KVER" "linux-headers-$KVER"
      linux-image-rpi-2712 linux-headers-rpi-2712 "linux-image-$K2712" "linux-headers-$K2712")

# Upstream (MIT repository, GPL modules): https://github.com/oandrew/ipod-gadget
IPOD_GADGET_URL=https://github.com/oandrew/ipod-gadget
IPOD_GADGET_SHA=ece6b7b0b29dacb7be0cf9f6436fc390892969e8
MODULES=(g_ipod_audio g_ipod_hid g_ipod_gadget)
PATCH_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/kernel/patches"

# patch_lines: one "patch: <file> <sha256>" line per kernel patch, in the order they apply
# (the same lines as in BUILDINFO). Fails if there are none.
patch_lines() {
    local f LC_ALL=C
    for f in "$PATCH_DIR"/*.patch; do
        [ -f "$f" ] || { echo "no kernel patches in $PATCH_DIR" >&2; return 1; }
        echo "patch: $(basename "$f") $(sha256sum "$f" | cut -d' ' -f1)"
    done
}

# check_modules DIR KERNEL: DIR's prebuilt modules are intact, built for KERNEL on aarch64,
# and from the pinned commit with exactly the current patches.
check_modules() {
    local info="$1/BUILDINFO" want m
    [ -f "$info" ] || { echo "missing $info" >&2; return 1; }
    want="$(patch_lines)" || return 1
    grep -qxF "kernel: $2" "$info" || { echo "$info: not built for kernel $2" >&2; return 1; }
    grep -qxF "ipod-gadget: $IPOD_GADGET_URL $IPOD_GADGET_SHA" "$info" \
        || { echo "$info: not built from ipod-gadget $IPOD_GADGET_SHA" >&2; return 1; }
    [ "$(grep '^patch: ' "$info")" = "$want" ] \
        || { echo "$info: patches differ from $PATCH_DIR; rebuild the modules" >&2; return 1; }
    for m in "${MODULES[@]}"; do
        [ -f "$1/$m.ko" ] || { echo "missing $1/$m.ko" >&2; return 1; }
        grep -qE "^ *$(sha256sum "$1/$m.ko" | cut -d' ' -f1)  $m\.ko\$" "$info" \
            || { echo "$1/$m.ko: checksum differs from BUILDINFO" >&2; return 1; }
        LC_ALL=C grep -aqE "vermagic=${2//+/\\+} ([ -~]+ )?aarch64" "$1/$m.ko" \
            || { echo "$1/$m.ko: not an aarch64 module for kernel $2" >&2; return 1; }
    done
}

# is_arm64 FILE: FILE is a 64-bit little-endian ELF for aarch64 (e_machine 183).
is_arm64() {
    [ "$(od -An -tx1 -N6 "$1" 2>/dev/null | tr -d ' ')" = 7f454c460201 ] \
        && [ "$(od -An -tx1 -j18 -N2 "$1" | tr -d ' ')" = b700 ]
}
