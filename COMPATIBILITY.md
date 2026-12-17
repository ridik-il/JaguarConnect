# Compatibility

Status as of 2026-12-17. No hardware has been available. Items marked unverified will be tested on 2026-12-22.

## Known and unverified

| Area | Item | Status | Source |
|---|---|---|---|
| Upstream | ipod-gadget emulates an iPod over USB (UAC1 audio + HID iAP); creates ALSA card "iPodUSB" and `/dev/iap0` | Known | [README](https://github.com/oandrew/ipod-gadget) |
| Upstream | ipod-gadget works only if the host does not authenticate the iPod; tested with an Onkyo HT-R391 receiver, Pi Zero, BeagleBone Black, Nexus 5 | Known (per upstream) | [README](https://github.com/oandrew/ipod-gadget) |
| Upstream | Licences: ipod-gadget MIT (kernel modules declare `MODULE_LICENSE("GPL")`), oandrew/ipod MIT | Known | repo `LICENSE` files and module sources |
| Audio | USB PCM accepts 44100 Hz, S16_LE, stereo only; descriptor advertises nine rates (8000 to 48000 Hz) | Known | `gadget/ipod_audio.c` (`ipod_audio_hw`), `gadget/ipod.h` (`tSamFreq`) at commit `ece6b7b` |
| Audio | iPhone A2DP stream rate | Unverified; expected 44.1 kHz or 48 kHz SBC [assumed]. `plughw` resamples either to 44.1 kHz | test on 2026-12-22 |
| Audio | BlueALSA packaged in Bookworm as `bluez-alsa-utils` 4.0.0-2, no AAC dependency | Known | [Debian package index](https://deb.debian.org/debian/dists/bookworm/main/binary-arm64/Packages.xz) |
| Audio | Direct `bluealsa-aplay` to `iPodUSB` holds without drift or underruns | Unverified | test on 2026-12-22 |
| Pi | Pi Zero 2 W runs the 64-bit `rpi-v8` kernel; OTG port usable as USB device via `dtoverlay=dwc2,dr_mode=peripheral` | Overlay known; board behaviour unverified | [overlays README](https://github.com/raspberrypi/linux/blob/rpi-6.12.y/arch/arm/boot/dts/overlays/README) |
| Imager | Customisation tab (user, SSH keys, Wi-Fi) is offered for the pinned custom Bookworm image | Unverified | [Imager docs](https://www.raspberrypi.com/documentation/computers/imager.html#os-customisation) |
| Bluetooth | `jaguarconnect-pair` and `jaguarconnect-reconnect` logic against a stub `bluetoothctl` | Automated, passes (`deploy/test/run.sh`); real BlueZ and iPhone unverified | this repo |
| Pi | Power from the car USB port is enough, and survives ignition cycling | Unverified | test on 2026-12-22 |
| OS | Bookworm `linux-headers-rpi-v8` 1:6.12.119-1+rpt1 (kernel 6.12.119+rpt-rpi-v8) at 2026-12-17 | Known | [Raspberry Pi archive](https://archive.raspberrypi.com/debian/dists/bookworm/main/binary-arm64/Packages.gz) |
| OS | ipod-gadget at `ece6b7b` builds on 6.12.119 | Unverified; upstream commit message says it supports 6.12.34 and later | [upstream commit](https://github.com/oandrew/ipod-gadget/commit/ece6b7b0b29dacb7be0cf9f6436fc390892969e8) |
| OS | BlueZ 5.66 (Debian) / `bluetoothctl` options used by the scripts (`devices Paired`, `--agent`) | Unverified on Pi | [Debian package index](https://deb.debian.org/debian/dists/bookworm/main/binary-arm64/Packages.xz) |
| iPhone | AVRCP track metadata and position from Spotify reach BlueZ `MediaPlayer1` | Unverified | test on 2026-12-22 |
| iPhone | iPhone reconnects by itself at ignition | Unverified | test on 2026-12-22 |
| Vehicle | XF 2014 (X250 facelift) wired iPod/USB input accepts the emulated device | Unverified | test on 2026-12-22 |
| Vehicle | Which iAP features (metadata display, steering-wheel keys) the head unit uses | Unverified | test on 2026-12-22 |
| Vehicle | Owner manual iPod/USB section (supported models, behaviour) | Not yet read | [manuals.co.uk XF 2014](https://www.manuals.co.uk/jaguar/xf-2014/manual) |

## Jaguar references

[JaguarXf_CAN](https://github.com/rhysmorgan134/JaguarXf_CAN), [jaguar-xf-x250-can](https://github.com/fsfarmscaper/jaguar-xf-x250-can), [PiMost](https://hackaday.io/project/192188-pimost) and the [jaguarforums CAN thread](https://www.jaguarforums.com/forum/general-tech-help-7/can-bus-hacking-jaguar-xf-217412/) cover CAN and MOST buses and head-unit replacement. None of them describes the iPod/USB interface, and this project uses no CAN or MOST access. They give no evidence either way on head-unit acceptance.

## If the head unit rejects the device

Record `dmesg`, the app log and a trace, add them to the table above, and stop. The project does not bypass authentication or access controls.

## Hardware-day checklist (2026-12-22)

Run in order. Stop at the first failure and run `sudo jaguarconnect-diag`.

1. Verify the image checksum (INSTALLATION.md), flash, then bench over Wi-Fi SSH: run `deploy/install.sh`, reboot. Expect `dkms status` showing `ipod-gadget/ece6b7b ... installed` for `uname -r`.
2. `lsmod | grep g_ipod` lists `g_ipod_gadget`, `g_ipod_hid`, `g_ipod_audio`; `/dev/iap0` exists, group `jaguarconnect`.
3. `aplay -l` lists card `iPodUSB`.
4. `systemctl is-active jaguarconnect jaguarconnect-gadget bluealsa bluealsa-aplay-ipod` prints `active` four times.
5. `sudo jaguarconnect-pair`, pair the iPhone. Expect it in `bluetoothctl devices Trusted`; then wait 3 minutes (or until the window ends) and check that `bluetoothctl show` reports `Discoverable: no`, `Pairable: no`. Repeat once with the SSH session killed mid-window: BlueZ must still close the window within 180 s.
6. Play Spotify on the iPhone. Expect `bluealsa-aplay -L` to show the phone, and the app's log/UI to show title, artist, position and duration. Note the stream rate and codec.
7. Plug the Pi's data port into the car USB. Expect `dmesg` to show enumeration, and the car to show an iPod source. If it rejects the device: stop and record.
8. Car: select the iPod source. Expect audio from the phone with no dropouts for 10 minutes. Note xruns in `journalctl -u bluealsa-aplay-ipod`.
9. Pause/play and next/previous from the steering wheel or head unit. Expect the phone to react within about a second.
10. Track metadata on the car display (if the head unit shows it); try a track with non-ASCII characters.
11. Turn the ignition off and on. Expect the phone to reconnect and audio to resume without SSH; record the time.
12. Cut power while playing, then restore. Expect full recovery with no manual steps.
13. `sudo jaguarconnect-diag`: check the archive has no device names and lists trace file names; copy a trace off with `scp`.
14. Roll back: install a deliberately different binary with `--binary`, then `install.sh --rollback`; expect the old one to run.
15. Note Pi temperature (`vcgencmd measure_temp`) and whether the car USB port powers the Pi through engine start.
