# Compatibility

Status as of 2026-12-18. No hardware has been available. Items marked unverified will be tested on 2026-12-22 and 23 ([HARDWARE_DAY.md](HARDWARE_DAY.md)).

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
| Audio | Sound lags the phone by 0.6 to 1 s plus Bluetooth buffering | Measured in a VM after a stall; unverified on a Pi | `test/results/audio-realtime.md` |
| Audio | Missed USB audio packets (`-ENODATA`) do not end the stream | Kernel patch 0004, tested with injected faults only; unverified on the Pi's USB controller | `deploy/kernel/patches/` |
| Pi | Pi Zero 2 W runs the 64-bit `rpi-v8` kernel; OTG port usable as USB device via `dtoverlay=dwc2,dr_mode=peripheral` | Overlay known; board behaviour unverified | [overlays README](https://github.com/raspberrypi/linux/blob/rpi-6.12.y/arch/arm/boot/dts/overlays/README) |
| Imager | Imager 2.x offers no customisation for a local image unless a local manifest declares `"init_format": "systemd"` (`deploy/image/imager-manifest.py`); Imager 1.x assumes `systemd` for local files; Bookworm images use `systemd` (`firstrun.sh` + `systemd.run=` in `cmdline.txt`) | Known from docs and source; unverified on this image | [rpi-imager v2.1.0 `doc/os_customisation_formats.md`](https://github.com/raspberrypi/rpi-imager/blob/v2.1.0/doc/os_customisation_formats.md), [`src/cmdline_params.h`](https://github.com/raspberrypi/rpi-imager/blob/v2.1.0/src/cmdline_params.h) (`systemd.run=/boot/firstrun.sh`), [`src/downloadthread.cpp`](https://github.com/raspberrypi/rpi-imager/blob/v2.1.0/src/downloadthread.cpp) (writes `firstrun.sh`) |
| Imager | Official manifest tags Zero 2 W as `pi3-64bit`; Bookworm entries carry `"init_format": "systemd"` | Known | [os_list_imagingutility_v4.json](https://downloads.raspberrypi.com/os_list_imagingutility_v4.json), read 2026-12-18 |
| OS | Headless setup without Imager: `custom.toml` on the boot partition (`[system]`, `[user]`, `[ssh]` with `authorized_keys`, `[wlan]`, `[locale]`), applied once by `firstboot` and deleted; `python3-toml` is installed | Known (read from the base image: `raspberrypi-sys-mods` 20250423, `init_config`, `firstboot`); unverified on hardware | base image |
| OS | `wpa_supplicant.conf` on the boot partition is not supported from Bookworm on | Known | [headless guide, Dec 2025](https://github.com/raspberrypi/documentation/blob/7b2ec07b505295d3d5c40c6c28024d60f6ad3669/documentation/asciidoc/computers/configuration/headless.adoc) |
| OS | `avahi-daemon` 0.8-10+deb12u1 installed and enabled in the Lite base image, so `jaguarconnect.local` resolves where the network passes mDNS | Known (base image dpkg status and `multi-user.target.wants`); mDNS on a phone hotspot unverified | base image |
| OS | Root file system grows to the card on first boot in the initramfs (`local-premount/firstboot`, triggered by `firstboot` in `cmdline.txt`); the image is shipped shrunk | Known (base image) | base image |
| OS | A newer Bookworm image exists: `2026-12-16-raspios-bookworm-arm64-lite.img.xz` under `raspios_oldstable_lite_arm64` ("Legacy" in Imager) | Known; not evaluated; the pin stays at 2025-05-13 | [Imager manifest](https://downloads.raspberrypi.com/os_list_imagingutility_v4.json) |
| Bluetooth | `jaguarconnect-pair` and `jaguarconnect-reconnect` logic | Automated: stub client (`deploy/test/bluetooth.sh`) and the real BlueZ 5.66 `bluetoothctl` against a simulated BlueZ (`deploy/test/bluetooth-real.sh`). Neither shows that an iPhone pairs; unverified | this repo |
| Bluetooth | The adapter name "Jaguar Connect" is set as BlueZ's `Alias`. `Name` in `main.conf` has no effect while BlueZ's hostname plugin runs: it replaces the name with the host name | Known from source; unverified on a Pi | [`plugins/hostname.c`](https://github.com/bluez/bluez/blob/5.66/plugins/hostname.c), [`adapter.c`](https://github.com/bluez/bluez/blob/5.66/src/adapter.c) (`adapter_set_name`, `load_config`) |
| Bluetooth | A phone that forgot the Pi cannot pair again while the Pi still has its bond (`JustWorksRepairing = never`) | Known from source; unverified with an iPhone | [`device.c`](https://github.com/bluez/bluez/blob/5.66/src/device.c) (`device_confirm_passkey`) |
| Pi | Power from the car USB port is enough, and survives ignition cycling | Unverified | test on 2026-12-22; see [Power](#power) |
| OS | Bookworm `linux-headers-rpi-v8` 1:6.12.119-1+rpt1 (kernel 6.12.119+rpt-rpi-v8) at 2026-12-17 | Known | [Raspberry Pi archive](https://archive.raspberrypi.com/debian/dists/bookworm/main/binary-arm64/Packages.gz) |
| OS | ipod-gadget at `ece6b7b` builds on 6.12.119 | Unverified; upstream commit message says it supports 6.12.34 and later | [upstream commit](https://github.com/oandrew/ipod-gadget/commit/ece6b7b0b29dacb7be0cf9f6436fc390892969e8) |
| OS | BlueZ 5.66 (Debian) / `bluetoothctl` commands used by the scripts | Output and exit codes checked with Debian's 5.66 client; unverified on a Pi | `deploy/test/bluetooth-real.sh` |
| USB | A laptop is not an iAP host and usually selects configuration 1 (mass storage); Linux with `usbmuxd` may stay at configuration 0 (set by its udev rule for `05ac:129x`) or select the last configuration, so read `bConfigurationValue` | Known from the virtual test and the rule; unverified with the Pi | `test/results/usb-virtual.md`, usbmuxd 1.1.1 `39-usbmuxd.rules` |
| iPhone | AVRCP track metadata and position from Spotify reach BlueZ `MediaPlayer1` | Unverified | test on 2026-12-22 |
| iPhone | iPhone reconnects by itself at ignition | Unverified | test on 2026-12-22 |
| Vehicle | XF 2014 (X250 facelift) wired iPod/USB input accepts the emulated device | Unverified | test on 2026-12-22 |
| Vehicle | Which iAP features (metadata display, steering-wheel keys) the head unit uses | Unverified | test on 2026-12-22 |
| Vehicle | Owner manual iPod/USB section (supported models, behaviour) | Not yet read | [manuals.co.uk XF 2014](https://www.manuals.co.uk/jaguar/xf-2014/manual) |

## Jaguar references

[JaguarXf_CAN](https://github.com/rhysmorgan134/JaguarXf_CAN), [jaguar-xf-x250-can](https://github.com/fsfarmscaper/jaguar-xf-x250-can), [PiMost](https://hackaday.io/project/192188-pimost) and the [jaguarforums CAN thread](https://www.jaguarforums.com/forum/general-tech-help-7/can-bus-hacking-jaguar-xf-217412/) cover CAN and MOST buses and head-unit replacement. None of them describes the iPod/USB interface, and this project uses no CAN or MOST access. They give no evidence either way on head-unit acceptance.

## Bluetooth pairing security

The Pi has no display or buttons, so it pairs with "just works" (`NoInputNoOutput`): no code is compared, and during an open window any phone in range can pair. The limits are the window, which the user opens by hand, which closes when a phone has paired and after at most 180 s, and the rule that only the phone paired in it is trusted; other phones are disconnected. Pair at home or parked away from other people, and check the phone name that `jaguarconnect-pair` prints.

Comparing a six-digit code over SSH (`DisplayYesNo`) would stop a nearby attacker from slipping in. It is not used: BlueZ 5.66's `bluetoothctl` asks for the code only in its interactive mode, mixed with other prompts and screen control codes, so a script would have to parse that text.

A trusted phone needs no agent for audio: BlueZ accepts services of trusted devices without asking ([`adapter.c`](https://github.com/bluez/bluez/blob/5.66/src/adapter.c), `process_auth_queue`).

## Power

| Item | Finding | Source |
|---|---|---|
| PWR port (J1) | Its VBUS pin goes straight to the board's `5V` net, with no fuse or diode shown | [Zero 2 W reduced schematics](https://datasheets.raspberrypi.com/rpizero2/raspberry-pi-zero-2-w-reduced-schematics.pdf) |
| Data (OTG) port | Not drawn in the reduced schematic. Raspberry Pi lists the Zero 2 W's USB peripheral current as "limited by PSU, board, and connector ratings only", so the port's VBUS has no current-limit switch and is tied to the same 5 V rail [inferred]. A Zero in USB gadget mode is powered by the host through this port with an ordinary cable ([rpi-usb-gadget README](https://github.com/raspberrypi/rpi-usb-gadget/blob/d5a47a79c32dbce60bb168bed6fbfa88b833df8b/README.md)) | [power-supplies.adoc](https://github.com/raspberrypi/documentation/blob/691dd2728542b8fe9942d92e195616a04547ee27/documentation/asciidoc/computers/raspberry-pi/power-supplies.adoc) |
| Both ports powered | The car's USB VBUS and the PSU would be connected through the 5 V rail; the higher supply feeds the lower one, including back into the car's port. Raspberry Pi calls current flowing into an upstream USB port "back-powering", says the USB specification forbids it, and does not recommend it | power-supplies.adoc, "Back-powering" |
| Current | Zero 2 W: recommended supply 2 A; typical bare-board active current 350 mA. Wi-Fi, Bluetooth and the gadget add to that [assumed: measure on the bench] | power-supplies.adoc, typical power requirements table |
| Under-voltage detection | Every model since the B+ except the Zero range has a detector at 4.63 V (±5%) that writes to the kernel log. On a Zero 2 W, `vcgencmd get_throttled` bit 0/16 and the dmesg "Under-voltage" line may therefore never appear, even when the supply sags [inferred from the same sentence]. `jaguarconnect-diag` records both anyway | power-supplies.adoc, "Power supply warnings" |

Guidance:

- In the car, power the Pi only through the data port from the car's USB socket. Leave PWR empty.
- On the bench with a laptop as USB host, the same: one cable, laptop port to data port.
- If the car port cannot supply enough current (reboots, SD errors, Bluetooth dropouts), power the PWR port from a 2 A supply and connect the car through a cable or adapter that breaks the VBUS wire, so only D+, D− and ground reach the car [assumed: that ipod-gadget enumerates with VBUS absent on the Pi side; check on the bench before relying on it].
- Measure with an inline USB power meter on the bench: idle, Bluetooth streaming, and during boot.

## If the head unit rejects the device

Record `dmesg`, the app log and a trace, add them to the table above, and stop. The project does not bypass authentication or access controls. Stages and log lines to look for: [docs/research/authentication.md](docs/research/authentication.md), section 7.

## Hardware-day checklist

Moved to [HARDWARE_DAY.md](HARDWARE_DAY.md).
