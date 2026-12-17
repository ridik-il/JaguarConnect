#!/bin/bash
# JaguarConnect installer for stock Raspberry Pi OS Lite arm64 (Bookworm).
# Idempotent: safe to re-run. Usage:
#   sudo ./install.sh [--dry-run] [--binary PATH] [--kernel VERSION]
#   sudo ./install.sh --rollback    restore the previous binary and unit set
#   sudo ./install.sh --uninstall   remove units, DKMS module and config
set -euo pipefail

# Pinned upstream (MIT): https://github.com/oandrew/ipod-gadget
IPOD_GADGET_URL=https://github.com/oandrew/ipod-gadget
IPOD_GADGET_SHA=ece6b7b0b29dacb7be0cf9f6436fc390892969e8

PACKAGES=(bluez bluez-alsa-utils alsa-utils libasound2-plugins dkms git
          build-essential linux-headers-rpi-v8)
UNITS=(jaguarconnect-gadget.service jaguarconnect.service bluealsa-aplay-ipod.service
       jaguarconnect-reconnect.service jaguarconnect-reconnect.timer)
PREV=/usr/local/lib/jaguarconnect.prev
BOOT_CFG=/boot/firmware/config.txt
OVERLAY="dtoverlay=dwc2,dr_mode=peripheral"

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
dry=0 binary="" kernel="$(uname -r)" mode=install
ver="${IPOD_GADGET_SHA:0:7}"

while [ $# -gt 0 ]; do
    case "$1" in
        --dry-run) dry=1 ;;
        --binary) binary="${2:?--binary needs a path}"; shift ;;
        --kernel) kernel="${2:?--kernel needs a version}"; shift ;;
        --rollback) mode=rollback ;;
        --uninstall) mode=uninstall ;;
        *) echo "unknown option: $1" >&2; exit 2 ;;
    esac
    shift
done

step() { printf '==> %s\n' "$*"; }
run() {
    if [ "$dry" -eq 1 ]; then printf '    + %s\n' "$*"; else "$@"; fi
}
need_root() {
    [ "$dry" -eq 1 ] || [ "$(id -u)" -eq 0 ] || { echo "run as root" >&2; exit 1; }
}

preflight() {
    step "Preflight (kernel $kernel)"
    need_root
    [ "$(uname -m)" = aarch64 ] || echo "warning: not aarch64" >&2
    # shellcheck disable=SC1091
    [ "$(. /etc/os-release && echo "${VERSION_CODENAME:-}")" = bookworm ] \
        || echo "warning: not Raspberry Pi OS Bookworm; untested" >&2
    case "$kernel" in
        *+rpt-rpi-v8) ;;
        *) echo "warning: kernel '$kernel' is not a Raspberry Pi rpi-v8 kernel" >&2 ;;
    esac
}

install_packages() {
    step "Install packages: ${PACKAGES[*]}"
    run apt-get update
    run env DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends "${PACKAGES[@]}"
}

create_user() {
    step "Create service user"
    id jaguarconnect >/dev/null 2>&1 || run adduser --system --group --no-create-home jaguarconnect
    run usermod -aG bluetooth,audio jaguarconnect
}

build_gadget_modules() {
    local src="/usr/src/ipod-gadget-$ver"
    step "Build ipod-gadget $ver with DKMS for $kernel"
    if [ "$dry" -eq 0 ] && [ ! -d "/lib/modules/$kernel/build" ]; then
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
    run sh -c "printf '\n[all]\n%s\n' '$OVERLAY' >>'$BOOT_CFG'"
}

set_bt_conf() { # key value
    run sed -i -E "s/^[#[:space:]]*($1)[[:space:]]*=.*/\\1 = $2/" /etc/bluetooth/main.conf
}

# Keep the current binary and unit set when a different binary is about to replace it.
snapshot() {
    [ -n "$binary" ] || return 0
    [ -x /usr/local/bin/jaguarconnect ] || return 0
    if cmp -s "$binary" /usr/local/bin/jaguarconnect; then return 0; fi
    step "Keep previous binary and units in $PREV"
    run rm -rf "$PREV"
    run install -d "$PREV/units"
    run cp -a /usr/local/bin/jaguarconnect "$PREV/jaguarconnect"
    local u
    for u in "${UNITS[@]}"; do
        if [ -f "/etc/systemd/system/$u" ]; then run cp -a "/etc/systemd/system/$u" "$PREV/units/"; fi
    done
}

install_files() {
    local f u
    step "Install scripts, units, and configuration"
    for f in jaguarconnect-pair jaguarconnect-reconnect jaguarconnect-diag; do
        run install -D -m 0755 "$here/bin/$f" "/usr/local/sbin/$f"
    done
    snapshot
    for u in "${UNITS[@]}"; do
        run install -D -m 0644 "$here/systemd/$u" "/etc/systemd/system/$u"
    done
    run install -D -m 0644 "$here/systemd/bluealsa.service.d/a2dp-sink.conf" \
        /etc/systemd/system/bluealsa.service.d/a2dp-sink.conf
    run install -D -m 0644 "$here/etc/70-jaguarconnect.rules" /etc/udev/rules.d/70-jaguarconnect.rules
    run install -D -m 0644 "$here/etc/asound.conf" /etc/asound.conf
    run install -D -m 0644 "$here/etc/journald-jaguarconnect.conf" \
        /etc/systemd/journald.conf.d/jaguarconnect.conf
    run install -D -m 0644 "$here/etc/tmpfiles-jaguarconnect.conf" /etc/tmpfiles.d/jaguarconnect.conf
    run systemd-tmpfiles --create /etc/tmpfiles.d/jaguarconnect.conf
    step "Bluetooth: auto power-on, 180 s discoverable and pairable timeouts"
    set_bt_conf AutoEnable true
    set_bt_conf DiscoverableTimeout 180
    set_bt_conf PairableTimeout 180
    if [ -n "$binary" ]; then
        run install -D -m 0755 "$binary" /usr/local/bin/jaguarconnect
    elif [ ! -x /usr/local/bin/jaguarconnect ]; then
        echo "note: /usr/local/bin/jaguarconnect is missing; pass --binary PATH" >&2
    fi
}

enable_services() {
    step "Enable services (no start; reboot to apply the dwc2 overlay)"
    run systemctl daemon-reload
    run systemctl disable bluealsa-aplay.service
    run systemctl enable bluetooth.service bluealsa.service jaguarconnect-gadget.service \
        bluealsa-aplay-ipod.service jaguarconnect.service jaguarconnect-reconnect.timer
}

do_install() {
    preflight
    install_packages
    create_user
    build_gadget_modules
    configure_boot
    install_files
    enable_services
    step "Done. Reboot, then pair: sudo jaguarconnect-pair. See INSTALLATION.md."
}

do_rollback() {
    need_root
    if [ "$dry" -eq 0 ] && [ ! -x "$PREV/jaguarconnect" ]; then
        echo "no previous version in $PREV" >&2
        exit 1
    fi
    step "Restore previous binary and units from $PREV"
    run install -m 0755 "$PREV/jaguarconnect" /usr/local/bin/jaguarconnect
    run sh -c "cp -a '$PREV'/units/. /etc/systemd/system/"
    run systemctl daemon-reload
    run systemctl restart jaguarconnect.service
}

do_uninstall() {
    local f u
    need_root
    step "Stop and remove units"
    run systemctl disable --now "${UNITS[@]}" || true
    for u in "${UNITS[@]}"; do run rm -f "/etc/systemd/system/$u"; done
    run rm -rf /etc/systemd/system/bluealsa.service.d/a2dp-sink.conf
    run systemctl enable bluealsa-aplay.service || true
    run systemctl daemon-reload
    step "Remove DKMS module $ver"
    run dkms remove "ipod-gadget/$ver" --all || true
    run rm -rf "/usr/src/ipod-gadget-$ver"
    step "Remove scripts, binary and configuration"
    for f in jaguarconnect-pair jaguarconnect-reconnect jaguarconnect-diag; do
        run rm -f "/usr/local/sbin/$f"
    done
    run rm -rf /usr/local/bin/jaguarconnect "$PREV"
    run rm -f /etc/udev/rules.d/70-jaguarconnect.rules /etc/asound.conf \
        /etc/systemd/journald.conf.d/jaguarconnect.conf /etc/tmpfiles.d/jaguarconnect.conf
    run sed -i "\\|^$OVERLAY\$|d" "$BOOT_CFG"
    step "Done. Kept: /var/lib/jaguarconnect (traces), the jaguarconnect user, packages, Bluetooth bonds and main.conf timeouts. Reboot to drop the overlay."
}

case "$mode" in
    install) do_install ;;
    rollback) do_rollback ;;
    uninstall) do_uninstall ;;
esac
