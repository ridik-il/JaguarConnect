#!/bin/bash
# Host-side driver. Unprivileged container (no --privileged, no devices) runs
# qemu-system-x86_64 with TCG; the guest fetches its inputs from a python http
# server in the same container (10.0.2.2 in qemu user networking).
# Usage: run.sh WORKDIR     (WORKDIR must hold dl/ with the pinned downloads)
set -eu
HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
W=${1:?workdir}
IMG=debian@sha256:1d04200c2ece1d4d75a2a6f8e11ebce7d86a2ae28b34bb2c9cbb3ee9f4953e75
# DEBIAN=13 (default, kernel 6.12.x, close to the RPi target) or DEBIAN=12 (kernel 6.1, needs COMPAT_SED=1)
case "${DEBIAN:-13}" in
  13) QCOW=dl13/debian-13-genericcloud-amd64.qcow2
      QCOW_SHA512=95353a3ba8480eb3560ccbb6cff82738d9d0fb066cc30fff9ce8d6978468f8cb82d5b935b8f150d3f481f33dba62be6b2236e7a79111e33569762269867a2e42 ;;
  12) QCOW=dl/debian-12-genericcloud-amd64.qcow2
      QCOW_SHA512=13fdbdd402156a8ba32e985c5fdf25288d6be4e0adb24a99ae3201335d0ccc960cdb484dcb9378ed7706cf56f3294bba74a4e81e2def278f3e7881abbd16d368 ;;
esac
GADGET_SHA256=68b21c51a79ae9e7c520f931bb0339e23b1c554e06517bd1506bc0e7a610ba37
cd "$W"
echo "$QCOW_SHA512  $QCOW" | sha512sum -c -
echo "$GADGET_SHA256  dl/ipod/ipod-gadget.tgz" | sha256sum -c -
rm -rf share; [ "${RERUN:-0}" = 1 ] || rm -rf vm; mkdir -p share/seed vm
cp "$HERE"/{guest-test.sh,hid_test.py,upload-server.py} "$REPO"/test/audio/{gen_pcm.py,analyze_pcm.py} dl/ipod/ipod-gadget.tgz share/
if [ "${RERUN:-0}" = 1 ]; then   # keep vm/disk.qcow2 (kernel + toolchain already installed)
  cp "$HERE/user-data-rerun.yaml" share/seed/user-data
  printf 'instance-id: jc-usbvm-%s\nlocal-hostname: jcvm\n' "$(date +%s)" > share/seed/meta-data
else
  cp "$HERE/user-data.yaml" share/seed/user-data
  printf 'instance-id: jc-usbvm\nlocal-hostname: jcvm\n' > share/seed/meta-data
  cp "$QCOW" vm/disk.qcow2
fi
docker run --rm -e RERUN="${RERUN:-0}" --name jc-usbvm -v "$W/share:/share:ro" -v "$W/vm:/vm" -w /vm "$IMG" bash -c '
set -e
apt-get update -qq >/dev/null; apt-get install -y -qq qemu-system-x86 qemu-utils python3 >/dev/null
[ "${RERUN:-0}" = 1 ] || qemu-img resize disk.qcow2 6G; rm -f serial.log
rm -rf /vm/out; (python3 /share/upload-server.py >/dev/null 2>&1 &); sleep 1
timeout ${VM_TIMEOUT:-5400} qemu-system-x86_64 -machine q35 -cpu max -m 2048 -smp 4 -accel tcg,thread=multi \
  -drive file=disk.qcow2,if=virtio -nic user,model=virtio-net-pci \
  -smbios "type=1,serial=ds=nocloud-net;s=http://10.0.2.2:8000/seed/" \
  -display none -serial file:/vm/serial.log -monitor none
' 
