#!/bin/bash
# Runs inside the guest as root (installed and started by user-data.yaml).
# Evidence goes to /root/evidence.log and is PUT back to the container.
S=http://10.0.2.2:8000
L=/root/evidence.log; : > $L
W=/root/w; rm -rf $W; mkdir -p $W; cd $W || exit
exec > >(tee -a $L /dev/ttyS0) 2>&1
sec() { echo; echo "##### $*"; }
echo "==BEGIN=="
sec uname; uname -a; uname -r
sec "modinfo dummy_hcd"; modinfo dummy_hcd | head -5
sec "build ipod-gadget (pinned SHA ece6b7b...)"
curl -sf $S/ipod-gadget.tgz -o ipod.tgz && sha256sum ipod.tgz
tar xzf ipod.tgz && cd ipod-gadget-*/gadget || exit
# No patches on the default (kernel 6.12) path. COMPAT_SED=1 is the Debian 12 / 6.1 workaround.
[ -f /root/compat ] && sed -i 's/KERNEL_VERSION(6,12,34)/KERNEL_VERSION(6,1,0)/' ipod.h
make 2>&1 | grep -E "error|warning: |LD|\.ko" | tail -8; ls -l ./*.ko
GAD=$PWD

attempt() {   # $1 label, $2 g_ipod_gadget args
  sec "ATTEMPT $1: load modules ($2)"
  dmesg -C; modprobe snd-pcm; modprobe libcomposite; modprobe snd-usb-audio; modprobe usbhid; modprobe dummy_hcd
  insmod "$GAD"/g_ipod_audio.ko; insmod "$GAD"/g_ipod_hid.ko
  # shellcheck disable=SC2086
  insmod "$GAD"/g_ipod_gadget.ko $2
  lsmod | grep -E "ipod|dummy|composite|snd_usb"
  ls -l /dev/iap0
  sec "dmesg from module load through binding"; dmesg | grep -v "NOTICE\|^\*\*" | head -60
  sec "hold iap0 open + HID test"
  rm -f /tmp/hid.status
  python3 -I /root/hid_test.py > /root/hid.log 2>&1 &
  HID=$!
  for _ in $(seq 1 45); do grep -q "^done\|^FAIL" /tmp/hid.status 2>/dev/null && break; sleep 2; done
  cat /tmp/hid.status /root/hid.log
  sec "dmesg (usb/gadget)"; dmesg | grep -iE "usb|gadget|ipod|hid|dummy" | tail -30
  sec "lsusb"; lsusb
  sec "lsusb -v -d 05ac:1297"; lsusb -v -d 05ac:1297 2>&1 | head -300
}

cleanup() { kill $HID 2>/dev/null; sleep 1; rmmod g_ipod_gadget g_ipod_hid g_ipod_audio dummy_hcd 2>&1; }

attempt default ""
if false; then   # swap_configs=1 retry: disabled after run 4 showed it does not change the outcome
  cleanup
  attempt swap_configs=1 "swap_configs=1"
fi

sec "hidraw report descriptor"; ls -l /dev/hidraw*; H=$(find /dev -name "hidraw*" | sort | tail -1)
[ -n "$H" ] && python3 -I - "$H" <<'PY'
import fcntl, struct, sys, os
fd = os.open(sys.argv[1], os.O_RDWR)
buf = bytearray(4); fcntl.ioctl(fd, 0x80044801, buf)  # HIDIOCGRDESCSIZE
n = struct.unpack("i", buf)[0]
d = bytearray(4 + 4096); struct.pack_into("I", d, 0, n)
fcntl.ioctl(fd, 0x90044802, d)  # HIDIOCGRDESC
print("report descriptor size", n); print(bytes(d[4:4+n]).hex())
PY
sec "cards"; cat /proc/asound/cards; arecord -l; aplay -l
sec "PCM capture through dummy_hcd"
mkdir -p out
python3 -I /root/gen_pcm.py out/ref.wav --tail 1
HOSTCARD=$(awk '/USB-Audio/ {print $1}' /proc/asound/cards | head -1)
GADCARD=$(awk '/ipod|iPod/ && !/USB-Audio/ {print $1}' /proc/asound/cards | head -1)
echo "host card=$HOSTCARD gadget card=$GADCARD"
if [ -n "$HOSTCARD" ] && [ -n "$GADCARD" ]; then
  arecord -D hw:"$HOSTCARD",0 -f S16_LE -r 44100 -c 2 -d 9 out/cap.wav &
  AR=$!; sleep 2
  aplay -D plughw:"$GADCARD",0 out/ref.wav; echo "aplay rc=$?"
  wait $AR; echo "arecord rc=$?"
  ls -l out
  sec analyze; python3 -I /root/analyze_pcm.py out/cap.wav; echo "analyzer rc=$?"
  curl -sf -T out/cap.wav $S/cap.wav
fi
sec "dmesg tail"; dmesg | tail -15
echo "==END=="
sleep 1
curl -sf -T $L $S/evidence.log
sync; systemctl poweroff
