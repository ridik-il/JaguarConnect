#!/bin/bash
# Shell tests for jaguarconnect-pair, jaguarconnect-reconnect and install.sh dry-runs.
# Uses stubs on PATH (bluetoothctl, systemctl, apt-get, ...); no hardware or root needed.
# install.sh runs for real against a scratch tree via JC_TEST_ROOT. Usage: deploy/test/run.sh
set -u
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
bin="$here/../bin"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir "$work/path"
cp "$here/stub-bluetoothctl" "$work/path/bluetoothctl"
chmod +x "$work/path/bluetoothctl"
for c in sync systemctl apt-get apt-mark depmod dkms adduser usermod systemd-tmpfiles; do
    ln -s "$here/stub-cmd" "$work/path/$c"
done
export PATH="$work/path:$PATH" STUB_DIR="$work"
fail=0 count=0

check() { # check DESCRIPTION CONDITION-COMMAND...
    local desc="$1"; shift
    count=$((count + 1))
    if "$@"; then echo "ok   $desc"; else echo "FAIL $desc"; fail=$((fail + 1)); fi
}
reset() { : >"$work/log"; printf '%s\n' "$@" >"$work/devices"; unset STUB_NO_CONTROLLER; }
logged() { grep -qx -- "$1" "$work/log"; }
not_logged() { ! grep -qx -- "$1" "$work/log"; }
line_of() { grep -n -x -- "$1" "$work/log" | head -n1 | cut -d: -f1; }

# MAC|name|paired|trusted|connected
reset "AA:AA:AA:AA:AA:01|Phone|1|1|0"
"$bin/jaguarconnect-reconnect"
check "reconnect: paired+trusted phone gets connect" logged "connect AA:AA:AA:AA:AA:01"

reset "AA:AA:AA:AA:AA:01|Phone|1|1|1"
"$bin/jaguarconnect-reconnect"
check "reconnect: already connected phone is left alone" not_logged "connect AA:AA:AA:AA:AA:01"

reset "AA:AA:AA:AA:AA:02|Stranger|1|0|0"
"$bin/jaguarconnect-reconnect"
check "reconnect: untrusted device is ignored" not_logged "connect AA:AA:AA:AA:AA:02"

reset "AA:AA:AA:AA:AA:01|Phone|1|1|0"
STUB_NO_CONTROLLER=1 "$bin/jaguarconnect-reconnect"
check "reconnect: no controller yet exits 0" test $? -eq 0
check "reconnect: no controller yet sends no connect" not_logged "connect default"

reset "AA:AA:AA:AA:AA:03|New phone|1|0|0"
start=$SECONDS
"$bin/jaguarconnect-pair" 2 >/dev/null
check "pair: window lasts the requested time" test $((SECONDS - start)) -ge 2
check "pair: agent registered with NoInputNoOutput" logged "--agent NoInputNoOutput"
open=$(line_of "stdin: discoverable on"); close=$(line_of "stdin: discoverable off")
check "pair: discoverable on, then off" test -n "$open" -a -n "$close" -a "$open" -lt "$close"
open=$(line_of "stdin: pairable on"); close=$(line_of "stdin: pairable off")
check "pair: pairable on, then off" test -n "$open" -a -n "$close" -a "$open" -lt "$close"
check "pair: newly paired device is trusted after the window" logged "trust AA:AA:AA:AA:AA:03"
check "pair: bonds are flushed to disk after trusting" \
    test "$(line_of "trust AA:AA:AA:AA:AA:03")" -lt "$(line_of "sync ")"

reset "AA:AA:AA:AA:AA:03|New phone|1|0|0"
STUB_NO_CONTROLLER=1 "$bin/jaguarconnect-pair" 1 >/dev/null 2>&1
check "pair: no controller fails" test $? -ne 0
check "pair: no controller trusts nothing" not_logged "trust AA:AA:AA:AA:AA:03"


# --- install.sh modes against a fake bundle and a scratch root -------------------------
kver=6.12.119+rpt-rpi-v8
held="linux-image-rpi-v8 linux-headers-rpi-v8 linux-image-$kver linux-headers-$kver linux-image-rpi-2712 linux-headers-rpi-2712 linux-image-6.12.119+rpt-rpi-2712 linux-headers-6.12.119+rpt-rpi-2712"
bundle="$work/bundle"
mkdir -p "$bundle/dist/modules/$kver" "$bundle/dist/debs"
cp -r "$here/../bin" "$here/../etc" "$here/../systemd" "$bundle/"
mkdir "$bundle/deploy" && mv "$bundle/bin" "$bundle/etc" "$bundle/systemd" "$bundle/deploy/"
cp "$here/../install.sh" "$bundle/deploy/"
for m in g_ipod_audio g_ipod_hid g_ipod_gadget; do echo "$m" >"$bundle/dist/modules/$kver/$m.ko"; done
printf 'v1\n' >"$bundle/dist/jaguarconnect-linux-arm64"
: >"$bundle/dist/debs/bluez-alsa-utils_4.0.0-2_arm64.deb"
inst="$bundle/deploy/install.sh"

new_root() { # fresh scratch root with a stock-like config.txt, main.conf and asound.conf
    root="$work/root"; rm -rf "$root"
    mkdir -p "$root/boot/firmware" "$root/etc/bluetooth"
    printf '[cm5]\ndtoverlay=dwc2,dr_mode=host\n\n[all]\n' >"$root/boot/firmware/config.txt"
    cp "$root/boot/firmware/config.txt" "$work/config.orig"
    printf '#AutoEnable=true\n#DiscoverableTimeout = 0\n#PairableTimeout = 0\n' >"$root/etc/bluetooth/main.conf"
    printf 'user asound.conf\n' >"$root/etc/asound.conf"
}
install_into() { : >"$work/log"; JC_TEST_ROOT="$root" "$inst" "$@" >"$work/out" 2>&1; }

# Dry-runs print steps and change nothing.
for opt in "" --offline --rollback --uninstall "--image --kernel $kver"; do
    # shellcheck disable=SC2086
    out="$("$inst" --dry-run $opt 2>/dev/null)"
    check "install.sh --dry-run $opt prints steps" test -n "$out"
done
out="$("$inst" --dry-run 2>/dev/null)"
check "install.sh sets PairableTimeout 180" grep -q "PairableTimeout)\[\[:space:\]\]\*=.*= 180" <<<"$out"
check "install.sh sets DiscoverableTimeout 180" grep -q "DiscoverableTimeout)\[\[:space:\]\]\*=.*= 180" <<<"$out"
"$inst" --dry-run --image >/dev/null 2>&1
check "--image without --kernel is refused" test $? -eq 2

new_root
STUB_IS_ENABLED=enabled install_into --offline
check "offline: install succeeds" test $? -eq 0
check "offline: packages come from the bundle, apt sources ignored" \
    grep -q "^apt-get install -y --no-install-recommends -o Dir::Etc::SourceList=/dev/null -o Dir::Etc::SourceParts=/dev/null $bundle/deploy/../dist/debs/bluez-alsa-utils_4.0.0-2_arm64.deb" "$work/log"
check "offline: no apt-get update" not_logged "apt-get update"
check "offline: v8 and 2712 kernel packages held" logged "apt-mark hold $held"
check "offline: prebuilt modules installed for $kver" \
    test -f "$root/lib/modules/$kver/updates/jaguarconnect/g_ipod_gadget.ko"
check "offline: depmod for the bundled kernel" logged "depmod -a $kver"
check "offline: no DKMS" not_logged "dkms install --force -m ipod-gadget -v ece6b7b -k $kver"
check "offline: binary installed from the bundle" cmp -s "$bundle/dist/jaguarconnect-linux-arm64" "$root/usr/local/bin/jaguarconnect"
check "offline: overlay block appended" grep -qx "dtoverlay=dwc2,dr_mode=peripheral" "$root/boot/firmware/config.txt"
check "offline: units enabled" logged "systemctl enable bluetooth.service bluealsa.service jaguarconnect-gadget.service bluealsa-aplay-ipod.service jaguarconnect.service jaguarconnect-reconnect.timer"
check "offline: first install takes no rollback snapshot" test ! -e "$root/usr/local/lib/jaguarconnect.prev"

install_into --offline
check "re-run with same binary and units: no snapshot" test ! -e "$root/usr/local/lib/jaguarconnect.prev"
check "re-run: overlay block appended once" test "$(grep -c '^dtoverlay=dwc2,dr_mode=peripheral$' "$root/boot/firmware/config.txt")" -eq 1

echo "# older unit" >"$root/etc/systemd/system/jaguarconnect.service"
install_into --offline
check "changed unit, same binary: snapshot taken" \
    grep -qx "# older unit" "$root/usr/local/lib/jaguarconnect.prev/units/jaguarconnect.service"

printf 'v2\n' >"$work/v2"
install_into --offline --binary "$work/v2"
check "changed binary: previous binary kept" grep -qx v1 "$root/usr/local/lib/jaguarconnect.prev/jaguarconnect"
install_into --rollback
check "rollback restores the previous binary" grep -qx v1 "$root/usr/local/bin/jaguarconnect"
check "rollback restarts the app and player" logged "systemctl restart jaguarconnect.service bluealsa-aplay-ipod.service"

install_into --uninstall
check "uninstall: succeeds" test $? -eq 0
check "uninstall: config.txt back to the original" cmp -s "$work/config.orig" "$root/boot/firmware/config.txt"
check "uninstall: pre-existing asound.conf restored" grep -qx "user asound.conf" "$root/etc/asound.conf"
check "uninstall: empty bluealsa.service.d removed" test ! -e "$root/etc/systemd/system/bluealsa.service.d"
check "uninstall: bluealsa-aplay re-enabled (was enabled)" logged "systemctl enable bluealsa-aplay.service"
check "uninstall: kernel holds released" logged "apt-mark unhold $held"
check "uninstall: prebuilt modules removed" test ! -e "$root/lib/modules/$kver/updates/jaguarconnect"
install_into --uninstall
check "uninstall again (nothing left to remove): succeeds" test $? -eq 0

new_root; rm "$root/etc/asound.conf"
STUB_IS_ENABLED=disabled install_into --offline
install_into --uninstall
check "uninstall: bluealsa-aplay left disabled (was disabled)" not_logged "systemctl enable bluealsa-aplay.service"
check "uninstall: our asound.conf removed when none existed" test ! -e "$root/etc/asound.conf"

new_root
install_into --image --kernel "$kver"
check "image: install succeeds" test $? -eq 0
check "image: no daemon-reload in a chroot" not_logged "systemctl daemon-reload"
check "image: units enabled" grep -q "^systemctl enable .*jaguarconnect.service" "$work/log"

new_root
install_into --offline --kernel 6.1.0-other
check "offline with no matching modules fails" test $? -ne 0
check "offline with no matching modules does not try DKMS" not_logged "dkms add -m ipod-gadget -v ece6b7b"

# --- jaguarconnect-diag masking --------------------------------------------------------
reset "AA:AA:AA:AA:AA:07|Li|1|1|0" "AA:AA:AA:AA:AA:08|Ann's iPhone|1|1|0"
diag_out="$("$bin/jaguarconnect-diag" "$work" 2>/dev/null)"
mkdir "$work/diag" && tar -C "$work/diag" -xzf "$diag_out"
d="$(echo "$work"/diag/*)"
check "diag: short device name does not mangle other output" grep -q "Linux" "$d/uname.txt"
check "diag: device names masked in the paired list" \
    test "$(grep -c '<device>' "$d/bluetoothctl-paired.txt")" -eq 2
check "diag: long device name not present anywhere" sh -c "! grep -rq \"Ann's iPhone\" '$d'"
check "diag: addresses masked except last octet" grep -q "XX:XX:XX:XX:XX:08" "$d/bluetoothctl-paired.txt"

echo "$((count - fail))/$count passed"
[ "$fail" -eq 0 ]
