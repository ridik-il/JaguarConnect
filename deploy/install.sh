#!/bin/bash
# JaguarConnect installer for stock Raspberry Pi OS Lite arm64 (Bookworm).
# Idempotent: safe to re-run. Usage:
#   sudo ./install.sh [--dry-run] [--binary PATH] [--kernel VERSION]   online (apt, GitHub, DKMS)
#   sudo ./install.sh --offline [--dry-run]   from an unpacked install bundle; no network
#   ./install.sh --image --kernel VERSION     inside an image chroot: enables units, starts nothing
#   sudo ./install.sh --rollback    restore the previous binary and unit set
#   sudo ./install.sh --uninstall   remove units, modules and config; restore what was there before
set -euo pipefail

# Pinned upstream (MIT): https://github.com/oandrew/ipod-gadget
IPOD_GADGET_URL=https://github.com/oandrew/ipod-gadget
IPOD_GADGET_SHA=ece6b7b0b29dacb7be0cf9f6436fc390892969e8

RUNTIME_PACKAGES=(bluez bluez-alsa-utils alsa-utils libasound2-plugins)
BUILD_PACKAGES=(dkms git build-essential linux-headers-rpi-v8)
UNITS=(jaguarconnect-gadget.service jaguarconnect.service bluealsa-aplay-ipod.service
       jaguarconnect-reconnect.service jaguarconnect-reconnect.timer)
DROPIN=bluealsa.service.d/a2dp-sink.conf
MODULES=(g_ipod_audio g_ipod_hid g_ipod_gadget)
OVERLAY="dtoverlay=dwc2,dr_mode=peripheral"
MARK="# added by JaguarConnect"

# JC_TEST_ROOT makes every file path relative to a scratch tree (deploy/test/run.sh only).
root="${JC_TEST_ROOT:-}"
PREV=$root/usr/local/lib/jaguarconnect.prev   # rollback snapshot: previous binary and units
ORIG=$root/usr/local/lib/jaguarconnect.orig   # state before the first install, used by --uninstall
BOOT_CFG=$root/boot/firmware/config.txt
UNIT_DIR=$root/etc/systemd/system
BIN=$root/usr/local/bin/jaguarconnect

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dist="$here/../dist"   # bundle layout: jaguarconnect-linux-arm64, modules/<kernel>/, debs/
dry=0 offline=0 image=0 binary="" kernel="" mode=install
ver="${IPOD_GADGET_SHA:0:7}"

while [ $# -gt 0 ]; do
    case "$1" in
        --dry-run) dry=1 ;;
        --binary) binary="${2:?--binary needs a path}"; shift ;;
        --kernel) kernel="${2:?--kernel needs a version}"; shift ;;
        --offline) offline=1 ;;
        --image) image=1 offline=1 ;;
        --rollback) mode=rollback ;;
        --uninstall) mode=uninstall ;;
        *) echo "unknown option: $1" >&2; exit 2 ;;
    esac
    shift
done

if [ "$image" -eq 1 ] && [ -z "$kernel" ]; then
    echo "--image needs --kernel: uname -r in a chroot is the build host's kernel" >&2
    exit 2
fi
if [ "$offline" -eq 1 ]; then
    # Default to the kernel the bundle carries modules for; the bundle installs that kernel.
    [ -n "$kernel" ] || kernel="$(basename "$(find "$dist/modules" -mindepth 1 -maxdepth 1 -type d 2>/dev/null | head -n1)")"
    [ -n "$binary" ] || binary="$dist/jaguarconnect-linux-arm64"
fi
[ -n "$kernel" ] || kernel="$(uname -r)"

step() { printf '==> %s\n' "$*"; }
run() {
    if [ "$dry" -eq 1 ]; then printf '    + %s\n' "$*"; else "$@"; fi
}
put() { # put FILE TEXT
    if [ "$dry" -eq 1 ]; then printf '    + write %s\n' "$1"; return; fi
    install -d "$(dirname "$1")"
    printf '%s\n' "$2" >"$1"
}
need_root() {
    [ "$dry" -eq 1 ] || [ -n "$root" ] || [ "$(id -u)" -eq 0 ] || { echo "run as root" >&2; exit 1; }
}

preflight() {
    step "Preflight (kernel $kernel)"
    need_root
    [ "$(uname -m)" = aarch64 ] || echo "warning: not aarch64" >&2
    # shellcheck disable=SC1091
    [ "$(. "$root/etc/os-release" 2>/dev/null && echo "${VERSION_CODENAME:-}")" = bookworm ] \
        || echo "warning: not Raspberry Pi OS Bookworm; untested" >&2
    case "$kernel" in
        *+rpt-rpi-v8) ;;
        *) echo "warning: kernel '$kernel' is not a Raspberry Pi rpi-v8 kernel" >&2 ;;
    esac
}

# Saved once, before the first install changes anything; re-runs keep the first record.
record_original() {
    [ ! -d "$ORIG" ] || return 0
    step "Record pre-install state in $ORIG"
    if [ -f "$root/etc/asound.conf" ]; then
        run install -D -m 0644 "$root/etc/asound.conf" "$ORIG/asound.conf"
    fi
    put "$ORIG/bluealsa-aplay.state" "$(systemctl is-enabled bluealsa-aplay.service 2>/dev/null || true)"
}

install_packages() {
    if [ "$offline" -eq 1 ]; then
        step "Install bundled packages from $dist/debs (apt sources ignored: no network)"
        # With no sources, apt can only copy the local .debs (file method). Not --no-download:
        # apt 2.6 then never copies local files and fails ("Pathname ... is not absolute").
        run env DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
            -o Dir::Etc::SourceList=/dev/null -o Dir::Etc::SourceParts=/dev/null \
            "$dist"/debs/*.deb
        # Same list as HELD in deploy/image/common.sh (not shipped in the bundle). The 2712
        # packages are in the bundle too and carry the Zero 2 W DTB and dwc2 overlay.
        local k2712="${kernel%-v8}-2712"
        local held=(linux-image-rpi-v8 linux-headers-rpi-v8 "linux-image-$kernel" "linux-headers-$kernel"
                    linux-image-rpi-2712 linux-headers-rpi-2712 "linux-image-$k2712" "linux-headers-$k2712")
        step "Hold kernel packages so the prebuilt modules keep matching $kernel"
        run apt-mark hold "${held[@]}"
        put "$ORIG/held" "${held[*]}"
        return
    fi
    step "Install packages: ${RUNTIME_PACKAGES[*]} ${BUILD_PACKAGES[*]}"
    run apt-get update
    run env DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        "${RUNTIME_PACKAGES[@]}" "${BUILD_PACKAGES[@]}"
}

create_user() {
    step "Create service user"
    id jaguarconnect >/dev/null 2>&1 || run adduser --system --group --no-create-home jaguarconnect
    run usermod -aG bluetooth,audio jaguarconnect
}

# Prebuilt modules for exactly this kernel win; DKMS is the fallback for any other kernel.
install_modules() {
    local pre="$dist/modules/$kernel" m
    if [ -f "$pre/g_ipod_gadget.ko" ]; then
        step "Install prebuilt ipod-gadget modules for $kernel"
        for m in "${MODULES[@]}"; do
            run install -D -m 0644 "$pre/$m.ko" "$root/lib/modules/$kernel/updates/jaguarconnect/$m.ko"
        done
        run depmod -a "$kernel"
    elif [ "$offline" -eq 1 ]; then
        echo "no prebuilt modules for kernel $kernel in $dist/modules; DKMS needs the network: use the online installer" >&2
        exit 1
    else
        build_gadget_modules
    fi
}

build_gadget_modules() {
    local src="$root/usr/src/ipod-gadget-$ver"
    step "Build ipod-gadget $ver with DKMS for $kernel"
    if [ "$dry" -eq 0 ] && [ ! -d "$root/lib/modules/$kernel/build" ]; then
        echo "kernel headers for $kernel not installed; reboot into the new kernel and re-run install.sh" >&2
        exit 1
    fi
    if [ ! -d "$src" ]; then
        local tmp
        tmp="$(mktemp -d)"
        run git -C "$tmp" init -q
        run git -C "$tmp" fetch -q --depth 1 "$IPOD_GADGET_URL" "$IPOD_GADGET_SHA"
        run git -C "$tmp" checkout -q FETCH_HEAD
        run install -d "$src"
        run cp "$tmp"/gadget/*.c "$tmp"/gadget/*.h "$tmp"/gadget/Makefile "$src"/
        rm -rf "$tmp"
    fi
    if [ "$dry" -eq 1 ]; then
        echo "    + write $src/dkms.conf"
    else
        cat >"$src/dkms.conf" <<DKMS
PACKAGE_NAME="ipod-gadget"
PACKAGE_VERSION="$ver"
MAKE[0]="make -C \${kernel_source_dir} M=\${dkms_tree}/\${PACKAGE_NAME}/\${PACKAGE_VERSION}/build modules"
CLEAN="make -C \${kernel_source_dir} M=\${dkms_tree}/\${PACKAGE_NAME}/\${PACKAGE_VERSION}/build clean"
BUILT_MODULE_NAME[0]="g_ipod_audio"
BUILT_MODULE_NAME[1]="g_ipod_hid"
BUILT_MODULE_NAME[2]="g_ipod_gadget"
DEST_MODULE_LOCATION[0]="/updates/dkms"
DEST_MODULE_LOCATION[1]="/updates/dkms"
DEST_MODULE_LOCATION[2]="/updates/dkms"
AUTOINSTALL="yes"
DKMS
    fi
    [ -n "$(dkms status -m ipod-gadget -v "$ver" 2>/dev/null)" ] || run dkms add -m ipod-gadget -v "$ver"
    run dkms install --force -m ipod-gadget -v "$ver" -k "$kernel"
}

configure_boot() {
    step "Enable dwc2 in peripheral mode in $BOOT_CFG"
    if [ "$dry" -eq 0 ] && grep -qxF "$OVERLAY" "$BOOT_CFG"; then return; fi
    run sh -c "printf '%s\n[all]\n%s\n' '$MARK' '$OVERLAY' >>'$BOOT_CFG'"
}

set_bt_conf() { # key value
    run sed -i -E "s/^[#[:space:]]*($1)[[:space:]]*=.*/\\1 = $2/" "$root/etc/bluetooth/main.conf"
}

# Keep the current binary and units when this run changes the binary or any unit.
snapshot() {
    local u changed=0
    [ -x "$BIN" ] || return 0
    if [ -n "$binary" ] && ! cmp -s "$binary" "$BIN"; then changed=1; fi
    for u in "${UNITS[@]}" "$DROPIN"; do
        cmp -s "$here/systemd/$u" "$UNIT_DIR/$u" || changed=1
    done
    [ "$changed" -eq 1 ] || return 0
    step "Keep previous binary and units in $PREV"
    run rm -rf "$PREV"
    run install -d "$PREV/units/bluealsa.service.d"
    run cp -a "$BIN" "$PREV/jaguarconnect"
    for u in "${UNITS[@]}" "$DROPIN"; do
        if [ -f "$UNIT_DIR/$u" ]; then run cp -a "$UNIT_DIR/$u" "$PREV/units/$u"; fi
    done
}

install_files() {
    local f u
    step "Install scripts, units, and configuration"
    for f in jaguarconnect-pair jaguarconnect-reconnect jaguarconnect-diag; do
        run install -D -m 0755 "$here/bin/$f" "$root/usr/local/sbin/$f"
    done
    snapshot
    for u in "${UNITS[@]}" "$DROPIN"; do
        run install -D -m 0644 "$here/systemd/$u" "$UNIT_DIR/$u"
    done
    run install -D -m 0644 "$here/etc/70-jaguarconnect.rules" "$root/etc/udev/rules.d/70-jaguarconnect.rules"
    run install -D -m 0644 "$here/etc/asound.conf" "$root/etc/asound.conf"
    run install -D -m 0644 "$here/etc/journald-jaguarconnect.conf" \
        "$root/etc/systemd/journald.conf.d/jaguarconnect.conf"
    run install -D -m 0644 "$here/etc/tmpfiles-jaguarconnect.conf" "$root/etc/tmpfiles.d/jaguarconnect.conf"
    run systemd-tmpfiles --create "$root/etc/tmpfiles.d/jaguarconnect.conf"
    step "Bluetooth: auto power-on, 180 s discoverable and pairable timeouts"
    set_bt_conf AutoEnable true
    set_bt_conf DiscoverableTimeout 180
    set_bt_conf PairableTimeout 180
    if [ -n "$binary" ]; then
        run install -D -m 0755 "$binary" "$BIN"
    elif [ ! -x "$BIN" ]; then
        echo "note: /usr/local/bin/jaguarconnect is missing; pass --binary PATH" >&2
    fi
}

enable_services() {
    step "Enable services (no start; reboot to apply the dwc2 overlay)"
    [ "$image" -eq 1 ] || run systemctl daemon-reload
    run systemctl disable bluealsa-aplay.service
    run systemctl enable bluetooth.service bluealsa.service jaguarconnect-gadget.service \
        bluealsa-aplay-ipod.service jaguarconnect.service jaguarconnect-reconnect.timer
}

do_install() {
    preflight
    record_original
    install_packages
    create_user
    install_modules
    configure_boot
    install_files
    enable_services
    if [ "$image" -eq 1 ]; then
        step "Done (image mode). Units are enabled and start on the first boot."
    else
        step "Done. Reboot, then pair: sudo jaguarconnect-pair. See INSTALLATION.md."
    fi
}

do_rollback() {
    need_root
    if [ "$dry" -eq 0 ] && [ ! -x "$PREV/jaguarconnect" ]; then
        echo "no previous version in $PREV" >&2
        exit 1
    fi
    step "Restore previous binary and units from $PREV"
    run install -m 0755 "$PREV/jaguarconnect" "$BIN"
    run cp -a "$PREV/units/." "$UNIT_DIR/"
    run systemctl daemon-reload
    run systemctl restart jaguarconnect.service bluealsa-aplay-ipod.service
}

do_uninstall() {
    local f u d held=()
    need_root
    step "Stop and remove units"
    run systemctl disable --now "${UNITS[@]}" || true
    for u in "${UNITS[@]}" "$DROPIN"; do run rm -f "$UNIT_DIR/$u"; done
    [ ! -d "$UNIT_DIR/bluealsa.service.d" ] || run rmdir --ignore-fail-on-non-empty "$UNIT_DIR/bluealsa.service.d"
    if [ "$(cat "$ORIG/bluealsa-aplay.state" 2>/dev/null)" = enabled ]; then
        run systemctl enable bluealsa-aplay.service
    fi
    run systemctl daemon-reload
    step "Remove ipod-gadget modules"
    if command -v dkms >/dev/null; then run dkms remove "ipod-gadget/$ver" --all || true; fi
    run rm -rf "$root/usr/src/ipod-gadget-$ver"
    for d in "$root"/lib/modules/*/updates/jaguarconnect; do
        [ -d "$d" ] || continue
        run rm -rf "$d"
        run depmod -a "$(basename "$(dirname "$(dirname "$d")")")"
    done
    if [ -f "$ORIG/held" ]; then
        read -r -a held <"$ORIG/held"
        step "Release kernel holds: ${held[*]}"
        run apt-mark unhold "${held[@]}"
    fi
    step "Remove scripts, binary and configuration"
    for f in jaguarconnect-pair jaguarconnect-reconnect jaguarconnect-diag; do
        run rm -f "$root/usr/local/sbin/$f"
    done
    run rm -f "$BIN"
    if [ -f "$ORIG/asound.conf" ]; then
        run install -m 0644 "$ORIG/asound.conf" "$root/etc/asound.conf"
    else
        run rm -f "$root/etc/asound.conf"
    fi
    run rm -f "$root/etc/udev/rules.d/70-jaguarconnect.rules" \
        "$root/etc/systemd/journald.conf.d/jaguarconnect.conf" "$root/etc/tmpfiles.d/jaguarconnect.conf"
    run sed -i "\\|^$MARK\$|,\\|^$OVERLAY\$|d" "$BOOT_CFG"
    run rm -rf "$PREV" "$ORIG"
    step "Done. Kept: /var/lib/jaguarconnect (traces), the jaguarconnect user, packages, Bluetooth bonds and main.conf timeouts. Reboot to drop the overlay."
}

case "$mode" in
    install) do_install ;;
    rollback) do_rollback ;;
    uninstall) do_uninstall ;;
esac
