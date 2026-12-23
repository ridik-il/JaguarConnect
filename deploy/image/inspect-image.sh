#!/bin/bash
# Check a JaguarConnect image offline, without root: partitions via sfdisk, ext4 via debugfs,
# FAT via mtools (taken from `apt-get download mtools` when not installed).
# Usage: inspect-image.sh IMAGE(.img|.img.xz) [--work DIR]
# Exit status: 0 all checks pass, 1 something is missing or wrong.
set -euo pipefail
# shellcheck source=common.sh
. "$(dirname "${BASH_SOURCE[0]}")/common.sh"

src="${1:?usage: inspect-image.sh IMAGE [--work DIR]}"
work="$repo/build"
[ "${2:-}" != --work ] || work="${3:?--work needs a directory}"
mkdir -p "$work"

img="$src"
if [ "${src%.xz}" != "$src" ]; then
    img="$work/inspect.img"
    step "Decompress $(basename "$src")"
    xz -dc "$src" >"$img"
    trap 'rm -f "$img"' EXIT
fi

if ! command -v mdir >/dev/null; then
    mt="$work/tools/mtools"
    if [ ! -x "$mt/usr/bin/mdir" ]; then
        step "Fetch mtools (apt-get download, unpacked locally)"
        mkdir -p "$work/tools"
        (cd "$work/tools" && apt-get download -q mtools && dpkg-deb -x mtools_*.deb "$mt")
    fi
    PATH="$mt/usr/bin:$PATH"
fi
export MTOOLS_SKIP_CHECK=1

bad=0
ok() { printf 'ok       %s\n' "$*"; }
missing() { printf 'MISSING  %s\n' "$*"; bad=1; }
fail() { printf 'FAIL     %s\n' "$*"; bad=1; }
expect() { # expect DESCRIPTION COMMAND...: ok if the command succeeds, else MISSING
    local d="$1"; shift
    if "$@" >/dev/null 2>&1; then ok "$d"; else missing "$d"; fi
}

step "Partition table"
sfdisk -d "$img"
read -r boff _ < <(part "$img" 1)
read -r roff _ < <(part "$img" 2)
fat="$img@@$boff"
ext="$img?offset=$roff"
debugfs -R "stats" "$ext" 2>/dev/null | grep -q '^Filesystem magic number:  0xEF53' \
    || { fail "partition 2 is not ext4"; exit 1; }
mdir -i "$fat" ::/ >/dev/null || { fail "partition 1 is not FAT"; exit 1; }

rd() { debugfs -R "$1" "$ext" 2>/dev/null; }              # run one debugfs request
has() { rd "stat $1" | grep -q '^Inode:'; }                   # path exists in root fs
cat_root() { rd "cat $1"; }
names() { rd "ls -p $1" | awk -F/ '$6 != "" && $6 != "." && $6 != ".." {print $6}'; } # directory entries
# shellcheck disable=SC2329 # called through expect
link_to() { rd "stat $1" | grep -q "Fast link dest: \"$2\""; } # symlink with this target
fat_has() { mdir -b -i "$fat" "::/$1" >/dev/null 2>&1; }
fat_sum() { mcopy -n -i "$fat" "::/$1" - 2>/dev/null | sha256sum | cut -d' ' -f1; }
root_sum() { cat_root "$1" | sha256sum | cut -d' ' -f1; }
pkg() { # pkg NAME: print "<dpkg status>|<version>" from the image's dpkg status
    printf '%s\n' "$status" | awk -v p="$1" 'BEGIN { RS = "" } index($0, "Package: " p "\n") == 1 {
        n = split($0, l, "\n"); for (i = 1; i <= n; i++) {
            if (l[i] ~ /^Status: /) s = substr(l[i], 9); if (l[i] ~ /^Version: /) v = substr(l[i], 10) }
        print s "|" v }'
}
status="$(cat_root /var/lib/dpkg/status)"

step "Stock first-boot and Imager hooks (must be intact)"
cmdline="$(mtype -i "$fat" ::/cmdline.txt)"
if grep -q 'init=/usr/lib/raspberrypi-sys-mods/firstboot' <<<"$cmdline"; then ok "cmdline.txt runs firstboot (resize, custom.toml, SSH keys)"; else fail "cmdline.txt lost the firstboot hook"; fi
expect "firstboot script present" has /usr/lib/raspberrypi-sys-mods/firstboot
expect "initramfs resize hook present" has /usr/share/initramfs-tools/scripts/local-premount/firstboot
expect "custom.toml support (init_config)" has /usr/lib/raspberrypi-sys-mods/init_config
expect "userconfig.service enabled" link_to /etc/systemd/system/multi-user.target.wants/userconfig.service /lib/systemd/system/userconfig.service
expect "regenerate_ssh_host_keys.service enabled" link_to /etc/systemd/system/multi-user.target.wants/regenerate_ssh_host_keys.service /lib/systemd/system/regenerate_ssh_host_keys.service
expect "sshswitch.service enabled (boot-partition ssh file)" link_to /etc/systemd/system/multi-user.target.wants/sshswitch.service /lib/systemd/system/sshswitch.service
expect "avahi-daemon enabled (<hostname>.local)" link_to /etc/systemd/system/multi-user.target.wants/avahi-daemon.service /lib/systemd/system/avahi-daemon.service

step "No credentials"
for f in firstrun.sh userconf.txt userconf custom.toml wpa_supplicant.conf ssh ssh.txt; do
    if fat_has "$f"; then fail "boot partition has $f"; else ok "boot partition has no $f"; fi
done
keys="$(rd "ls -p /etc/ssh" | awk -F/ '$6 ~ /^ssh_host_/ {print $6}')"
if [ -z "$keys" ]; then ok "no SSH host keys (regenerated on first boot)"; else fail "SSH host keys present: $keys"; fi
mid="$(rd "stat /etc/machine-id" | awk '/Size: / {print $NF; exit}')"
if [ "$mid" = 0 ]; then ok "machine-id empty"; else fail "machine-id is set (size $mid)"; fi
pw="$(cat_root /etc/shadow | awk -F: '$2 !~ /^[!*]/ {print $1}')"
if [ -z "$pw" ]; then ok "no account has a usable password"; else fail "accounts with a password: $pw"; fi
for d in /root $(names /home | sed 's|^|/home/|'); do
    f="$(names "$d/.ssh")"   # the stock image has an empty /root/.ssh
    if [ -z "$f" ]; then ok "no SSH keys in $d"; else fail "$d/.ssh has: $f"; fi
done
if has /etc/jaguarconnect/phones; then fail "phone list present"; else ok "no phone list"; fi
bonds="$(names /var/lib/bluetooth)"
if [ -z "$bonds" ]; then ok "no Bluetooth adapters or bonds"; else fail "Bluetooth state present: $bonds"; fi
if grep -qE '^[[:space:]]*(network=|psk=)' <<<"$(cat_root /etc/wpa_supplicant/wpa_supplicant.conf)"; then fail "wpa_supplicant.conf has a network"; else ok "wpa_supplicant.conf has no network"; fi
if grep -qx 'PasswordAuthentication no' <<<"$(cat_root /etc/ssh/sshd_config.d/10-jaguarconnect.conf)"; then ok "SSH refuses passwords"; else fail "SSH does not refuse passwords"; fi
nm="$(names /etc/NetworkManager/system-connections)"
if [ -z "$nm" ]; then ok "no Wi-Fi connections stored"; else fail "Wi-Fi connections stored: $nm"; fi

step "JaguarConnect files"
for f in /usr/local/bin/jaguarconnect /usr/local/sbin/jaguarconnect-pair /usr/local/sbin/jaguarconnect-reconnect \
    /usr/local/sbin/jaguarconnect-uptime /usr/local/sbin/jaguarconnect-diag /etc/udev/rules.d/70-jaguarconnect.rules /etc/asound.conf \
    /etc/systemd/journald.conf.d/jaguarconnect.conf /etc/tmpfiles.d/jaguarconnect.conf \
    /etc/systemd/system/bluealsa.service.d/a2dp-sink.conf \
    /etc/systemd/system/bluetooth.service.d/restart.conf /etc/ssh/sshd_config.d/10-jaguarconnect.conf \
    /opt/jaguarconnect/deploy/install.sh /opt/jaguarconnect/deploy/pins.sh /opt/jaguarconnect/MANIFEST \
    /opt/jaguarconnect/LICENSE /opt/jaguarconnect/THIRD_PARTY.md; do
    expect "$f" has "$f"
done
if grep -qx 'dtoverlay=dwc2,dr_mode=peripheral' <<<"$(mtype -i "$fat" ::/config.txt)"; then ok "config.txt: dwc2 peripheral overlay"; else missing "config.txt: dwc2 peripheral overlay"; fi
if [ "$(cat_root /etc/hostname)" = jaguarconnect ]; then ok "hostname jaguarconnect"; else missing "hostname jaguarconnect"; fi

if grep -q '^jaguarconnect:' <<<"$(cat_root /etc/passwd)"; then ok "user jaguarconnect"; else missing "user jaguarconnect"; fi
for g in audio bluetooth; do
    if grep -qE "^$g:[^:]*:[0-9]+:(.*,)?jaguarconnect(,|\$)" <<<"$(cat_root /etc/group)"; then ok "jaguarconnect is in group $g"; else missing "jaguarconnect in group $g"; fi
done
# bluealsa-aplay-ipod.service waits for this message to recover from a stalled car.
if [ "$(cat_root /usr/bin/bluealsa-aplay | LC_ALL=C grep -ac 'Exiting PCM worker')" != 0 ]; then ok "bluealsa-aplay logs when a playback thread ends"; else fail "bluealsa-aplay has no \"Exiting PCM worker\" message"; fi

step "Units enabled"
w=/etc/systemd/system
for u in jaguarconnect-gadget.service jaguarconnect.service bluealsa-aplay-ipod.service; do
    expect "$u (multi-user)" link_to "$w/multi-user.target.wants/$u" "$w/$u"
done
expect "jaguarconnect-uptime.service (sysinit)" link_to "$w/sysinit.target.wants/jaguarconnect-uptime.service" "$w/jaguarconnect-uptime.service"
expect "jaguarconnect-reconnect.timer" link_to "$w/timers.target.wants/jaguarconnect-reconnect.timer" "$w/jaguarconnect-reconnect.timer"
expect "bluealsa.service (bluetooth.target)" link_to "$w/bluetooth.target.wants/bluealsa.service" /lib/systemd/system/bluealsa.service
if has "$w/bluetooth.target.wants/bluealsa-aplay.service"; then fail "stock bluealsa-aplay.service still enabled"; else ok "stock bluealsa-aplay.service disabled"; fi

step "Kernel $KVER and modules"
info="$(cat_root "/lib/modules/$KVER/updates/jaguarconnect/BUILDINFO")"
for m in "${MODULES[@]}"; do
    if grep -qF "$(root_sum "/lib/modules/$KVER/updates/jaguarconnect/$m.ko")  $m.ko" <<<"$info"; then ok "$m.ko matches BUILDINFO"; else fail "$m.ko is missing or differs from BUILDINFO"; fi
done
if [ "$(grep '^patch: ' <<<"$info")" = "$(patch_lines)" ]; then ok "modules built with the current kernel patches"; else fail "modules not built with the current kernel patches"; fi
while read -r _ p sum; do
    if [ "$(root_sum "/opt/jaguarconnect/deploy/kernel/patches/$p")" = "$sum" ]; then ok "patch shipped: $p"; else missing "patch shipped: $p"; fi
done < <(patch_lines)
if names "/lib/modules/$KVER/updates/dkms" | grep -q g_ipod; then fail "DKMS copies of the modules present"; else ok "no DKMS copies of the modules"; fi
if cat_root "/lib/modules/$KVER/modules.dep" | grep -q '^updates/jaguarconnect/g_ipod_gadget.ko:'; then ok "modules.dep lists the modules (depmod ran)"; else missing "modules.dep entry for g_ipod_gadget"; fi
if has "/boot/vmlinuz-$KVER" && [ "$(fat_sum kernel8.img)" = "$(root_sum "/boot/vmlinuz-$KVER")" ]; then ok "kernel8.img is $KVER"; else missing "kernel8.img is $KVER"; fi
if has "/boot/initrd.img-$KVER" && [ "$(fat_sum initramfs8)" = "$(root_sum "/boot/initrd.img-$KVER")" ]; then ok "initramfs8 is $KVER"; else missing "initramfs8 is $KVER"; fi
for p in "${HELD[@]}"; do
    if [ "$(pkg "$p")" = "hold ok installed|$KPKG" ]; then ok "held: $p $KPKG"; else missing "held: $p $KPKG"; fi
done
for p in bluez-alsa-utils=4.0.0-2 libasound2-plugins=1.2.7.1-1 'bluez=5.66-*'; do
    # shellcheck disable=SC2254 # the version may be a glob
    case "$(pkg "${p%%=*}")" in
        *" ok installed|"${p#*=}) ok "installed: $p" ;;
        *) missing "installed: $p" ;;
    esac
done

if [ "$bad" -eq 0 ]; then echo "RESULT: all checks passed"; else echo "RESULT: some checks failed or are missing"; fi
exit "$bad"
