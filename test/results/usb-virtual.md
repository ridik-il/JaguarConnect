# Virtual USB test with dummy_hcd: result

Date: 2026-12-18. Not validated on RPi hardware or a car. This tests the
gadget code against a stock Debian kernel and `dummy_udc` only.

## Verdict

The VM approach works, but dummy_hcd cannot test the audio path. The
ipod-gadget modules at `ece6b7b`, unpatched, build and load on kernel
6.12.122 and enumerate, but `g_ipod_audio` never binds, so the UAC1
interfaces are missing and the HID, hidraw and PCM checks could not run.

Cause (confirmed from kernel source, v6.12 `drivers/usb/gadget/udc/dummy_hcd.c`):
the header says "The emulation does not include isochronous transfers!"; in
`ep_info[]` the `-iso` endpoints are commented out ("we don't provide
isochronous endpoints since we don't support them"); `dummy_timer` fails
every `PIPE_ISOCHRONOUS` URB with `-EINVAL`. So `usb_ep_autoconfig()` for
ipod_audio's isochronous IN endpoint cannot succeed on dummy_udc. This is an
environment limit, not evidence of a Pi or dwc2 defect.

Validated: VID/PID 05ac:1297, two configurations, module load order, and an
unpatched build on 6.12. Not validatable with dummy_hcd at all: UAC1 audio,
and therefore the configuration-2 HID path (it shares the configuration with
audio and its use needs the audio function bound).

Upstream robustness issue (not patched): `ipod_gadget.c: ipod_config_bind()`
ignores the return value of `usb_add_function(conf, ipod_audio_f)`. A failed
audio bind silently leaves a HID-only configuration, and selecting it
panics `composite_setup` in libcomposite (NULL interface-table entry).

## Environment (pinned)

- Container: `debian@sha256:1d04200c2ece1d4d75a2a6f8e11ebce7d86a2ae28b34bb2c9cbb3ee9f4953e75`, unprivileged, `apt install qemu-system-x86`, QEMU TCG.
- Guest image: `debian-13-genericcloud-amd64.qcow2`, SHA-512 `95353a3ba8480eb3560ccbb6cff82738d9d0fb066cc30fff9ce8d6978468f8cb82d5b935b8f150d3f481f33dba62be6b2236e7a79111e33569762269867a2e42` (from the image directory's SHA512SUMS). The cloud kernel has no USB/sound, so `linux-image-amd64` replaces it.
- ipod-gadget tarball of `ece6b7b0b29dacb7be0cf9f6436fc390892969e8`, SHA-256 `68b21c51a79ae9e7c520f931bb0339e23b1c554e06517bd1506bc0e7a610ba37`. No patches.
- Guest: `uname -r` = `6.12.122+deb13-amd64`; `modinfo dummy_hcd` finds `/lib/modules/6.12.122+deb13-amd64/kernel/drivers/usb/gadget/udc/dummy_hcd.ko.xz`, so no out-of-tree build.
- Commands: `run.sh /home/riyad/jc-work/usbvm` then `RERUN=1 run.sh ...` (see README). Logs: `/home/riyad/jc-work/usbvm/logs/` (`evidence-trixie2.log` is the reference).

## What worked (6.12, unpatched)

- Build: all three modules (`g_ipod_audio`, `g_ipod_hid`, `g_ipod_gadget`) compile with no errors.
- Load order, as in the ipod-gadget README and `deploy/systemd/jaguarconnect-gadget.service`: `snd-pcm`, `libcomposite` first, then `g_ipod_audio`, `g_ipod_hid`, `g_ipod_gadget`. `g_ipod_audio` needs `snd-pcm` loaded: plain `insmod` fails with unknown `snd_pcm_*` symbols, `modprobe` resolves it.
- With `/dev/iap0` held open ("ipod_hid_dev_open", "activating") the dummy host enumerates `05ac:1297` (full speed), 2 configurations.

dmesg from load to binding (trimmed):

```
ipod-gadget: init
g_ipod gadget.0: = ipod_bind()
g_ipod gadget.0: = ipod_config_ptp_bind()
ipod-gadget-hid: ipod_hid_alloc()
g_ipod gadget.0: = ipod_config_bind()
g_ipod gadget.0: = ipod_audio_bind()
g_ipod gadget.0: = ipod_hid_bind(), deactivs=1
g_ipod gadget.0: g_ipod ready
ipod-gadget-hid: ipod_hid_dev_open() / activating
usb 1-1: new full-speed USB device number 2 using dummy_hcd
usb 1-1: config 2 has 1 interface, different from the descriptor's value: 3
usb 1-1: config 2 has no interface number 0
usb 1-1: New USB device found, idVendor=05ac, idProduct=1297, bcdDevice= 6.12
usb-storage 1-1:1.0: USB Mass Storage device detected
```

## What failed (6.12, unpatched)

`lsusb -v -d 05ac:1297`:

- configuration 1: Mass Storage (bulk-only SCSI), 1 interface, wTotalLength 0x20.
- configuration 2: HID only (interface number 2, report descriptor length 96, 1 interrupt IN endpoint), wTotalLength 0x22. No UAC1 AudioControl (0) or AudioStreaming (1) interfaces, although the kernel notes the header says 3.
- The HID report descriptor could not be read (no hidraw node); no `/dev/hidraw*`; `/proc/asound/cards`: no sound cards (no `iPod USB` gadget card, no host snd-usb-audio card). The PCM loopback, analyzer numbers and `hid_test.py` exchange did not run.

Default configuration: the Linux host binds configuration 1 (Mass Storage) and loads usb-storage. A car head unit chooses its own configuration, so this says nothing about the car. The README's `swap_configs=1` swaps the values; on 6.1 it left the host on Mass Storage and the HID configuration still alone (run on 6.1 only).

Selecting configuration 2 by hand (`bConfigurationValue`) panicked the guest on both kernels with a NULL dereference in `composite_setup [libcomposite]` (a SET_CONFIGURATION with no function behind interface 0). Reproduction is opt-in in `hid_test.py` (`touch /root/switch-config`); logs `serial-trixie-panic.log` and `serial-run5-panic.log`.

### Where binding fails (read only, not patched)

- `ipod_gadget.c: ipod_config_bind()` calls `usb_add_function(conf, ipod_audio_f)` and ignores the return value. dmesg shows `ipod_audio_bind()` was entered, but no card appears, so the audio function's bind returned an error that was dropped and the function was removed from the configuration. The HID function, added second, binds.
- The audio bind error is the isochronous endpoint autoconfig failing on dummy_udc (see Verdict); no message is printed because the return value is dropped.

## Deploy files (read only)

`deploy/systemd/jaguarconnect-gadget.service` runs `modprobe -a dwc2 libcomposite usb_f_mass_storage g_ipod_audio g_ipod_hid g_ipod_gadget`. That order matches the one used here (audio, hid, then gadget, libcomposite first), and `modprobe` pulls in `snd-pcm`, so the `insmod` symbol failure does not apply. `deploy/install.sh` installs the three modules via prebuilt files or DKMS (`MODULES=(g_ipod_audio g_ipod_hid g_ipod_gadget)`); it does not load them. `usb_f_mass_storage` is listed explicitly, which fits `ipod_bind()` requesting the "mass_storage" function. Neither file passes `swap_configs` or `product_id`.

## Not validated

HID transport both ways, report descriptor, `iPodUSB` card, PCM through the analyzer, jaguarconnect against `/dev/iap0`, anything on dwc2 or on 6.12.119 specifically (tested 6.12.122).

## Footnote: Debian 12, kernel 6.1.0-59

The unmodified source fails to build there (`struct hid_descriptor` has no member `desc`; Debian's 6.1.195 carries the `rpt_desc` rename). A one-line `sed` of the version guard in `ipod.h` (`6,12,34` to `6,1,0`; `/root/compat`) builds it. Behaviour is identical to 6.12: same descriptors, same missing UAC1 interfaces, same panic on manual configuration selection. Evidence: `logs/evidence-run4.log`.

## Resources

Peak about 2.7 GB under `/home/riyad/jc-work/usbvm`; guest images deleted afterwards. Container `jc-usbvm` removed.
