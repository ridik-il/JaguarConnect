# Virtual USB test (dummy_hcd in a QEMU guest)

Goal: exercise the oandrew/ipod-gadget modules without a Raspberry Pi, by
loading them next to `dummy_hcd` in a throwaway guest. This tests the gadget
code and its descriptors on a stock Debian kernel. It does not test the RPi
kernel, the RPi UDC, or any car head unit.

Why a VM: the dev host kernel (7.0.0-44-generic) has `CONFIG_USB_DUMMY_HCD`
unset and must not change. No `/dev/kvm`, no sudo, no user namespaces.

## How it works

`run.sh WORKDIR` starts an unprivileged `debian:bookworm` container (pinned by
digest, no `--privileged`, no devices). Inside it, `qemu-system-x86_64` (TCG)
boots the Debian 13 (kernel 6.12) genericcloud image, pinned by SHA-512 (`DEBIAN=12` selects Debian 12 / 6.1). cloud-init installs
the stock `linux-image-amd64` + headers, reboots, and `guest-test.sh` runs:
build ipod-gadget (pinned SHA, no patches; Debian 12 needs a compat sed via `/root/compat`), load
`libcomposite`, `dummy_hcd`, `g_ipod_*`, hold `/dev/iap0` open, check
enumeration, descriptors, HID, and PCM. Evidence returns by HTTP PUT to the
container (`upload-server.py`) into `WORKDIR/vm/out/evidence.log`.

```sh
mkdir -p $W/dl/ipod $W/dl13    # place ipod-gadget.tgz in dl/ipod and the pinned qcow2 in dl13/ (SHAs in run.sh)
test/usb-virtual/run.sh $W     # first run: ~15 min under TCG (apt + initramfs dominate)
RERUN=1 test/usb-virtual/run.sh $W   # reuse the provisioned disk, ~4 min
```

Disk use: about 2.7 GB under `$W` (qcow2 grows to about 2.1 GB).

Files: `run.sh`, `user-data.yaml`, `user-data-rerun.yaml`, `guest-test.sh`,
`hid_test.py`, `upload-server.py`. The PCM step reuses `test/audio/gen_pcm.py`
and `analyze_pcm.py` unchanged.

Status: see `test/results/usb-virtual.md`. dummy_hcd has no isochronous
support (`dummy_hcd.c` v6.12: "The emulation does not include isochronous
transfers!"; `-iso` entries removed from `ep_info[]`; `dummy_timer` fails
isochronous URBs with `-EINVAL`), so ipod_audio's isochronous endpoint cannot
bind. This setup validates the build, module load order, VID/PID and the two
configurations only. UAC1 audio, PCM and the configuration-2 HID path need
real hardware (bench check in `HARDWARE_DAY.md`).
