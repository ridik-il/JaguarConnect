# Troubleshooting

First step: `sudo jaguarconnect-diag` writes `/tmp/jaguarconnect-diag-<time>.tar.gz` (dmesg, journal for the project units, `lsmod`, `dkms status`, `aplay -l`, `bluetoothctl show`, listening ports, names of the newest trace files). Bluetooth addresses are masked except the last octet, device names such as "<name>'s iPhone" are replaced with `<device>`, and the archive is mode 0600. It does not collect Wi-Fi settings, pairing keys or trace contents; trace copy instructions are in INSTALLATION.md.

| Symptom | Check | Likely cause / action |
|---|---|---|
| No `/dev/iap0` | `lsmod \| grep g_ipod`; `dmesg \| grep -i ipod` | Modules not built for this kernel: `dkms status`, reinstall the headers, `sudo dkms install --force -m ipod-gadget -v ece6b7b -k "$(uname -r)"`. |
| `modprobe` finds no module after kernel update | `uname -r` vs `dkms status` | Headers for the new kernel missing; `sudo apt install linux-headers-rpi-v8`, reboot. |
| Gadget loads, no UDC / no enumeration | `ls /sys/class/udc`; `grep dwc2 /boot/firmware/config.txt` | Overlay line missing, or you did not reboot after install. Use the Pi's data port (the inner micro-USB), not the power-only port. |
| Car shows nothing / "device not supported" | `dmesg` for the USB lines | The head unit may not accept the device. Record the dmesg and a trace in COMPATIBILITY.md. This project does not work around head-unit rejection or authentication; if the head unit refuses the device, stop here. |
| No sound, `aplay -l` lacks `iPodUSB` | `aplay -l` | Gadget service not active: `systemctl status jaguarconnect-gadget`. |
| New binary misbehaves | `journalctl -u jaguarconnect` | `sudo deploy/install.sh --rollback`. |
| `install.sh` says kernel headers are missing | `ls /lib/modules/$(uname -r)/build` | Reboot into the newest kernel, re-run `install.sh`. |
| "Cannot find rate converter" in the aplay log | `dpkg -l libasound2-plugins` | `sudo apt install libasound2-plugins` (provides `speexrate`; `install.sh` installs it). `asound.conf` falls back to `linear` if it is missing. |
| Sound stutters or drops | `journalctl -u bluealsa-aplay-ipod` | The BT and USB clocks are independent; a direct path may drift. See "audio path" below. |
| Phone will not pair | Was a window open? It closes after at most 180 s (BlueZ `PairableTimeout`). | Run `sudo jaguarconnect-pair`. On iPhone, "Forget" the old entry; on the Pi, `bluetoothctl remove <addr>`. |
| Phone pairs but audio does not connect | `bluetoothctl devices Trusted` | Device not trusted; `bluetoothctl trust <addr>`. |
| App restarts repeatedly | `journalctl -u jaguarconnect -f` | The service uses `Restart=always`; the log shows the fatal error. |
| Everything dead after power cut | `journalctl -b` is RAM-only | Check `fsck` on the next boot; consider the overlay option in INSTALLATION.md. |

## Audio path

`bluealsa` (A2DP sink only) feeds `bluealsa-aplay --pcm=plughw:CARD=iPodUSB,DEV=0`. The `plughw` device converts rate and format. The `iPodUSB` PCM accepts only 44100 Hz, S16_LE, 2 channels (`gadget/ipod_audio.c`, `ipod_audio_hw`), so a 48 kHz stream is resampled.

`snd-aloop` + `alsaloop` is not used: a loopback only helps if the direct path cannot hold the rate or underruns, and that is untested. If hardware day shows drift or xruns, try `alsaloop` (it can adjust for clock drift) between a `snd-aloop` card and `iPodUSB`.

## Useful commands

```
journalctl -b -u jaguarconnect -u jaguarconnect-gadget -u bluealsa -u bluealsa-aplay-ipod
bluetoothctl show; bluetoothctl devices Paired
bluealsa-aplay -L
aplay -l
dkms status
```
