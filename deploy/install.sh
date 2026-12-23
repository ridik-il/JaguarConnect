#!/bin/bash
# JaguarConnect installer for stock Raspberry Pi OS Lite arm64 (Bookworm) on a Zero 2 W.
# Checks every prerequisite before it changes anything. Safe to re-run. Usage:
#   sudo ./install.sh --binary PATH [--kernel VERSION]   online (apt, GitHub, DKMS); PATH is
#                                   the arm64 app, and may be left out once one is installed
#   sudo ./install.sh --offline     from an unpacked install bundle; no network
#   ./install.sh --image --kernel VERSION     inside an image chroot: enables units, starts nothing
#   sudo ./install.sh --rollback    restore the files of the previous version
#   sudo ./install.sh --uninstall   remove JaguarConnect; restore what was there before
# Add --dry-run to any of them to print the steps and change nothing.
set -euo pipefail
export LC_ALL=C   # the kernel patches apply in this sort order

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
bundle="$(dirname "$here")"
dist="$bundle/dist"   # bundle layout: jaguarconnect-linux-arm64, modules/<kernel>/, debs/
# Kernel, held packages, ipod-gadget commit and patches.
# shellcheck source=pins.sh
. "$here/pins.sh"

RUNTIME_PACKAGES=(bluez bluez-alsa-utils alsa-utils libasound2-plugins)
BUILD_PACKAGES=(dkms git patch build-essential linux-headers-rpi-v8)
OVERLAY="dtoverlay=dwc2,dr_mode=peripheral"
BT_CONF="Policy AutoEnable true
General DiscoverableTimeout 180
General PairableTimeout 180"   # main.conf: section, key, value

# JC_TEST_ROOT puts every file below a scratch tree, and JC_TEST_EXEC runs the arm64 binary
# (deploy/test/run.sh only).
root="${JC_TEST_ROOT:-}"
PREV=$root/usr/local/lib/jaguarconnect.prev   # files of the previous version, for --rollback
ORIG=$root/usr/local/lib/jaguarconnect.orig   # state before the first install, for --uninstall
BOOT_CFG=$root/boot/firmware/config.txt
BT_MAIN=$root/etc/bluetooth/main.conf
BIN=$root/usr/local/bin/jaguarconnect

dry=0 offline=0 image=0 binary="" kernel="" prebuilt="" ver="" mode=install problems=0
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
    [ -n "$kernel" ] || kernel=$KVER   # the bundle installs this kernel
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
problem() { echo "error: $*" >&2; problems=$((problems + 1)); }
need_root() {
    [ "$dry" -eq 1 ] || [ -n "$root" ] || [ "$(id -u)" -eq 0 ] || { echo "run as root" >&2; exit 1; }
}

# --- Checks: everything that can be known to fail, before the first change ---------------
preflight() {
    local why board app p
    step "Check prerequisites (kernel $kernel)"
    need_root
    [ "$(uname -m)" = aarch64 ] || problem "this machine is $(uname -m), not aarch64: use 64-bit Raspberry Pi OS"
    # shellcheck disable=SC1091
    [ "$(. "$root/etc/os-release" 2>/dev/null && echo "${VERSION_CODENAME:-}")" = bookworm ] \
        || problem "this is not Raspberry Pi OS Bookworm"
    [ -f "$BOOT_CFG" ] || problem "$BOOT_CFG is missing: not Raspberry Pi OS Bookworm, or the boot partition is not mounted"
    case "$kernel" in
        *+rpt-rpi-v8) ;;
        *) problem "kernel $kernel is not a Raspberry Pi rpi-v8 kernel" ;;
    esac
    board="$(tr -d '\0' 2>/dev/null <"$root/proc/device-tree/model" || true)"
    case "$board" in
        "" | *"Zero 2 W"*) ;;
        *) echo "warning: this is a $board; only the Zero 2 W is supported" >&2 ;;
    esac

    if [ "$offline" -eq 1 ]; then
        [ "$kernel" = "$KVER" ] || problem "the bundle is for kernel $KVER, not $kernel"
        (cd "$bundle" && sha256sum -c --quiet --strict SHA256SUMS) \
            || problem "bundle files are missing or damaged (SHA256SUMS): copy and unpack the bundle again"
        mapfile -t debs < <(sed -n 's|^[0-9a-f]\{64\}  \(dist/debs/.*\.deb\)$|\1|p' "$bundle/SHA256SUMS" 2>/dev/null)
        [ "${#debs[@]}" -gt 0 ] || problem "the bundle lists no packages (dist/debs)"
        while read -r p; do   # apt stops half-way through when it must change a held package
            [ "$(dpkg-query -W -f '${Version}' "$p" 2>/dev/null)" = "$KPKG" ] \
                || problem "$p is held, but not at version $KPKG: sudo apt-mark unhold $p"
        done < <(apt-mark showhold 2>/dev/null | grep -xF -f <(printf '%s\n' "${HELD[@]}"))
    fi
    app="${binary:-$BIN}"
    if [ -z "$binary" ] && [ ! -f "$BIN" ]; then
        problem "no application binary: pass --binary PATH (the arm64 build, see INSTALLATION.md section 3)"
    elif ! is_arm64 "$app"; then
        problem "$app is missing or not an aarch64 ELF binary"
    elif [ "$(uname -m)" = aarch64 ] && ! (cp "$app" "$tmp/app" && chmod 0755 "$tmp/app" && ${JC_TEST_EXEC:-} "$tmp/app" --version >/dev/null); then
        problem "$app does not run on this machine"
    fi
    if [ -d "$dist/modules/$kernel" ]; then
        prebuilt="$dist/modules/$kernel"
        why="$(check_modules "$prebuilt" "$kernel" 2>&1)" || problem "$why"
    elif [ "$offline" -eq 1 ]; then
        problem "no prebuilt modules for kernel $kernel in $dist/modules"
    else
        why="$(patch_lines 2>&1)" || problem "$why"
    fi
    ver="${IPOD_GADGET_SHA:0:7}-p$(sha256sum <<<"$(patch_lines 2>/dev/null)" | cut -c1-8)"

    [ "$problems" -gt 0 ] || return 0
    echo "$problems problem(s) found. Nothing was changed." >&2
    [ "$dry" -eq 1 ] || exit 1
}

# --- Installed files -----------------------------------------------------------------------
# One "MODE<tab>SOURCE<tab>DEST" line per file this version installs; DEST is relative to /.
files() {
    local f
    for f in "$here"/bin/*; do printf '0755\t%s\tusr/local/sbin/%s\n' "$f" "${f##*/}"; done
    for f in "$here"/systemd/*.service "$here"/systemd/*.timer "$here"/systemd/*.d/*.conf; do
        printf '0644\t%s\tetc/systemd/system/%s\n' "$f" "${f#"$here"/systemd/}"
    done
    printf '0644\t%s\t%s\n' \
        "$here/etc/70-jaguarconnect.rules" etc/udev/rules.d/70-jaguarconnect.rules \
        "$here/etc/asound.conf" etc/asound.conf \
        "$here/etc/journald-jaguarconnect.conf" etc/systemd/journald.conf.d/jaguarconnect.conf \
        "$here/etc/system-jaguarconnect.conf" etc/systemd/system.conf.d/jaguarconnect.conf \
        "$here/etc/NetworkManager-jaguarconnect-wifi.conf" etc/NetworkManager/conf.d/jaguarconnect-wifi.conf \
        "$here/etc/tmpfiles-jaguarconnect.conf" etc/tmpfiles.d/jaguarconnect.conf
    if [ -n "$prebuilt" ]; then
        for f in "${MODULES[@]/%/.ko}" BUILDINFO; do
            printf '0644\t%s\t%s\n' "$prebuilt/$f" "usr/lib/modules/$kernel/updates/jaguarconnect/$f"
        done
    fi
    [ -z "$binary" ] || printf '0755\t%s\tusr/local/bin/jaguarconnect\n' "$binary"
}

# The files of this version, as recorded in files.list. An installed app that is kept counts.
dests() { { files | cut -f3; echo usr/local/bin/jaguarconnect; } | sort -u; }

# Every file of ours on the system: what the last install recorded, plus modules built by DKMS.
installed() {
    { cat "$ORIG/files.list" 2>/dev/null || true
      (cd "$root/" && find usr/lib/modules/*/updates/dkms -name 'g_ipod_*.ko*' 2>/dev/null) || true; } | sort -u
}

# The kernels that the module paths on stdin belong to.
kernels() { sed -n 's|^usr/lib/modules/\([^/]*\)/.*|\1|p' | sort -u; }

same_version() { # the files on the system are the ones this run would install
    local src dest
    while IFS=$'\t' read -r _ src dest; do
        cmp -s "$src" "$root/$dest" || return 1
    done < <(files)
    [ "$(dests)" = "$(cat "$ORIG/files.list")" ] || return 1
    [ -n "$prebuilt" ] || [ -f "$root/usr/src/ipod-gadget-$ver/dkms.conf" ]
}

save_file() { if [ -f "$root/$1" ]; then (cd "$root/" && run cp -a --parents "$1" "$2/"); fi; } # save_file FILE DIR
restore_files() { # restore_files DIR: put saved files back; unlinks first, the app may be running
    local f
    while read -r f; do
        (cd "$1" && run cp -a --remove-destination --parents "$f" "$root/")
    done < <(cd "$1" && find . -type f -printf '%P\n')
}

# Saved once, before the first install changes anything; re-runs keep the first record.
record_original() {
    local dest
    [ ! -d "$ORIG" ] || return 0
    step "Record pre-install state in $ORIG"
    run install -d "$ORIG.new/files"
    while read -r dest; do save_file "$dest" "$ORIG.new/files"; done < <(dests)
    # For repair by hand only: --uninstall takes our lines out of the current files.
    run cp "$BOOT_CFG" "$ORIG.new/config.txt"
    if [ -f "$BT_MAIN" ]; then run cp "$BT_MAIN" "$ORIG.new/main.conf"; fi
    put "$ORIG.new/bluealsa-aplay.state" "$(systemctl is-enabled bluealsa-aplay.service 2>/dev/null || true)"
    run mv "$ORIG.new" "$ORIG"
}

# Before files change: keep those of the installed version. "incomplete" marks a run that did
# not finish, so that the next try does not save a half-done state as the previous version.
snapshot() {
    local f
    [ ! -f "$ORIG/incomplete" ] || return 0
    if [ -f "$ORIG/files.list" ]; then
        ! same_version || return 0
        step "Keep the installed version in $PREV"
        run rm -rf "$PREV"
        run install -d "$PREV/files"
        while read -r f; do save_file "$f" "$PREV/files"; done < <(installed)
        run cp "$ORIG/files.list" "$PREV/files.list"
    fi
    put "$ORIG/incomplete" "install started"
}

install_files() {
    local m src dest old
    step "Install the app, scripts, units, modules and configuration"
    old="$(cat "$ORIG/files.list" 2>/dev/null || true)"
    put "$ORIG/files.list" "$({ echo "$old"; dests; } | sed '/^$/d' | sort -u)"   # for --uninstall if this fails
    while IFS=$'\t' read -r m src dest; do
        run install -D -m "$m" "$src" "$root/$dest"
    done < <(files)
    while read -r dest; do   # files that only the installed version had
        [ -z "$dest" ] || run rm -f "$root/$dest"
    done < <(comm -23 <(echo "$old") <(dests))
    put "$ORIG/files.list" "$(dests)"
    run install -d -m 0755 "$root/etc/jaguarconnect"   # jaguarconnect-pair keeps the phone list here
}

# --- Edits of files we share with the user ---------------------------------------------------
# Our lines go between two markers, and lines they replace are kept behind "#jc# ", so taking
# the edits out again gives the file back without undoing later changes by the user.
BEGIN="# JaguarConnect begin" END="# JaguarConnect end"
edit() { # edit FILE AWK-PROGRAM: take our old edits out, then apply the program
    if [ "$dry" -eq 1 ]; then printf '    + edit %s\n' "$1"; return; fi
    cp -p "$1" "$1.jc-new"
    sed -e "/^$BEGIN\$/,/^$END\$/d" -e 's/^#jc# //' "$1" \
        | BEGIN="$BEGIN" END="$END" OVERLAY="$OVERLAY" BT_CONF="$BT_CONF" awk "$2" >"$1.jc-new"
    mv "$1.jc-new" "$1"
}

configure_boot() {
    step "Set the USB data port to peripheral mode in $BOOT_CFG"
    # shellcheck disable=SC2016 # awk, not shell
    edit "$BOOT_CFG" '
        BEGIN { on = 1 }
        /^\[/ { on = /^\[(all|pi0|pi0w|pi02)\]/ }   # the filters that apply to a Zero 2 W
        on && /^[ \t]*dtoverlay=dwc2([^a-z0-9]|$)/ {
            line = $0; sub(/[ \t\r]+$/, "", line)
            if (line == ENVIRON["OVERLAY"]) have = 1; else $0 = "#jc# " $0
        }
        { print }
        END { if (!have) printf "%s\n[all]\n%s\n%s\n", ENVIRON["BEGIN"], ENVIRON["OVERLAY"], ENVIRON["END"] }'
}

configure_bluetooth() {
    step "Bluetooth: auto power-on, 180 s discoverable and pairable timeouts"
    # shellcheck disable=SC2016 # awk, not shell
    edit "$BT_MAIN" '
        function block(s,   i, v) {
            print ENVIRON["BEGIN"]
            if (!(s in seen)) print "[" s "]"
            for (i = 1; i <= n; i++) if (sec[i] == s) { v = line[i]; sub(/^[^ ]+ [^ ]+ /, "", v); print key[i] " = " v }
            print ENVIRON["END"]
            seen[s] = 1
        }
        BEGIN { n = split(ENVIRON["BT_CONF"], line, "\n"); for (i = 1; i <= n; i++) { split(line[i], w, " "); sec[i] = w[1]; key[i] = w[2] } }
        /^\[/ {
            cur = $0; gsub(/[][ \t\r]/, "", cur); print
            for (i = 1; i <= n; i++) if (sec[i] == cur && !(cur in seen)) { seen[cur] = 1; block(cur) }
            next
        }
        { k = $0; sub(/[ \t]*=.*/, "", k); sub(/^[ \t]+/, "", k)
          for (i = 1; i <= n; i++) if (sec[i] == cur && key[i] == k) $0 = "#jc# " $0
          print }
        END { for (i = 1; i <= n; i++) if (!(sec[i] in seen)) block(sec[i]) }'
}

# --- Packages, user, modules, services -------------------------------------------------------
install_packages() {
    # confold: keep main.conf with our lines if a newer bluez changes its default file.
    local opts=(-y --no-install-recommends -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold) hold
    if [ "$offline" -eq 0 ]; then
        step "Install packages: ${RUNTIME_PACKAGES[*]}"
        run apt-get update
        [ -n "$prebuilt" ] || RUNTIME_PACKAGES+=("${BUILD_PACKAGES[@]}")
        run env DEBIAN_FRONTEND=noninteractive apt-get install "${opts[@]}" "${RUNTIME_PACKAGES[@]}"
        # bluealsa-aplay-ipod.service waits for this message to recover from a stalled car.
        [ "$dry" -eq 1 ] || grep -qa 'Exiting PCM worker' "$root/usr/bin/bluealsa-aplay" \
            || { echo "this bluealsa-aplay does not log \"Exiting PCM worker\"; the player cannot recover from a stalled car" >&2; exit 1; }
        return
    fi
    step "Install the bundled packages (apt sources ignored: no network)"
    # With no sources, apt can only copy the local .debs (file method). Not --no-download:
    # apt 2.6 then never copies local files and fails ("Pathname ... is not absolute").
    run env DEBIAN_FRONTEND=noninteractive apt-get install "${opts[@]}" \
        -o Dir::Etc::SourceList=/dev/null -o Dir::Etc::SourceParts=/dev/null "${debs[@]/#/$bundle/}"
    mapfile -t hold < <(printf '%s\n' "${HELD[@]}" | grep -vxF -f <(apt-mark showhold; echo -))
    [ "${#hold[@]}" -gt 0 ] || return 0
    step "Hold kernel packages so the prebuilt modules keep matching $kernel"
    put "$ORIG/held" "$(cat "$ORIG/held" 2>/dev/null || true) ${hold[*]}"   # --uninstall releases these
    run apt-mark hold "${hold[@]}"
}

create_user() {
    step "Create service user"
    id jaguarconnect >/dev/null 2>&1 || run adduser --system --group --no-create-home jaguarconnect
    run usermod -aG bluetooth,audio jaguarconnect
}

remove_dkms() { # remove_dkms [KEEP]: remove every DKMS version of ipod-gadget but KEEP
    local d v
    for d in "$root"/usr/src/ipod-gadget-*; do
        v="${d##*/ipod-gadget-}"
        [ -d "$d" ] && [ "$v" != "${1:-}" ] || continue
        step "Remove ipod-gadget $v from DKMS"
        run dkms remove "ipod-gadget/$v" --all || echo "warning: dkms could not remove ipod-gadget/$v" >&2
        run rm -rf "$d"
    done
}

# Prebuilt modules (installed with the other files) win; DKMS builds for any other kernel. Only
# one of the two may stay: depmod would choose between two copies of a module.
install_modules() {
    local m
    if [ -n "$prebuilt" ]; then
        remove_dkms
    else
        build_gadget_modules
        run dkms build -m ipod-gadget -v "$ver" -k "$kernel"
        remove_dkms "$ver"
        run dkms install --force -m ipod-gadget -v "$ver" -k "$kernel"
    fi
    run depmod -a "$kernel"
    for m in dwc2 libcomposite usb_f_mass_storage "${MODULES[@]}"; do
        run modprobe -q --show-depends --set-version "$kernel" "$m" >/dev/null \
            || { echo "module $m is not installed for kernel $kernel" >&2; exit 1; }
    done
}

build_gadget_modules() { # put the patched source in /usr/src; its version names the patch set
    local src="$root/usr/src/ipod-gadget-$ver" p
    step "Build ipod-gadget $ver with DKMS for $kernel"
    if [ "$dry" -eq 1 ]; then
        echo "    + fetch $IPOD_GADGET_URL $IPOD_GADGET_SHA, apply $PATCH_DIR/*.patch, write $src"
        return
    fi
    if [ ! -d "$root/usr/lib/modules/$kernel/build" ]; then
        echo "kernel headers for $kernel not installed; reboot into the new kernel and re-run install.sh" >&2
        exit 1
    fi
    if [ ! -f "$src/dkms.conf" ]; then   # written last, so it marks a complete source tree
        mkdir "$tmp/src"
        git -C "$tmp/src" init -q
        git -C "$tmp/src" fetch -q --depth 1 "$IPOD_GADGET_URL" "$IPOD_GADGET_SHA"
        git -C "$tmp/src" checkout -q FETCH_HEAD
        for p in "$PATCH_DIR"/*.patch; do
            patch -d "$tmp/src" -p1 --fuzz=0 <"$p" || { echo "kernel patch does not apply: $p" >&2; exit 1; }
        done
        rm -rf "$src"
        install -d "$src"
        cp "$tmp"/src/gadget/*.c "$tmp"/src/gadget/*.h "$tmp"/src/gadget/Makefile "$tmp/src/LICENSE" "$src"/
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
    [ -n "$(dkms status -m ipod-gadget -v "$ver")" ] || dkms add -m ipod-gadget -v "$ver"
}

enable_services() {
    step "Enable services (no start; reboot to apply the dwc2 overlay)"
    [ "$image" -eq 1 ] || run systemctl daemon-reload
    run systemctl disable bluealsa-aplay.service
    run systemctl enable bluetooth.service bluealsa.service jaguarconnect-gadget.service \
        bluealsa-aplay-ipod.service jaguarconnect.service jaguarconnect-reconnect.timer jaguarconnect-uptime.service
}

# --- Modes -------------------------------------------------------------------------------------
on_exit() {
    local rc=$?
    rm -rf "$tmp"
    [ "$rc" -ne 0 ] && [ "$mode" = install ] && [ "$dry" -eq 0 ] && [ -d "$ORIG" ] || return 0
    echo "Install stopped before it finished. Fix the error above and run it again (safe to repeat)," >&2
    if [ -d "$PREV" ] && [ -f "$ORIG/incomplete" ]; then
        echo "or go back to the previous version: $here/install.sh --rollback, then reboot." >&2
    else
        echo "or remove what it did: $here/install.sh --uninstall" >&2
    fi
}

do_install() {
    preflight
    record_original
    snapshot
    install_packages
    create_user
    install_files
    install_modules
    configure_boot
    configure_bluetooth
    run systemd-tmpfiles --create "$root/etc/tmpfiles.d/jaguarconnect.conf"
    enable_services
    run rm -f "$ORIG/incomplete"
    run sync
    if [ "$dry" -eq 1 ]; then
        step "Dry run: nothing was changed."
        [ "$problems" -eq 0 ] || { echo "A real run stops at the $problems problem(s) above." >&2; exit 1; }
    elif [ "$image" -eq 1 ]; then
        step "Done (image mode). Units are enabled and start on the first boot."
    else
        step "Done. Reboot, then pair: sudo jaguarconnect-pair. See INSTALLATION.md."
    fi
}

remove_file() { # remove one installed file; a unit is disabled first
    case "$1" in
        etc/systemd/system/*.service | etc/systemd/system/*.timer) run systemctl disable --now "${1##*/}" || true ;;
    esac
    run rm -f "$root/$1"
}

# HARDWARE_DAY.md has the user create this file in some cases; it is not ours to delete.
note_module_options() {
    local f="$root/etc/modprobe.d/jaguarconnect.conf"
    [ ! -f "$f" ] || echo "note: kept your kernel module options in $f: $(grep -v '^#' "$f" | paste -sd';')
They also apply to later installs. Delete the file if you no longer want them."
}

do_rollback() {
    local f k
    need_root
    if [ ! -d "$PREV/files" ]; then
        [ "$dry" -eq 0 ] || { step "No previous version in $PREV: nothing to restore"; return; }
        echo "no previous version in $PREV" >&2
        exit 1
    fi
    step "Restore the previous version from $PREV"
    k="$({ installed; cat "$PREV/files.list"; } | kernels)"
    while read -r f; do
        [ -e "$PREV/files/$f" ] || remove_file "$f"
    done < <(installed)
    restore_files "$PREV/files"
    run cp "$PREV/files.list" "$ORIG/files.list"
    run rm -f "$ORIG/incomplete"
    for f in $k; do run depmod -a "$f"; done
    run systemctl daemon-reload
    run systemctl try-restart jaguarconnect.service bluealsa-aplay-ipod.service
    run sync
    note_module_options
    step "Done. Reboot to load the restored kernel modules. Not rolled back: packages, kernel, config.txt, main.conf, pairing."
}

do_uninstall() {
    local f k held=()
    need_root
    [ -d "$ORIG" ] || { step "JaguarConnect is not installed: nothing to remove"; return; }
    k="$(installed | kernels)"
    step "Remove units, scripts, app, modules and configuration"
    remove_dkms
    while read -r f; do remove_file "$f"; done < <(installed)
    for f in $k; do run depmod -a "$f"; done
    run rm -f "$root/etc/jaguarconnect/phones" "$root/etc/jaguarconnect/phones.new"
    for f in "$root"/etc/jaguarconnect "$root"/etc/systemd/system/{bluealsa,bluetooth}.service.d "$root"/etc/systemd/{journald,system}.conf.d "$root"/usr/lib/modules/*/updates/jaguarconnect; do
        [ ! -d "$f" ] || run rmdir --ignore-fail-on-non-empty "$f"
    done
    step "Restore what was there before"
    restore_files "$ORIG/files"
    edit "$BOOT_CFG" '{ print }'
    edit "$BT_MAIN" '{ print }'
    if [ "$(cat "$ORIG/bluealsa-aplay.state" 2>/dev/null)" = enabled ]; then
        run systemctl enable bluealsa-aplay.service
    fi
    run systemctl daemon-reload
    if [ -f "$ORIG/held" ]; then
        read -r -a held <"$ORIG/held"
        step "Release our kernel holds: ${held[*]}"
        run apt-mark unhold "${held[@]}"
    fi
    run rm -rf "$PREV" "$ORIG"
    run sync
    note_module_options
    step "Done. Kept: /var/lib/jaguarconnect (traces), the jaguarconnect user, packages, the kernel and Bluetooth bonds. Reboot to finish."
}

# Installers up to commit cf0c738 (development builds) kept the user's files in another layout, which
# --uninstall here would delete without restoring. Ours has files/ from its first moment.
if [ -d "$ORIG" ] && [ ! -d "$ORIG/files" ]; then
    echo "error: an old development build is installed ($ORIG has no files/). Nothing was changed.
Remove it with its own installer first. In a Git checkout of JaguarConnect:
  git show cf0c738:deploy/install.sh >old-install.sh && sudo bash old-install.sh --uninstall
Then run this command again." >&2
    exit 1
fi

tmp="$(mktemp -d)"
trap on_exit EXIT
"do_$mode"
