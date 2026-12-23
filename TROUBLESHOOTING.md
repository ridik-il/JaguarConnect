# Troubleshooting

After a car test, back on the network: `sudo jaguarconnect-collect` packs the traces, the journal and kernel log of the last 4 boots and a diag archive into `~/jc-collect-<UTC time>.tar.gz` (private: not masked).

First step, while the fault is present: `sudo jaguarconnect-diag`. It prints 12 stages with YES, NO or UNKNOWN and the evidence, the problems it recognised, and the path of an archive (`/var/tmp/jaguarconnect-diag-<time>.tar.gz`). Go to the section of the **first NO**; later stages depend on it, except that 9 (Bluetooth) is independent of 3 to 8 (USB). [HARDWARE_DAY.md](HARDWARE_DAY.md#the-12-stages) says what each stage means.

The archive holds the summary, kernel and service logs, `lsmod`, `dkms status`, `aplay -l`, `bluetoothctl show`, listening ports, trace file names, power and temperature readings, `df -h` and restart counts. Bluetooth addresses are masked except the last octet. Device names are replaced with `<device>` wherever `bluetoothctl` prints them, and elsewhere when at least four characters long, so a short name cannot garble other text. Track titles in the app log are replaced with `<title>`. The archive is mode 0600 and belongs to the user who ran `sudo`. It does not contain Wi-Fi settings, pairing keys, the configured phones file or trace contents; INSTALLATION.md says how to copy traces.

**Before you restart a JaguarConnect service or the gadget,** pause the music and switch the car away from the iPod source, as a precaution ([HARDWARE_DAY.md](HARDWARE_DAY.md#rules), rule 7).

## Stages

### 1 Power supply

| Symptom | Check | Action |
|---|---|---|
| Pi reboots, SD errors, Bluetooth drops on car power | power meter; stage 2 uptime; `vcgencmd get_throttled`; `dmesg \| grep -i voltage` | Supply or cable too weak. In `get_throttled`, bit 0 (`0x1`) is under-voltage now and bit 16 (`0x10000`) since boot; the others concern frequency limits and temperature. The Zero range has no under-voltage detector, so `0x0` proves nothing and the stage stays UNKNOWN. Power from one port only ([COMPATIBILITY.md](COMPATIBILITY.md#power)) |

### 2 Pi booted

| Symptom | Check | Action |
|---|---|---|
| `jaguarconnect.local` not found | `ping jaguarconnect.local`; the hotspot's client list | Some hotspots and guest networks block mDNS or isolate clients. Use the IP address from the client list; if the laptop cannot reach the Pi at all, client isolation is on: use another hotspot or a travel router |
| `ssh` says `Permission denied (publickey)` (image) | Was a key set in Imager or `custom.toml`? | The image accepts keys only. Reflash with a key, or log in at the console and add one to `~/.ssh/authorized_keys` |
| Wi-Fi drops after some minutes; the access point deauthenticates the Pi | `journalctl -k \| grep -i 'power save\|deauth'` | `/etc/NetworkManager/conf.d/jaguarconnect-wifi.conf` turns Wi-Fi power saving off (`wifi.powersave = 2`). `journalctl -k` showing `power save enabled` after boot means the file is missing or NetworkManager has not restarted since it was installed |
| Pi stops responding: no SSH, no new journal lines, green LED on | uptime after it comes back (stage 2); `journalctl --list-boots` | The hardware watchdog (`/etc/systemd/system.conf.d/jaguarconnect.conf`, `RuntimeWatchdogSec=14s`) resets the Pi when systemd stops feeding it, as after a kernel freeze or panic. The journal is in RAM, so the frozen boot's log is lost: a short uptime after a gap is the only sign. Check `systemctl show -p RuntimeWatchdogUSec` (14 s) and `ls /dev/watchdog` |
| How long did the Pi run before the power went? | `ls -t /var/lib/jaguarconnect/uptime-*`; `tail -n1` of a file | `jaguarconnect-uptime` writes one file per boot, named after its boot ID, and syncs the uptime in seconds once per second for the first 10 minutes. The last line of the file before the newest is how long the previous boot ran, to within a second. The newest 50 are kept |
| Car shows the iPod but no audio packets go out | `less /var/lib/jaguarconnect/usbregs-$(cat /proc/sys/kernel/random/boot_id)` | While `g_ipod_audio`'s `packets_sent` and `packets_missed` are both 0, `jaguarconnect-uptime` copies the dwc2 registers of the IN endpoints 1-3 (`DIEPCTL`, `DIEPINT`, `DIEPTSIZ`), `DIEPMSK`, `DAINTMSK`, `DSTS`, `GINTSTS`, `GINTMSK` and the `ep1in`-`ep3in` debugfs files into this file once a second, synced, for the first 10 minutes or until a counter moves; at most 2 MB, newest 50 files. The audio endpoint is the one whose `DIEPCTL` type (bits 19:18) is 01 (isochronous). `DIEPINT` bit 4 (IN token received while the FIFO was empty) or bit 13 (NAK) set means the car is asking for audio |
| Everything dead after a power cut | `dmesg \| grep -i ext4` | The journal is in RAM and lost. `cmdline.txt` has `fsck.repair=yes`, so the next boot repairs the root file system. The read-only overlay stays off until Bluetooth persistence is validated (INSTALLATION.md section 7) |
| Disk full | `df -h /`; `du -sh /var/lib/jaguarconnect/traces` | The app keeps at most 64 MiB of traces in total and deletes the oldest first; there is no age limit. Look for other large files with `sudo du -xh / \| sort -h \| tail` |

### 3 iPod gadget loaded

| Symptom | Check | Action |
|---|---|---|
| `not loaded: g_ipod_...` | `uname -r`; `ls /lib/modules/$(uname -r)/updates/*/` | No modules for the running kernel. Image and offline bundle: the kernel must be `6.12.119+rpt-rpi-v8`; `apt-mark showhold` lists the holds. Online installer: `dkms status`, then `sudo apt install linux-headers-rpi-v8`, reboot, re-run `install.sh` |
| `jaguarconnect-gadget, which retries every 30 s: ...` | the message after it; `journalctl -k` | The service failed and unloads the modules between tries, so `not loaded` in the same line is normal. `the iPod gadget did not bind`: next row. `no USB device controller`: the row after that |
| `loaded, but the gadget is not bound` | bind errors under "Problems"; `cat /sys/class/udc/*/function` (expect `g_ipod`); `systemctl status jaguarconnect-gadget` | `modprobe` succeeds even when the bind fails. `cannot add function ipod_audio` or `no isochronous IN endpoint`: the USB controller cannot carry the audio function; do not connect to the car, keep the archive. `couldn't find an available UDC`: next row |
| `ls /sys/class/udc` is empty | `grep dwc2 /boot/firmware/config.txt` | Overlay line `dtoverlay=dwc2,dr_mode=peripheral` missing, or no reboot since the install |
| `install.sh` says kernel headers are missing | `ls /lib/modules/$(uname -r)/build` | Reboot into the newest kernel, re-run `install.sh` |

### 4 iPodUSB sound card

| Symptom | Check | Action |
|---|---|---|
| No card, stage 3 YES | `xz -dcf "$(/usr/sbin/modinfo -n g_ipod_gadget)" \| grep -ac 'cannot add function'` | `0` means an unpatched kernel module: it hides a failed audio bind and offers the host an incomplete iPod configuration, which crashed the kernel in the virtual test when selected (test/results/usb-virtual.md). Do not connect it to the car; install the current image or bundle |
| Card exists, player not running | `systemctl status sys-subsystem-sound-iPodUSB.device bluealsa-aplay-ipod` | The udev rule names the card's device unit and starts the player when the card appears. If the unit is missing, check `/etc/udev/rules.d/70-jaguarconnect.rules` and `udevadm info /sys/class/sound/card*` |

### 5 USB host detected

| Symptom | Check | Action |
|---|---|---|
| `not attached` | `cat /sys/class/udc/*/state` | Charge-only cable or socket, or the wrong port: use the Pi's data port (the inner micro-USB). Try the cable on a laptop |
| `the gadget stays hidden while jaguarconnect.service is not running` | `systemctl status jaguarconnect` | The gadget appears to the host only while the app holds `/dev/iap0` open. Fix the app first (see "App and services") |

### 6 iPod USB configuration selected

| Symptom | Check | Action |
|---|---|---|
| `the host selected configuration 1 (mass storage)` in the car | the same line after selecting the iPod source on the head unit | Try `swap_configs=1` as in HARDWARE_DAY.md, 11:15, which also has the undo step, and record both runs |
| The same on a laptop | | Normal: computers usually choose mass storage. HARDWARE_DAY.md, 09:30, shows how to select configuration 2 on Linux |
| `no configuration in use (controller state: addressed` or `default)` | on a Linux laptop, `systemctl status usbmuxd` and `bConfigurationValue` (HARDWARE_DAY.md, 09:30) | `usbmuxd` may leave configuration 0 or select the last one [untested with the Pi]. In the car: record it |
| `controller state: suspended` | is the ignition on? | The host has put the USB bus to sleep |
| UNKNOWN | `journalctl -k -b \| grep -c 'ipod-gadget: init'` | The start of the kernel log is gone. `sudo systemctl restart jaguarconnect-gadget`, plug in again, repeat |

### 7 HID interface in use by the host

An existing or open `/dev/iap0` is not evidence of head-unit compatibility: the app opens it with no car present.

| Symptom | Check | Action |
|---|---|---|
| `no /dev/iap0` | stage 3 | Same causes as stage 3 |
| `/dev/iap0 exists, but no host activity on it`, stage 6 YES | `journalctl -k -b \| grep -iE 'set_alt\|hid descriptor'` | Select the iPod/USB source on the head unit. If the host still never reads the HID report descriptor, record the result; the cause is then on the head unit's side or in the descriptors |
| HID descriptor read, no reports | traces directory | The host accepts the interface but does not start iAP. Record it |

### 8 iAP session established

| Symptom | Check | Action |
|---|---|---|
| "The head unit asked this iPod to authenticate" | `journalctl -u jaguarconnect \| grep 'auth '` | `requested-by-host` is stop rule 1 (HARDWARE_DAY.md) if the session then stalls or ends. `accessory-to-ipod` is the other, harmless direction. This project does not work around head-unit rejection or authentication |
| "The head unit asked for iAP2" | the same log | Stop rule 2 if nothing else follows |
| "iAP negotiation stalled" | the last `auth` line before it | Record the trace; stages S3 to S9 in docs/research/authentication.md |
| "HID reports arrive, but none holds a valid iAP command", dropped or unsupported commands | the last one is printed; trace | Record the trace. Single unsupported commands are normal when the session goes on |
| Head unit stalls while browsing | in the trace, `GetNumberCategorizedDBRecords` (`04 00 18`), then `SelectDBRecord` (`04 00 17`) | The app answers 1 record and, since 2026-12-22, accepts the selection without doing anything (`database selection … accepted` in the log). Save the trace; answering 0 records is the next candidate |

### 9 Bluetooth audio connected

| Symptom | Check | Action |
|---|---|---|
| Phone does not see "Jaguar Connect" | Is a window open? | `sudo jaguarconnect-pair`; it closes as soon as a phone has paired, or after 120 s |
| `No new phone paired`, or the iPhone says pairing failed | `sudo jaguarconnect-pair --list` | BlueZ refuses a phone that forgot the Pi while the Pi still has its bond. On the iPhone "Forget This Device"; on the Pi `sudo jaguarconnect-pair --remove` (or `--remove <address>` for a device that is not the configured one); pair again |
| `More than one device paired` | | None was trusted. `sudo jaguarconnect-pair --select` |
| `the switch is not complete` | the lines below it | The phone is configured, but something is missing. `still connected`: turn off Bluetooth on the phone it names, or the car's buttons may control that one. `not connected`: turn on Bluetooth on your phone and keep it near; the Pi retries every 30 s. Check with `--list` |
| Wrong phone configured | `--list` | `--remove`, pair again in a place without other people's phones |
| Phone does not reconnect | `journalctl -u jaguarconnect-reconnect`; `--list` | `page-timeout`: phone absent or its Bluetooth is off. Nothing logged and no phone configured: `--select`. The Pi tries every 30 s for 10 minutes after boot, after a disconnect or after a USB host change, then every 5 minutes |
| `a device is connected, but without audio` | `--list` shows `Trusted yes`? | BlueZ refuses audio from a device that is not trusted. `--select` trusts and reconnects it |

### 10 Digital audio streaming

| Symptom | Check | Action |
|---|---|---|
| `the player has not opened the card` | stage 9; is the phone playing? | Start playback. Then `systemctl status bluealsa bluealsa-aplay-ipod` |
| `session ended: the head unit disconnected; reopening` | the lines before it: `head unit disconnected (UDC state ...)` | The car's USB host went away (ignition off, crank, unplug). The app closes `/dev/iap0` and opens it 1 s later; the next car session gets the rates wait and the re-present sweep from the start. Normal at every ignition cycle while the Pi stays powered |
| `digital audio negotiation: none`, `requested` or `refused` in the car | stage 8; the trace; `journalctl -u jaguarconnect \| grep 'digital audio:'` | The car has not accepted digital audio over iAP. The app never asks for the car's rates: it announces 44100 Hz right after authentication (`announcing 44100 Hz after authentication`) and resends it every 2 s until the car acknowledges it. `requested` with `no ACK for 44100 Hz after 6 announcements` means the car ignored all six. It opens `/dev/iap0` 15 s after boot (at once after a restart), without waiting for the phone (`iap: device open, presenting at … s after boot`). If the car offers no sample rates within 2 s of the Digital Audio protocol version reply (`no sample rates offered`), the app closes `/dev/iap0` and opens it again after 15, 30 and then 45 s, once each per run (`re-present attempt n of 3`, with the planned and measured gap and whether rates followed). It stops once rates arrive, the car acknowledges 44100 Hz or the card streams. Until the car sends a play command the iPod reports "stopped, no tracks"; `car started playback` marks the switch to the track view. "No sound" in [HARDWARE_DAY.md](HARDWARE_DAY.md#1115-car-parked-one-stage-at-a-time) explains each value |
| `the car has selected the stream but is not reading it` | the packet count in the line | Every packet in that second was missed. Keep the archive before reselecting the source |
| `the car reads packets, but gets silence` | stage 9; `systemctl status bluealsa-aplay-ipod` | The car side works. The phone is paused, or the player is not running |
| `playback restarted between two readings` | run it again | A skip or a pause can do this once. If it repeats, the player keeps restarting because the car takes no audio |
| UNKNOWN, `no packet counts`, or `negotiation: unknown` | `ls /sys/module/g_ipod_audio/parameters`; stage 8 | The kernel module or the app is older than the diagnostics, or the app does not answer. Reinstall the current version |
| `no packets move: the host is not reading audio` | stages 6 and 8 | The car has not opened the audio stream: select the iPod source. At 44.1 kHz the player restarts about every 3 s while the phone plays and the car takes no audio, so a high restart count of `bluealsa-aplay-ipod` alone is not a fault |
| Sound stopped, the car still shows the source as playing; or "The car has the audio stream selected, but no audio moves" | run `sudo jaguarconnect-diag` **before** reselecting the source | Reselecting restarts the USB stream and hides the evidence. Missed USB packets (`-ENODATA`) alone should no longer end the stream (kernel patch 0004, tested only with injected faults). Keep the archive, then reselect |
| `no audio packet completed for 40 ms, restarting the endpoint` in the kernel log | `cat /sys/module/g_ipod_audio/parameters/restarts` | Kernel patch 0009. The Pi's USB controller (dwc2) can stop the audio endpoint for good after a missed frame; the module then restarts it, at the cost of a gap of about 40 to 80 ms. `restarts` counts these. It grows only when the car read packets and then stopped: a car that never reads the stream leaves it at 0, and one that stops reading adds 1. A count that keeps growing while sound plays means repeated stalls: keep the archive |
| `no audio packet since the start, restarting the endpoint (n times)` in the kernel log | `journalctl -k \| grep -E 'audio start\|sample rate\|first packet'` | Kernel patch 0010. The car selected the stream, but not one packet completed within 1 s of the start or of its sample rate request (`sample rate … Hz set by the host`, logged when the rate changes). The module restarts the endpoint every 1.5 s until one does; this also follows a stall restart that no packet followed. It helps only if the USB controller lost the car's requests, which is unproven, logging the first restart and every tenth; each counts in `restarts`. `first packet after … ms` shows when the car began to read. A count that grows for minutes with no `first packet` line means the car never read the stream: keep the archive |
| Sound lags the phone by about a second | none | Expected: 0.6 to 1 s measured in a VM, plus Bluetooth buffering. Not a fault |
| Sound stutters or drops | `journalctl -u bluealsa-aplay-ipod \| grep underrun`; `trigger_time` in `/proc/asound/iPodUSB/pcm0p/sub0/status` changes while playing | Playback restarted, for example after an underrun. The Bluetooth and USB clocks are independent; see "Audio path" |
| Short dropouts at regular intervals (minutes apart) on 48 kHz streams | `cat /proc/asound/iPodUSB/pcm0p/sub0/hw_params` while playing; `systemctl cat bluealsa-aplay-ipod` | Period setting. Expect `--pcm-period-time=20000` in `ExecStart` and `period_size: 882`. Without it, `plug` resamples 48 kHz at the wrong ratio. See "Audio path" |
| "Cannot find rate converter" in the player log | `dpkg -l libasound2-plugins` | `sudo apt install libasound2-plugins` (provides `speexrate`; `install.sh` installs it). `asound.conf` falls back to `linear` if it is missing |

### 11 Metadata

| Symptom | Check | Action |
|---|---|---|
| `no track title from the phone` | stage 9; `journalctl -u jaguarconnect \| grep bluez` | Start playback in the phone's player. `no media player`: the phone has no AVRCP connection; switch its Bluetooth off and on |
| `no iAP session now` | stage 8 | Requests of earlier sessions do not count. Get stage 8 to YES first |
| UNKNOWN, `this older app` | `jaguarconnect --version` | The app is older than the diagnostics. Reinstall the current version |
| "could not record a trace" under "Problems" | `df -h /` | Stage 11 does not need the trace, but later analysis does. Fix the disk or the directory permissions, then `sudo systemctl restart jaguarconnect` |
| `the head unit has not asked for it` | is the iPod source selected and playing? | The head unit may show no titles for this kind of device. Record it |

### 12 Media controls

| Symptom | Check | Action |
|---|---|---|
| UNKNOWN | stage 8; press next on the steering wheel, run diag again | No iAP session, or no command in this session. Commands of earlier sessions do not count |
| `last: ... failed` | the reason at the end of the line; stage 9 | The last command arrived but did not reach the phone, even if earlier ones did. `no Bluetooth media player`: the phone has no player open |

## App and services

| Symptom | Check | Action |
|---|---|---|
| App restarts repeatedly | `journalctl -u jaguarconnect`; restart counts under "Problems" | The project's services retry with no start limit (`StartLimitIntervalSec=0`): in a car there is nobody to reset a failed unit. The log shows the fatal error |
| New version misbehaves | `journalctl -u jaguarconnect` | `sudo deploy/install.sh --rollback` |
| `install.sh --offline` fails in `apt-get` | The error names a package or a downgrade | The bundle targets the pinned 2025-05-13 base image as flashed. On an upgraded system use the online installer |

## Audio path

`bluealsa` (A2DP sink only) feeds `bluealsa-aplay --pcm=plughw:CARD=iPodUSB,DEV=0`. It also sets `--pcm-period-time=20000 --pcm-buffer-time=320000` (microseconds). All three options are in the `bluealsa-aplay(1)` page shipped in `bluez-alsa-utils` 4.0.0-2 and in the v4.0.0 source ([`utils/aplay/aplay.c`](https://github.com/arkq/bluez-alsa/blob/v4.0.0/utils/aplay/aplay.c), options 3 and 4). `--single-audio` is not used: in 4.0.0 it deadlocks the player when a phone disconnects while it streams (`pcm_worker_stop` joins the worker while it holds `workers_lock`, and the worker waits for that lock in `get_active_worker`). The player then stays active and silent, and stopping it needs SIGKILL. Without the option, a second phone that streams at the same time cannot open the card and is not heard.

Why 20 ms: the ALSA `plug` rate converter resamples at the ratio of the period sizes, not of the exact sample rates. A 20 ms period is a whole number of frames at both rates (882 at 44.1 kHz, 960 at 48 kHz) and fits the `iPodUSB` limit of 1024 frames per period. The default 100 ms period does not fit, ALSA picks another size, and a 48 kHz stream would drift by about −396 ppm: a short dropout roughly every 15 minutes (derived from loopback measurements of −576 ppm with mismatched periods and +1 to +6 ppm with 20 ms periods, `test/results/audio-realtime.md`; not yet measured on the Pi). 44.1 kHz streams are not affected. The `plughw` device converts rate and format. The `iPodUSB` PCM accepts only 44100 Hz, S16_LE, 2 channels (`gadget/ipod_audio.c`, `ipod_audio_hw`), so a 48 kHz stream is resampled.

`snd-aloop` + `alsaloop` is not used: a loopback only helps if the direct path cannot hold the rate or underruns, and that is untested. If hardware day shows drift or xruns, try `alsaloop` (it can adjust for clock drift) between a `snd-aloop` card and `iPodUSB`.

## Useful commands

```
journalctl -b -u jaguarconnect -u jaguarconnect-gadget -u bluealsa -u bluealsa-aplay-ipod
sudo jaguarconnect-pair --list
bluetoothctl show
bluealsa-aplay -L
aplay -l
dkms status
```
