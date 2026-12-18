# Hardware day runbook: 2026-12-22 and 2026-12-23

First test on real hardware: Raspberry Pi Zero 2 W, iPhone, 2014 Jaguar XF (X250 facelift). Times are a plan, not a schedule; do the steps in order. Stage names S0 to S12 are those of [docs/research/authentication.md](docs/research/authentication.md), section 7.

## Kit

- Pi Zero 2 W with heatsink or case; two micro-SD cards (one flashed, one spare); USB card reader.
- Cables: micro-USB **data** cable (Pi data port to car or laptop), micro-USB power cable, 2 A USB power supply, USB-A to micro-USB adapter if the car socket needs it.
- Inline USB power meter (voltage and current).
- Laptop with an SSH client, the SSH key used in Imager, `scp`, and Linux for the bench test (or a Linux live USB).
- A portable network for the car: a second phone's hotspot or a travel router. Using the test iPhone for the hotspot as well also works, but adds load to its radios; prefer a separate device [assumed].
- The test iPhone with Spotify (or Music) and a few tracks, including one with non-ASCII characters in the title.
- Phone camera for the head-unit screen.

## What to record

One line per step in a text file on the laptop (`hwday-<date>.md`):

| Time | Step | Expected | Observed | Pass/fail | Files (trace, diag, photo) |
|---|---|---|---|---|---|

Also record once:

- Head unit: model and software version (from the car's settings screen), where the USB socket is, whether it is labelled iPod/USB.
- iPhone model and iOS version; app used.
- Pi: `uname -r`, `cat /opt/jaguarconnect/MANIFEST`, image `.manifest` label and SHA-256.
- Power meter readings: Pi idle, Pi streaming, during boot, and while cranking the engine.
- Stream format while playing: `cat /proc/asound/iPodUSB/pcm0p/sub0/hw_params` on the Pi (rate, format) and the A2DP codec from `journalctl -u bluealsa`.

## Stop rule

Stop the car test, keep the evidence, and do not retry with a changed identity, when either happens:

1. The head unit asks the iPod to authenticate and then gives up: the app log has `auth ipod-certificate requested-by-host` or `auth ipod-signature requested-by-host`, followed by `stall after ... for 10s`, `rejected (status 0x..)` or `host disconnected`, or the screen says the device is not supported.
2. The head unit only speaks iAP2: `protocol iap2-detect requested-by-host: unsupported` repeats and nothing else follows.

Then: `sudo jaguarconnect-diag`, copy the traces, photograph the screen, and add a row to [COMPATIBILITY.md](COMPATIBILITY.md). The project does not bypass authentication.

Also stop and unplug at once on heat or a burning smell, if the car's USB socket switches off repeatedly, or if the Pi reboots in a loop.

## Day 1, Tuesday 2026-12-22

### 08:00 Prepare (desk)

1. Verify the image: `sha256sum -c jaguarconnect-v0.1.0-rc1-arm64.img.xz.sha256` prints `OK`. Note the label.
2. Optional, offline: `deploy/image/inspect-image.sh jaguarconnect-v0.1.0-rc1-arm64.img.xz` ends with `RESULT: all checks passed`.
3. Flash with Imager (INSTALLATION.md section 1; choosing Zero 2 W there is [assumed], untested with the local manifest; if the customisation dialog does not appear, use the `custom.toml` route from the same section): hostname `jaguarconnect`, your user, SSH public key, and the **car network** (hotspot or travel router) as Wi-Fi, with the Wi-Fi country.
4. Turn on the hotspot or travel router at home so the same network is used throughout.

### 08:30 First boot (bench, PWR port)

Power only the PWR port from the 2 A supply; nothing in the data port.

| Check | Expected |
|---|---|
| Wait up to 5 min, then `ssh <user>@jaguarconnect.local` | Login with the key; no password prompt. If `.local` fails, use the IP from the hotspot's client list |
| `uname -r` | `6.12.119+rpt-rpi-v8` |
| `apt-mark showhold` | eight packages: `linux-image-` and `linux-headers-` for `rpi-v8`, `rpi-2712`, `6.12.119+rpt-rpi-v8` and `6.12.119+rpt-rpi-2712` |
| `lsmod \| grep g_ipod` | `g_ipod_gadget`, `g_ipod_hid`, `g_ipod_audio` |
| `ls -l /dev/iap0` | exists, group `jaguarconnect` |
| `aplay -l` | card `iPodUSB`. If it is missing, the audio function failed to bind: do not plug into the car; run `sudo jaguarconnect-diag` first |
| `dmesg \| grep -iE 'ipod\|composite'` | no bind errors (virtual USB cannot test the audio bind: test/results/usb-virtual.md) |
| `systemctl is-active jaguarconnect jaguarconnect-gadget bluealsa bluealsa-aplay-ipod` | `active` four times |
| `vcgencmd get_throttled`; `vcgencmd measure_temp` | `throttled=0x0` (proves little on a Zero, see COMPATIBILITY.md#power); temperature noted |
| `df -h /` | root grown to the card size |

### 09:00 Pair and play (bench)

1. `sudo jaguarconnect-pair`, pair the iPhone. Expect it in `bluetoothctl devices Trusted`. After the window: `bluetoothctl show` reports `Discoverable: no` and `Pairable: no`.
2. Repeat once with the SSH session killed mid-window; BlueZ must still close the window within 180 s.
3. Reboot (`sudo reboot`). Expect the iPhone to reconnect by itself within about a minute; the bond survived.
4. Play a track. `bluealsa-aplay -L` lists the phone; `ssh -L 8080:127.0.0.1:8080 <user>@jaguarconnect.local` and http://127.0.0.1:8080 show title, artist, position, duration.
5. Confirm the A2DP stream rate: `bluealsa-aplay -L` shows the phone's PCM with its rate (44100 or 48000), and `cat /proc/asound/iPodUSB/pcm0p/sub0/hw_params` shows what reaches the card (`rate: 44100`, `period_size: 882`). Record both. 48 kHz is the case the 20 ms period setting protects (TROUBLESHOOTING.md, "Audio path").

### 09:30 Bench: laptop as USB host

Unplug the PWR cable. Connect the Pi's **data port** to the laptop with the data cable; the laptop powers the Pi. Never connect both ports at once (COMPATIBILITY.md#power). Put the power meter in line.

| Stage | Laptop (Linux) | Pi | Expected |
|---|---|---|---|
| Power | meter | `vcgencmd get_throttled` | Pi boots on laptop power; note current idle and while streaming |
| S0 usb-configured | `dmesg -w` | `cat /sys/class/udc/*/state` | laptop: new USB device; Pi: `configured` |
| Identity | `lsusb -d 05ac:1297`, `lsusb -v -d 05ac:1297 > lsusb.txt` | | Apple iPod (`05ac:1297`) with an audio and a HID interface; keep `lsusb.txt` |
| S1 hid-descriptor | `dmesg` | `dmesg \| grep -i hid` | laptop binds a HID device |
| Audio out | `arecord -l` | play on the iPhone | laptop lists a USB capture device [assumed]; `arecord -D hw:CARD=<name>,DEV=0 -f S16_LE -r 44100 -c 2 -d 10 bench.wav` records the phone's music |
| S2 onwards | | `journalctl -u jaguarconnect -f` | nothing: a laptop is not an iAP host. iAP stages are tested in the car |

If S0 fails on the laptop, fix it at home (cable, port, `dtoverlay=dwc2,dr_mode=peripheral` in `/boot/firmware/config.txt`) before going to the car.

### 10:00 Rollback check (bench)

Run this from the unpacked offline bundle, which is the only offline path that takes the rollback snapshot. (The copy in `/opt/jaguarconnect` has no `dist/`, so it would run in online mode; a plain file copy takes no snapshot, so `--rollback` would have nothing to restore.)

```
scp jaguarconnect-install.tar.gz <other build> <user>@jaguarconnect.local:/tmp/   # from the laptop
cd /tmp && tar -xzf jaguarconnect-install.tar.gz && cd jaguarconnect-install
sha256sum /usr/local/bin/jaguarconnect                       # note the original
sudo deploy/install.sh --offline --binary /tmp/<other build>  # snapshots the original, installs the other
sudo deploy/install.sh --rollback
```

Expect the original checksum back and `systemctl is-active jaguarconnect` to print `active`.

### 11:00 Car: connect

1. Engine running or ignition on (avoid plugging in during cranking). Laptop and Pi on the car network.
2. Plug the Pi's data port into the car's USB socket. PWR stays empty. Note the meter reading.
3. SSH in from the laptop. Open three sessions:
   - `journalctl -f -u jaguarconnect -u bluealsa-aplay-ipod -u jaguarconnect-gadget`
   - `dmesg -w`
   - a free shell.
4. Note the time; every trace file name contains the UTC start time.

### 11:15 Car: lifecycle, one stage at a time

| Stage | Action | Expected observation | If not |
|---|---|---|---|
| S0 usb-configured | plug in | `dmesg`: gadget connected; `cat /sys/class/udc/*/state` = `configured` | charge-only socket, cable, power; record and try the other socket |
| S1 hid-descriptor | none | `dmesg` shows the HID descriptor request | per the research doc: `echo 'options g_ipod_gadget swap_configs=1' \| sudo tee /etc/modprobe.d/jaguarconnect.conf`, `sudo systemctl restart jaguarconnect-gadget`; record both runs |
| S2 iap-first-report | select the iPod/USB source | app log `iAP communication established`; a new file in `/var/lib/jaguarconnect/traces` | record; host never started iAP |
| S2x iap2-detect | none | absent, or answered once and followed by iAP1 | stop rule 2 |
| S3 identify | none | `head unit identified (lingoes 0x…)` or `head unit started IDPS` | record trace |
| S4 to S6 accessory auth | none | if present: `auth accessory-* accessory-to-ipod` lines ending in `sent passed (not verified)` | record; this direction is not a rejection |
| S7, S8 iPod auth | none | ideally absent; if present, watch for the next lines | stop rule 1 |
| S9 lingo-setup | none | `head unit entered extended mode` | look for `dropping command`; record |
| S10 ext-remote | browse, play | command lines such as `play`, play-status notifications | record |
| S11 digital-audio | none | audio lingo exchange in the trace (44100 Hz) | record |
| S12 audio-streaming | play on the phone | sound from the car speakers; `hw_params` shows `rate: 44100`, `period_size: 882`; no xruns in the player log | note dropouts and times |
| Listening check | play continuously for 30 minutes, ideally a 48 kHz source | no dropouts; if there are short ones at regular intervals, note the interval and the stream rate | TROUBLESHOOTING.md, periodic dropouts |
| Controls | play/pause, next, previous from the steering wheel and head unit | phone reacts within about a second | record which buttons work |
| Metadata | watch the display | title and artist (if the head unit shows them); non-ASCII title readable | photo |

### 12:30 Car: ignition and power

1. Ignition off, wait 1 min, ignition on. Expect: Pi boots or keeps running (depends on the socket), phone reconnects, audio resumes without SSH. Record the time to audio.
2. Repeat 3 times. Note whether the socket stays powered with ignition off.
3. Pull the USB plug while playing, wait 10 s, plug back in. Expect full recovery with no manual steps; `dmesg` clean on the next boot (`fsck.repair=yes` fixes the root file system if needed).
4. During engine start: meter reading and whether the Pi reboots.

### 13:00 Car: collect

1. `sudo jaguarconnect-diag`; check the archive has no device names; copy it and the traces to the laptop:
   `scp <user>@jaguarconnect.local:/tmp/jaguarconnect-diag-*.tar.gz .` and the trace copy from INSTALLATION.md section 6.
2. `vcgencmd measure_temp`, `vcgencmd get_throttled`, `df -h /`, `systemctl show -p NRestarts jaguarconnect bluealsa-aplay-ipod jaguarconnect-gadget`.
3. Write up the day's results in COMPATIBILITY.md (rows for head-unit acceptance, iAP features used, power).

## Day 2, Wednesday 2026-12-23

Only if day 1 reached S12, or stopped for a reason that is not the stop rule.

1. 09:00 Repeat the car lifecycle with fixes from day 1; new traces for each change.
2. 10:00 30-minute drive with audio: dropouts, xruns (`journalctl -u bluealsa-aplay-ipod`), temperature at the end.
3. 11:00 Five ignition cycles and two cold starts (car off for 30 min); phone reconnection time each time.
4. 12:00 Power: car socket current under load; decide whether the car port is enough or the PWR port plus a VBUS-blocking cable is needed (bench-check that option first).
5. 13:00 Collect as on day 1. List open issues in PROGRESS.md (through the owner of that file).

Not on these days: the read-only file system (stays off), turning Wi-Fi off, any change to authentication handling.
