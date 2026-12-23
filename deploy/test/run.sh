#!/bin/bash
# Shell tests for install.sh and the build scripts; see also bluetooth.sh and diag.sh.
# Uses stubs on PATH (systemctl, apt-get, ...); no hardware or root needed.
# install.sh runs for real against a scratch tree via JC_TEST_ROOT. Usage: deploy/test/run.sh
set -u
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
git="$(command -v git)"   # the stub hides it below
mkdir "$work/path"
for c in sync systemctl apt-get apt-mark depmod dkms adduser usermod systemd-tmpfiles \
    modprobe uname git go dpkg-query run-arm64; do
    ln -s "$here/stub-cmd" "$work/path/$c"
done
export PATH="$work/path:$PATH" STUB_DIR="$work"
fail=0 count=0

check() { # check DESCRIPTION CONDITION-COMMAND...
    local desc="$1"; shift
    count=$((count + 1))
    if "$@"; then echo "ok   $desc"; else echo "FAIL $desc"; fail=$((fail + 1)); fi
}
logged() { grep -qx -- "$1" "$work/log"; }
not_logged() { ! grep -qx -- "$1" "$work/log"; }

# --- install.sh modes against a fake bundle and a scratch root -------------------------
# shellcheck source=../pins.sh
. "$here/../pins.sh"
kver=$KVER held="${HELD[*]}"
sha() { sha256sum "$1" | cut -d' ' -f1; }
fake_binary() { printf '\177ELF\2\1\1\0\0\0\0\0\0\0\0\0\2\0\267\0%s\n' "$1"; } # aarch64 ELF header + text
fake_modules() { # fake_modules DIR KERNEL: .ko files and a BUILDINFO matching $bundle's patches
    local m
    mkdir -p "$1"
    for m in "${MODULES[@]}"; do printf '%s\377\0vermagic=%s SMP preempt mod_unload modversions aarch64\0\377' "$m" "$2" >"$1/$m.ko"; done
    { echo "kernel: $2"; echo "ipod-gadget: $IPOD_GADGET_URL $IPOD_GADGET_SHA"
      (PATCH_DIR="$bundle/deploy/kernel/patches" patch_lines)
      for m in "${MODULES[@]}"; do echo "  $(sha "$1/$m.ko")  $m.ko"; done; } >"$1/BUILDINFO"
}
seal() { (cd "$bundle" && find . -type f ! -name SHA256SUMS -printf '%P\n' | sort | xargs sha256sum >"$work/sums" && mv "$work/sums" SHA256SUMS); }
new_bundle() {
    bundle="$work/bundle"; rm -rf "$bundle"
    mkdir -p "$bundle/dist/debs" "$bundle/deploy/kernel/patches"
    cp -r "$here/../bin" "$here/../etc" "$here/../systemd" "$here/../install.sh" "$here/../pins.sh" "$bundle/deploy/"
    printf -- '--- a/gadget/ipod.c\n+++ b/gadget/ipod.c\n@@ -1 +1 @@\n-one\n+two\n' >"$bundle/deploy/kernel/patches/0001-fixture.patch"
    printf -- '--- a/gadget/ipod.c\n+++ b/gadget/ipod.c\n@@ -1 +1 @@\n-two\n+three\n' >"$bundle/deploy/kernel/patches/0002-fixture.patch"
    fake_modules "$bundle/dist/modules/$kver" "$kver"
    fake_binary v1 >"$bundle/dist/jaguarconnect-linux-arm64"
    : >"$bundle/dist/debs/bluez-alsa-utils_4.0.0-2_arm64.deb"
    seal
    inst="$bundle/deploy/install.sh"
}
new_root() { # fresh scratch root with a stock-like config.txt, main.conf, and user files of ours
    root="$work/root"; rm -rf "$root"
    mkdir -p "$root/boot/firmware" "$root/etc/bluetooth" "$root/usr/src" "$root/usr/lib/modules/$kver" "$root/usr/bin"
    printf '\377Exiting PCM worker\0' >"$root/usr/bin/bluealsa-aplay"
    echo VERSION_CODENAME=bookworm >"$root/etc/os-release"
    printf '[cm4]\notg_mode=1\n\n[cm5]\ndtoverlay=dwc2,dr_mode=host\n\n[all]\n' >"$root/boot/firmware/config.txt"
    printf '[General]\n#DiscoverableTimeout = 0\nPairableTimeout = 60\n\n[Policy]\n#AutoEnable=true\n' >"$root/etc/bluetooth/main.conf"
    printf 'user asound.conf\n' >"$root/etc/asound.conf"
    cp -a "$root" "$work/pristine.$$" && rm -rf "$work/pristine" && mv "$work/pristine.$$" "$work/pristine"
}
install_into() { : >"$work/log"; JC_TEST_ROOT="$root" JC_TEST_EXEC="$work/path/run-arm64" "$inst" "$@" >"$work/out" 2>&1; }
tree() { (cd "$root" && find . -printf '%y %m %l %P\n' | sort; find "$root" -type f -exec sha256sum {} + | sort); }
untouched() { diff <(tree) "$work/tree" >/dev/null && ! grep -vE '^(uname -|systemctl is-|apt-mark showhold|dkms status|dpkg-query |run-arm64 )' "$work/log"; }
refused() { # refused DESCRIPTION MESSAGE INSTALL-ARGS...: fails with MESSAGE before any change
    local desc="$1" msg="$2"; shift 2
    tree >"$work/tree"
    if install_into "$@"; then rc=0; else rc=$?; fi
    check "refused before any change: $desc" test "$rc" -ne 0
    check "  says why" grep -qE -- "$msg" "$work/out"
    check "  nothing changed" untouched
}
bt() { awk -v s="[$1]" -v k="$2" '/^\[/ { on = ($0 == s) } on && $1 == k && $2 == "=" { print $3 }' "$root/etc/bluetooth/main.conf"; }
overlay_on() { # the overlay line that applies to a Zero 2 W
    awk '/^\[/ { on = /^\[(all|pi0|pi0w|pi02)\]/ } BEGIN { on = 1 } on && /^dtoverlay=dwc2/' "$root/boot/firmware/config.txt"
}

new_bundle
"$inst" --dry-run --image >/dev/null 2>&1
check "--image without --kernel is refused" test $? -eq 2

# Prerequisites: everything wrong is found before anything changes.
new_root
rm "$bundle/dist/jaguarconnect-linux-arm64"; refused "bundle without the binary" "jaguarconnect-linux-arm64" --offline
new_bundle; echo x >>"$bundle/dist/debs/bluez-alsa-utils_4.0.0-2_arm64.deb"; refused "corrupt .deb" "SHA256SUMS" --offline
new_bundle; rm "$bundle/SHA256SUMS"; refused "bundle without checksums" "SHA256SUMS" --offline
new_bundle; rm "$bundle/dist/modules/$kver/g_ipod_hid.ko"; seal; refused "missing module" "missing .*g_ipod_hid.ko" --offline
new_bundle; echo x >>"$bundle/dist/modules/$kver/g_ipod_hid.ko"; seal; refused "module differs from BUILDINFO" "g_ipod_hid.ko: checksum differs" --offline
new_bundle; fake_modules "$bundle/dist/modules/$kver" 6.1.0-other; sed -i "s/^kernel: .*/kernel: $kver/" "$bundle/dist/modules/$kver/BUILDINFO"; seal
refused "module with another vermagic" "not an aarch64 module for kernel" --offline
new_bundle; echo x >>"$bundle/deploy/kernel/patches/0001-fixture.patch"; seal; refused "modules built from other patches" "patches differ" --offline
new_bundle; rm -r "$bundle/deploy/kernel/patches"; seal; refused "no kernel patches" "no kernel patches" --offline
new_bundle; refused "other kernel than the bundle's" "6.1.0-other" --offline --kernel 6.1.0-other
new_bundle; echo text >"$work/notelf"; refused "binary is not an aarch64 ELF" "not an aarch64" --offline --binary "$work/notelf"
STUB_FAIL="run-arm64 *" refused "binary does not run" "does not run" --offline
STUB_UNAME=x86_64 refused "not aarch64" "aarch64" --offline
echo VERSION_CODENAME=trixie >"$root/etc/os-release"; refused "not Bookworm" "Bookworm" --offline
new_root; rm "$root/boot/firmware/config.txt"; refused "no config.txt" "config.txt" --offline
new_root; STUB_HELD=linux-image-rpi-v8 STUB_VERSION=1:6.12.25-1+rpt1 refused "kernel held at another version" "apt-mark unhold linux-image-rpi-v8" --offline
new_root; rm -r "$bundle/dist"
refused "online without a binary" "--binary" --kernel "$kver"
fake_binary v1 >"$work/v1"
refused "online on a non-Raspberry Pi kernel" "rpi-v8" --kernel 6.1.0-amd64 --binary "$work/v1"

# Dry-runs print steps and change nothing.
new_bundle; new_root
for opt in "--binary $work/v1 --kernel $kver" --offline --rollback --uninstall "--image --kernel $kver"; do
    tree >"$work/tree"
    # shellcheck disable=SC2086
    install_into --dry-run $opt
    check "dry-run $opt: prints steps" grep -q '==>' "$work/out"
    check "dry-run $opt: changes nothing" untouched
done

# First install. The user holds one kernel package already.
STUB_IS_ENABLED=enabled STUB_HELD=linux-image-rpi-v8 install_into --offline
check "offline: install succeeds" test $? -eq 0
check "offline: packages come from the bundle, apt sources ignored" \
    grep -q "^apt-get install -y --no-install-recommends .*-o Dir::Etc::SourceList=/dev/null -o Dir::Etc::SourceParts=/dev/null $bundle/dist/debs/bluez-alsa-utils_4.0.0-2_arm64.deb" "$work/log"
check "offline: no apt-get update" not_logged "apt-get update"
check "offline: v8 and 2712 kernel packages held" logged "apt-mark hold ${held#linux-image-rpi-v8 }"
moddir="$root/usr/lib/modules/$kver/updates/jaguarconnect"
check "offline: prebuilt modules installed for $kver" test -f "$moddir/g_ipod_gadget.ko"
check "offline: depmod for the bundled kernel" logged "depmod -a $kver"
check "offline: no DKMS" sh -c "! grep -q '^dkms \(add\|build\|install\)' '$work/log'"
check "offline: binary installed from the bundle" cmp -s "$bundle/dist/jaguarconnect-linux-arm64" "$root/usr/local/bin/jaguarconnect"
check "offline: one dwc2 overlay line applies, in peripheral mode" test "$(overlay_on)" = "dtoverlay=dwc2,dr_mode=peripheral"
check "offline: units enabled" logged "systemctl enable bluetooth.service bluealsa.service jaguarconnect-gadget.service bluealsa-aplay-ipod.service jaguarconnect.service jaguarconnect-reconnect.timer jaguarconnect-uptime.service"
check "offline: the service user and its groups exist before units are enabled" sh -c \
    "grep -nE '^(usermod -aG bluetooth,audio jaguarconnect|systemctl enable)' '$work/log' | head -n1 | grep -q usermod"
dropin=etc/systemd/system/bluetooth.service.d/restart.conf
check "offline: bluetoothd restarts after a crash" cmp -s "$bundle/deploy/systemd/bluetooth.service.d/restart.conf" "$root/$dropin"
check "offline: the hardware watchdog is on" grep -qx "RuntimeWatchdogSec=14s" "$root/etc/systemd/system.conf.d/jaguarconnect.conf"
check "offline: Wi-Fi power saving is off" grep -qx "wifi.powersave = 2" "$root/etc/NetworkManager/conf.d/jaguarconnect-wifi.conf"
check "bluetooth: AutoEnable in [Policy]" test "$(bt Policy AutoEnable)" = true
check "bluetooth: DiscoverableTimeout in [General]" test "$(bt General DiscoverableTimeout)" = 180
check "bluetooth: the user's PairableTimeout is replaced, not duplicated" test "$(bt General PairableTimeout)" = 180
check "offline: first install takes no rollback snapshot" test ! -e "$root/usr/local/lib/jaguarconnect.prev"
check "offline: /etc/jaguarconnect exists for the phone list" test "$(stat -c %a "$root/etc/jaguarconnect")" = 755

cp "$root/boot/firmware/config.txt" "$work/config.ours"; cp "$root/etc/bluetooth/main.conf" "$work/main.ours"
echo "AA:BB" >"$root/etc/jaguarconnect/phones"
STUB_HELD="$held" install_into --offline
check "re-run with the same version: no snapshot" test ! -e "$root/usr/local/lib/jaguarconnect.prev"
check "re-run: config.txt and main.conf unchanged" \
    sh -c "cmp -s '$work/config.ours' '$root/boot/firmware/config.txt' && cmp -s '$work/main.ours' '$root/etc/bluetooth/main.conf'"

# Upgrade: a new version with another unit, module, config file and script.
export STUB_HELD="$held"
installed_tree() { tree | grep -v 'usr/local/lib/jaguarconnect'; }
installed_tree >"$work/v1.tree"
fake_binary v2 >"$bundle/dist/jaguarconnect-linux-arm64"
echo "# v2" >>"$bundle/deploy/systemd/jaguarconnect.service"
echo "# v2" >>"$bundle/deploy/etc/asound.conf"
echo "# v2" >>"$bundle/deploy/systemd/bluetooth.service.d/restart.conf"
echo "# v2" >>"$bundle/deploy/etc/70-jaguarconnect.rules"
echo "#!/bin/sh" >"$bundle/deploy/bin/jaguarconnect-new"
rm "$bundle/deploy/bin/jaguarconnect-diag"
echo "# v2" >"$bundle/deploy/kernel/patches/0003-comment.patch"
fake_modules "$bundle/dist/modules/$kver" "$kver"; printf v2 >>"$bundle/dist/modules/$kver/g_ipod_hid.ko"
sed -i "s/.*  g_ipod_hid.ko/  $(sha "$bundle/dist/modules/$kver/g_ipod_hid.ko")  g_ipod_hid.ko/" "$bundle/dist/modules/$kver/BUILDINFO"
seal
STUB_FAIL="systemd-tmpfiles *" install_into --offline
check "upgrade that fails half-way: reports failure" test $? -ne 0
check "upgrade that fails half-way: says how to go on" grep -q -- "--rollback" "$work/out"
install_into --rollback
check "rollback after a half-done upgrade: succeeds" test $? -eq 0
check "rollback after a half-done upgrade: every installed file is back" diff <(installed_tree) "$work/v1.tree"

STUB_FAIL="systemd-tmpfiles *" install_into --offline
install_into --offline
check "upgrade after a failed try: succeeds" test $? -eq 0
check "upgrade: new binary" cmp -s "$bundle/dist/jaguarconnect-linux-arm64" "$root/usr/local/bin/jaguarconnect"
check "upgrade: a script the new version dropped is removed" test ! -e "$root/usr/local/sbin/jaguarconnect-diag"
install_into --rollback
check "rollback: every installed file is back (binary, scripts, units, modules, config)" diff <(installed_tree) "$work/v1.tree"
check "rollback: depmod for the restored modules" logged "depmod -a $kver"
check "rollback: restarts the app and player" logged "systemctl try-restart jaguarconnect.service bluealsa-aplay-ipod.service"
check "rollback: keeps the phone list" grep -qx "AA:BB" "$root/etc/jaguarconnect/phones"

mkdir -p "$root/etc/modprobe.d"; echo "options g_ipod_gadget swap_configs=1" >"$root/etc/modprobe.d/jaguarconnect.conf"
install_into --rollback
check "rollback: mentions the user's module options" grep -q "modprobe.d/jaguarconnect.conf" "$work/out"
echo "# user edit" >>"$root/boot/firmware/config.txt"
: >"$root/etc/jaguarconnect/phones.new"
install_into --uninstall
check "uninstall: succeeds" test $? -eq 0
check "uninstall: bluealsa-aplay re-enabled (was enabled)" logged "systemctl enable bluealsa-aplay.service"
check "uninstall: only our kernel holds released" logged "apt-mark unhold ${held#linux-image-rpi-v8 }"
check "uninstall: keeps later edits of config.txt" grep -qx "# user edit" "$root/boot/firmware/config.txt"
sed -i '/^# user edit$/d' "$root/boot/firmware/config.txt"
check "uninstall: keeps the user's module options and says so" \
    sh -c "grep -q 'modprobe.d/jaguarconnect.conf' '$work/out' && rm '$root/etc/modprobe.d/jaguarconnect.conf'"
check "uninstall: phone list removed, with its empty directory" test ! -e "$root/etc/jaguarconnect"
check "uninstall: no drop-in directories left" test -z "$(ls -d "$root"/etc/systemd/system/*.d "$root"/etc/systemd/*.conf.d 2>/dev/null)"
check "uninstall: files as before the first install" \
    diff <(cd "$root" && find . -type f -exec sha256sum {} + | sort) <(cd "$work/pristine" && find . -type f -exec sha256sum {} + | sort)
tree >"$work/tree"
install_into --uninstall
check "uninstall again: succeeds" test $? -eq 0
check "uninstall again: the user's asound.conf survives" untouched

unset STUB_HELD
new_bundle; new_root; rm "$root/etc/asound.conf"
STUB_IS_ENABLED=disabled STUB_FAIL="apt-get install *" install_into --offline
check "failed first install: points to --uninstall" grep -q -- "--uninstall" "$work/out"
install_into --rollback
check "rollback with no previous version: fails" test $? -ne 0
install_into --offline
echo keep >"$root/etc/jaguarconnect/other"
install_into --uninstall
check "uninstall: other files in /etc/jaguarconnect stay" test -f "$root/etc/jaguarconnect/other"
check "uninstall: bluealsa-aplay left disabled (was disabled)" not_logged "systemctl enable bluealsa-aplay.service"
check "uninstall: our asound.conf removed when none existed" test ! -e "$root/etc/asound.conf"

# Development builds up to cf0c738 kept another backup layout: refuse, do not lose the user's files.
# The real installer of that commit runs here (a shallow CI checkout has to fetch it).
old_commit=cf0c738bdecd72048045535dd6e730abf8440d0e repo="$here/../.."
"$git" -C "$repo" cat-file -e "$old_commit" 2>/dev/null || "$git" -C "$repo" fetch -q --depth 1 origin "$old_commit"
mkdir -p "$work/old/dist"
"$git" -C "$repo" archive "$old_commit" deploy | tar -x -C "$work/old"
check "old build: its installer is available" test -x "$work/old/deploy/install.sh"
cp -r "$bundle/dist/." "$work/old/dist"
new_root; ln -s usr/lib "$root/lib"
new_inst="$inst" inst="$work/old/deploy/install.sh"
install_into --offline
check "old build: installed, with the user's asound.conf in its own backup layout" \
    sh -c "! grep -q '^user' '$root/etc/asound.conf' && cmp -s '$work/pristine/etc/asound.conf' '$root/usr/local/lib/jaguarconnect.orig/asound.conf'"
inst="$new_inst"
for opt in --offline --rollback --uninstall "--offline --dry-run" "--uninstall --dry-run"; do
    # shellcheck disable=SC2086
    refused "$opt over an old build" "git show cf0c738:deploy/install.sh .*--uninstall" $opt
    check "  and does not suggest another way out" sh -c "! grep -q 'Install stopped' '$work/out'"
done
inst="$work/old/deploy/install.sh"; install_into --uninstall
inst="$new_inst"; install_into --offline
check "old build removed by its own installer: the new install succeeds" test $? -eq 0
install_into --uninstall
check "old build, new install, uninstall: the user's asound.conf is back" cmp -s "$work/pristine/etc/asound.conf" "$root/etc/asound.conf"

# Overlay lines that were there before us.
new_root; printf 'dtoverlay=dwc2,dr_mode=peripheral\n' >>"$root/boot/firmware/config.txt"; cp "$root/boot/firmware/config.txt" "$work/cfg"
install_into --offline; check "overlay: the user's own line is used as it is" cmp -s "$work/cfg" "$root/boot/firmware/config.txt"
install_into --uninstall; check "overlay: uninstall keeps the user's own line" cmp -s "$work/cfg" "$root/boot/firmware/config.txt"
new_root; printf '[pi02]\ndtoverlay=dwc2,dr_mode=host\n[pi4]\ndtoverlay=dwc2' >>"$root/boot/firmware/config.txt"
install_into --offline; check "overlay: a conflicting line for this board is switched off" test "$(overlay_on)" = "dtoverlay=dwc2,dr_mode=peripheral"
check "overlay: the same line for other boards stays" grep -qx "dtoverlay=dwc2" "$root/boot/firmware/config.txt"
install_into --uninstall; check "overlay: uninstall restores the conflicting line" grep -qx "dtoverlay=dwc2,dr_mode=host" "$root/boot/firmware/config.txt"

# main.conf without a [Policy] section.
new_root; printf '[General]\nName = x\n' >"$root/etc/bluetooth/main.conf"; cp "$root/etc/bluetooth/main.conf" "$work/main"
install_into --offline; check "bluetooth: missing section is added" test "$(bt Policy AutoEnable)" = true
install_into --uninstall; check "bluetooth: uninstall restores main.conf" cmp -s "$work/main" "$root/etc/bluetooth/main.conf"

new_root
install_into --image --kernel "$kver"
check "image: install succeeds" test $? -eq 0
check "image: no daemon-reload in a chroot" not_logged "systemctl daemon-reload"
check "image: bluetoothd restarts after a crash" test -f "$root/$dropin"
check "image: units enabled" grep -q "^systemctl enable .*jaguarconnect.service" "$work/log"

# Online: DKMS builds the pinned commit with every patch, under a version of its own.
new_bundle; rm -r "$bundle/dist"; new_root
mkdir -p "$root/usr/lib/modules/$kver/build" "$root/usr/src/ipod-gadget-ece6b7b" "$root/usr/lib/modules/$kver/updates/dkms"
echo unpatched >"$root/usr/src/ipod-gadget-ece6b7b/ipod.c"; echo MAKE >"$root/usr/src/ipod-gadget-ece6b7b/dkms.conf"
install_into --kernel "$kver" --binary "$work/v1"
check "online: install succeeds" test $? -eq 0
check "online: bluetoothd restarts after a crash" test -f "$root/$dropin"
src="$(echo "$root"/usr/src/ipod-gadget-ece6b7b-p*)"; dver="${src##*/ipod-gadget-}"
check "online: both patches applied in order" grep -qx three "$src/ipod.c"
check "online: DKMS version names the patch set" grep -qx "PACKAGE_VERSION=\"$dver\"" "$src/dkms.conf"
check "online: patched version installed" logged "dkms install --force -m ipod-gadget -v $dver -k $kver"
check "online: unpatched DKMS version removed" logged "dkms remove ipod-gadget/ece6b7b --all"
check "online: unpatched source tree removed" test ! -e "$root/usr/src/ipod-gadget-ece6b7b"
printf -- '--- a/gadget/ipod.c\n+++ b/gadget/ipod.c\n@@ -1 +1 @@\n-three\n+four\n' >"$bundle/deploy/kernel/patches/0003-fixture.patch"
install_into --kernel "$kver" --binary "$work/v1"
check "online: other patches give another DKMS version" logged "dkms remove ipod-gadget/$dver --all"
fake_modules "$bundle/dist/modules/$kver" "$kver"
install_into --kernel "$kver"
check "prebuilt modules replace DKMS ones" sh -c "grep -q '^dkms remove' '$work/log' && ! ls '$root'/usr/src/ipod-gadget-* 2>/dev/null"
check "online without --binary keeps the installed binary" cmp -s "$work/v1" "$root/usr/local/bin/jaguarconnect"
new_bundle; rm -r "$bundle/dist"; new_root; mkdir -p "$root/usr/lib/modules/$kver/build"
printf -- '--- a/gadget/ipod.c\n+++ b/gadget/ipod.c\n@@ -1 +1 @@\n-nope\n+x\n' >"$bundle/deploy/kernel/patches/0002-fixture.patch"
install_into --kernel "$kver" --binary "$work/v1"
check "online: a patch that does not apply stops the install" test $? -ne 0
echo other >"$root/usr/bin/bluealsa-aplay"
install_into --kernel "$kver" --binary "$work/v1"
check "online: another bluealsa-aplay stops the install" grep -q "Exiting PCM worker" "$work/out"
check "online: and nothing is built" sh -c "! grep -q '^dkms \(add\|build\|install\)' '$work/log'"

# --- build checks ------------------------------------------------------------------------
new_bundle
# shellcheck disable=SC2016 # expands in the inner shell
check "release: modules are accepted in a UTF-8 locale too" \
    env LC_ALL=C.UTF-8 bash -c '. "$1/deploy/pins.sh"; check_modules "$1/dist/modules/$KVER" "$KVER"' - "$bundle"
app_check() { # app_check DIRTY GO-VERSION-OUTPUT: check_binary for commit abc123
    # shellcheck source=../image/common.sh disable=SC2030,SC2031,SC2034
    (. "$here/../image/common.sh"; COMMIT=abc123 DIRTY=$1; STUB_GO="$2" check_binary "$work/v1") >/dev/null 2>&1
}
check "release: app of this commit is accepted" app_check 0 $'build\tvcs.revision=abc123\nbuild\tvcs.modified=false'
check "release: app of another commit is refused" eval '! app_check 1 $'"'build\tvcs.revision=def456\nbuild\tvcs.modified=false'"
check "release: app from a modified tree is refused" eval '! app_check 0 $'"'build\tvcs.revision=abc123\nbuild\tvcs.modified=true'"
check "dev build: app from a modified tree is accepted" app_check 1 $'build\tvcs.revision=abc123\nbuild\tvcs.modified=true'

# --- imager-manifest.py ------------------------------------------------------------------
img="$work/My Träger #1"; mkdir "$img"; img="$img/jaguarconnect-test.img"
head -c 3000000 /dev/urandom >"$img"
raw_sha="$(sha "$img")"
xz -k "$img"
(cd "$(dirname "$img")" && python3 -I "$here/../image/imager-manifest.py" jaguarconnect-test.img.xz) >/dev/null
check "imager manifest: valid JSON with the size, hashes and path of the image" python3 -I - "$img" "$raw_sha" <<'PY'
import json, os, sys, urllib.parse
img, sha = sys.argv[1:]
m = json.load(open(img[:-4] + ".rpi-imager-manifest", encoding="utf-8"))
entry, = m["os_list"]
url = entry["url"]
assert url.startswith("file:///") and url.isascii() and not set(" #") & set(url), url
assert urllib.parse.unquote(url[7:]) == os.path.realpath(img + ".xz"), url
assert (entry["extract_size"], entry["extract_sha256"]) == (3000000, sha)
assert entry["image_download_size"] == os.path.getsize(img + ".xz")
assert entry["init_format"] == "systemd"
assert set(entry["devices"]) & set(m["imager"]["devices"][0]["tags"])
PY
head -c 2000000 "$img.xz" >"$work/cut.img.xz"
python3 -I "$here/../image/imager-manifest.py" "$work/cut.img.xz" >/dev/null 2>&1
check "imager manifest: a truncated image is refused" test $? -ne 0
check "imager manifest: and no manifest is written" test ! -e "$work/cut.rpi-imager-manifest"

echo "$((count - fail))/$count passed"
[ "$fail" -eq 0 ]
