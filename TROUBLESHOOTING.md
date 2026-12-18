# Troubleshooting

First step: `sudo jaguarconnect-diag` writes `/tmp/jaguarconnect-diag-<time>.tar.gz` (dmesg, journal for the project units, `lsmod`, `dkms status`, `aplay -l`, `bluetoothctl show`, listening ports, trace file names and total size, `vcgencmd get_throttled`, under-voltage kernel messages, temperature, `df -h`, restart counts). Bluetooth addresses are masked except the last octet. Device names are replaced with `<device>` wherever `bluetoothctl` prints them, and elsewhere when at least four characters long, so a short name cannot garble other text. The archive is mode 0600. It does not collect Wi-Fi settings, pairing keys or trace contents; trace copy instructions are in INSTALLATION.md.

| Symptom | Check | Likely cause / action |
|---|---|---|
| No `/dev/iap0` | `lsmod \| grep g_ipod`; `dmesg \| grep -i ipod`; `ls /lib/modules/$(uname -r)/updates/*/` | No modules for the running kernel. Image and offline bundle: the kernel must be `6.12.119+rpt-rpi-v8` (`uname -r`; `apt-mark showhold` lists the holds). Online installer: `dkms status`, reinstall the headers, `sudo dkms install --force -m ipod-gadget -v ece6b7b -k "$(uname -r)"`. |
| `modprobe` finds no module after kernel update | `uname -r` vs `dkms status` | Headers for the new kernel missing; `sudo apt install linux-headers-rpi-v8`, reboot. |
| Gadget loads, no UDC / no enumeration | `ls /sys/class/udc`; `grep dwc2 /boot/firmware/config.txt` | Overlay line missing, or you did not reboot after install. Use the Pi's data port (the inner micro-USB), not the power-only port. |
| Car shows nothing / "device not supported" | `dmesg` for the USB lines | The head unit may not accept the device. Record the dmesg and a trace in COMPATIBILITY.md. This project does not work around head-unit rejection or authentication; if the head unit refuses the device, stop here. |
| No sound, `aplay -l` lacks `iPodUSB` | `aplay -l` | Gadget service not active: `systemctl status jaguarconnect-gadget`. |
| `aplay -l` lacks `iPodUSB` and the service is active | `dmesg \| grep -iE 'ipod\|composite'`; `lsusb -v` on a laptop host shows no Audio interfaces | The audio function failed to bind and `ipod_config_bind()` ignores the error, leaving a HID-only configuration (test/results/usb-virtual.md). Do not connect to the car; collect `jaguarconnect-diag`. |
| `iPodUSB` exists but the player is not running | `systemctl status sys-subsystem-sound-iPodUSB.device bluealsa-aplay-ipod` | The udev rule names the card's device unit and starts the player when the card appears; the player stops when the card or `bluealsa` goes away. If the device unit is missing, check `/etc/udev/rules.d/70-jaguarconnect.rules` and `udevadm info /sys/class/sound/card*`. |
| New binary misbehaves | `journalctl -u jaguarconnect` | `sudo deploy/install.sh --rollback`. |
| `install.sh` says kernel headers are missing | `ls /lib/modules/$(uname -r)/build` | Reboot into the newest kernel, re-run `install.sh`. |
| "Cannot find rate converter" in the aplay log | `dpkg -l libasound2-plugins` | `sudo apt install libasound2-plugins` (provides `speexrate`; `install.sh` installs it). `asound.conf` falls back to `linear` if it is missing. |
| Sound stutters or drops | `journalctl -u bluealsa-aplay-ipod` | The BT and USB clocks are independent; a direct path may drift. See "audio path" below. |
| Short dropouts at regular intervals (minutes apart) on 48 kHz streams | `cat /proc/asound/iPodUSB/pcm0p/sub0/hw_params` while playing (`rate`, `period_size`); `systemctl cat bluealsa-aplay-ipod` | Period setting. Expect `--pcm-period-time=20000` in `ExecStart` and `period_size: 882` (44.1 kHz into the card). Without it, `plug` resamples 48 kHz at the wrong ratio. See "audio path" below. |
| Phone will not pair | Was a window open? It closes after at most 180 s (BlueZ `PairableTimeout`). | Run `sudo jaguarconnect-pair`. On iPhone, "Forget" the old entry; on the Pi, `bluetoothctl remove <addr>`. |
| Phone pairs but audio does not connect | `bluetoothctl devices Trusted` | Device not trusted; `bluetoothctl trust <addr>`. |
| App restarts repeatedly | `journalctl -u jaguarconnect -f`; `systemctl show -p NRestarts jaguarconnect` | `jaguarconnect`, `bluealsa-aplay-ipod` and the gadget service retry every 2 to 3 s with no start limit (`StartLimitIntervalSec=0`): in a car there is nobody to reset a failed unit. The log shows the fatal error; the RAM journal is capped at 32 MiB. |
| Pi reboots, SD errors, Bluetooth drops on car power | `vcgencmd get_throttled`; `dmesg \| grep -i voltage` | Supply too weak. Bit 0 (`0x1`) means under-voltage now, bit 16 (`0x10000`) since boot. The Zero range has no under-voltage detector, so `0x0` does not prove the supply is fine; measure with a USB power meter. Power from one port only ([COMPATIBILITY.md](COMPATIBILITY.md#power)). |
| Disk full | `df -h /`; `du -sh /var/lib/jaguarconnect/traces` | Traces are capped at 64 MiB by the app and 14 days by tmpfiles; the journal is in RAM. Look for other large files with `sudo du -xh / \| sort -h \| tail`. |
| `ssh` says `Permission denied (publickey)` (image) | Was a key set in Imager or `custom.toml`? | The image accepts keys only. Reflash with a key, or log in at the console and add one to `~/.ssh/authorized_keys`. |
| `jaguarconnect.local` not found | `ping jaguarconnect.local`; the hotspot's client list | Some hotspots and guest networks block mDNS or isolate clients. Use the IP address from the client list; if the laptop cannot reach the Pi at all, client isolation is on: use another hotspot or a travel router. |
| `install.sh --offline` fails in `apt-get` | The error names a package or a downgrade | The bundle targets the pinned 2025-05-13 base image as flashed. On an upgraded system use the online installer. |
| Everything dead after power cut | `journalctl -b` is RAM-only | `cmdline.txt` has `fsck.repair=yes`, so the next boot repairs the root file system; check `dmesg \| grep -i ext4`. The read-only overlay stays off until Bluetooth persistence is validated (INSTALLATION.md section 7). |

## Audio path

`bluealsa` (A2DP sink only) feeds `bluealsa-aplay --single-audio --pcm=plughw:CARD=iPodUSB,DEV=0`. It also sets `--pcm-period-time=20000 --pcm-buffer-time=320000` (microseconds). All four options are in the `bluealsa-aplay(1)` page shipped in `bluez-alsa-utils` 4.0.0-2 and in the v4.0.0 source ([`utils/aplay/aplay.c`](https://github.com/arkq/bluez-alsa/blob/v4.0.0/utils/aplay/aplay.c), options 3 and 4). `--single-audio` plays one phone at a time, because a `hw` card cannot mix streams.

Why 20 ms: the ALSA `plug` rate converter resamples at the ratio of the period sizes, not of the exact sample rates. A 20 ms period is a whole number of frames at both rates (882 at 44.1 kHz, 960 at 48 kHz) and fits the `iPodUSB` limit of 1024 frames per period. The default 100 ms period does not fit, ALSA picks another size, and a 48 kHz stream would drift by about −396 ppm: a short dropout roughly every 15 minutes (derived from loopback measurements of −576 ppm with mismatched periods and +1 to +6 ppm with 20 ms periods, `test/results/audio-realtime.md`; not yet measured on the Pi). 44.1 kHz streams are not affected. The `plughw` device converts rate and format. The `iPodUSB` PCM accepts only 44100 Hz, S16_LE, 2 channels (`gadget/ipod_audio.c`, `ipod_audio_hw`), so a 48 kHz stream is resampled.

`snd-aloop` + `alsaloop` is not used: a loopback only helps if the direct path cannot hold the rate or underruns, and that is untested. If hardware day shows drift or xruns, try `alsaloop` (it can adjust for clock drift) between a `snd-aloop` card and `iPodUSB`.

## Useful commands

```
journalctl -b -u jaguarconnect -u jaguarconnect-gadget -u bluealsa -u bluealsa-aplay-ipod
bluetoothctl show; bluetoothctl devices Paired
bluealsa-aplay -L
aplay -l
dkms status
```
