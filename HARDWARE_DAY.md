# Hardware day runbook: 2026-12-22 and 2026-12-23

First test on real hardware: Raspberry Pi Zero 2 W, iPhone, 2014 Jaguar XF (X250 facelift). Times are a plan; do the steps in order. Departure is 2026-12-24 03:00, so the [decision point](#decision-point-2026-12-23-evening) on the evening of 12-23 settles what travels.

Nothing in this document has been tried on a Pi, an iPhone or the car.

## Rules

1. **One supply at a time.** Never connect the PWR port and the data port together: both feed the same 5 V rail ([COMPATIBILITY.md](COMPATIBILITY.md#power)). Unplug one before you plug in the other.
2. **Park for every first test.** All of day 1, and any new setting on day 2: car parked, handbrake on, in the open air if the engine runs.
3. **Nobody operates anything while driving.** No laptop, no pairing, no phone. The driver only drives; a passenger may note times.
4. **Keep Wi-Fi on.** It is the only way into the Pi in the car.
5. **Unplug at once** on heat or a burning smell, if the car's USB socket switches off repeatedly, or if the Pi reboots in a loop.
6. **Authentication stop rules.** Stop the car test, keep the evidence, and do not retry with a changed identity, when either happens:
   - **Stop rule 1:** the head unit asks the iPod to authenticate and then gives up. The app log has `auth ipod-certificate requested-by-host` or `auth ipod-signature requested-by-host`, followed by `stall after ... for 10s`, `rejected (status 0x..)` or `host disconnected`, or the screen says the device is not supported.
   - **Stop rule 2:** the head unit only speaks iAP2. `protocol iap2-detect requested-by-host: unsupported` repeats and nothing else follows.

   Then run `sudo jaguarconnect-diag`, copy the traces, photograph the screen, and add a row to [COMPATIBILITY.md](COMPATIBILITY.md). The project does not bypass authentication.
7. **Before you restart a JaguarConnect service or the gadget** (also before `install.sh` or a rollback): pause the music and switch the car away from the iPod source. This is a precaution: kernel patch 0005 fixes a memory error when the stream stops, but it is tested only on an emulated USB controller, not on the Pi's.

## The 12 stages

`sudo jaguarconnect-diag` prints these stages with YES, NO or UNKNOWN and the evidence, then the problems it found, then the path of an archive with the logs. Run it **while the fault is present**. Start with the first NO; [TROUBLESHOOTING.md](TROUBLESHOOTING.md) has a section for each stage. The S names are those of [docs/research/authentication.md](docs/research/authentication.md), section 7.

| Stage | YES means | S name |
|---|---|---|
| 1 Power supply | never shown: a Zero cannot detect under-voltage, so expect UNKNOWN and use the power meter | |
| 2 Pi booted | uptime and kernel version are printed | |
| 3 iPod gadget loaded | the three modules are loaded and bound to the USB controller | |
| 4 iPodUSB sound card | the sound card that feeds the car exists | |
| 5 USB host detected | a car or laptop is on the data port | S0 |
| 6 iPod USB configuration selected | the host chose the iPod configuration (2), not mass storage (1) | S0 |
| 7 HID interface in use by the host | the host read the HID descriptor or sent reports; an open `/dev/iap0` alone proves nothing | S1 |
| 8 iAP session established | the head unit sent a valid iAP command | S2 to S10 |
| 9 Bluetooth audio connected | the phone has an A2DP connection | |
| 10 Digital audio streaming | playback runs without a restart and the host reads packets; the line also shows the digital audio negotiation | S11, S12 |
| 11 Metadata | the phone sends a title and the head unit asked for it in this iAP session | S10 |
| 12 Media controls | the last head-unit button of this iAP session reached the phone | S10 |

## Kit

- Pi Zero 2 W with heatsink or case; two micro-SD cards of the same size (one flashed, one spare); USB card reader.
- Cables: micro-USB **data** cable (Pi data port to car or laptop), micro-USB power cable, 2 A USB power supply, USB-A to micro-USB adapter if the car socket needs it.
- Inline USB power meter (voltage and current).
- Laptop with an SSH client, the SSH key used in Imager, and `scp`. The bench test needs Linux (or a Linux live USB); a MacBook can only inspect.
- A portable network for the car: a second phone's hotspot or a travel router. The test iPhone's own hotspot also works but adds load to its radios; prefer a separate device [assumed].
- The test iPhone with Spotify (or Music), music downloaded for offline use, and a track with non-ASCII characters in the title.
- Phone camera for the head-unit screen.

## What to record

One line per step in a text file on the laptop (`hwday-<date>.md`):

| Time | Stage | Expected | Observed | Pass/fail | Files (trace, diag, photo) |
|---|---|---|---|---|---|

Also record once:

- Head unit: model and software version (from the car's settings screen), where the USB socket is, whether it is labelled iPod/USB, and which other audio inputs the car has (AUX socket, its own Bluetooth audio). The decision point needs this.
- iPhone model and iOS version; app used.
- Pi: `uname -r`, `cat /opt/jaguarconnect/MANIFEST`, image `.manifest` label and SHA-256.
- Power meter readings: Pi idle, Pi streaming, during boot, and while cranking the engine.

## Day 1, Tuesday 2026-12-22

### 08:00 Prepare (desk)

1. Verify the image: `sha256sum -c jaguarconnect-v0.1.0-rc1-arm64.img.xz.sha256` prints `OK`. Note the label.
2. Optional, offline: `deploy/image/inspect-image.sh jaguarconnect-v0.1.0-rc1-arm64.img.xz` ends with `RESULT: all checks passed`.
3. Flash with Imager (INSTALLATION.md section 1; choosing Zero 2 W there is [assumed], untested with the local manifest; if the customisation dialog does not appear, use the `custom.toml` route from the same section): hostname `jaguarconnect`, your user, SSH public key, and the **car network** (hotspot or travel router) as Wi-Fi, with the Wi-Fi country.
4. Turn on the hotspot or travel router at home so the same network is used throughout.

### 08:30 First boot: stages 1 to 4 (bench, PWR port)

Power only the PWR port from the 2 A supply. The data port stays empty.

| Check | Expected |
|---|---|
| Wait up to 5 min, then `ssh <user>@jaguarconnect.local` | Login with the key; no password prompt. If `.local` fails, use the IP from the hotspot's client list |
| `uname -r` | `6.12.119+rpt-rpi-v8` |
| `apt-mark showhold` | eight packages: `linux-image-` and `linux-headers-` for `rpi-v8`, `rpi-2712`, `6.12.119+rpt-rpi-v8` and `6.12.119+rpt-rpi-2712` |
| `systemctl is-active jaguarconnect jaguarconnect-gadget bluealsa bluealsa-aplay-ipod` | `active` four times |
| `sudo jaguarconnect-diag` | stages 2, 3 and 4 YES; 1 UNKNOWN; 5 NO (no host yet). No bind errors under "Problems" |
| `xz -dcf "$(/usr/sbin/modinfo -n g_ipod_gadget)" \| grep -ac 'cannot add function'` | `3`: the patched kernel module is installed. With `0`, never select configuration 2 by hand |
| `vcgencmd measure_temp`; `df -h /` | temperature noted; root grown to the card size |

If stage 3 or 4 is NO, do not go to the car. This is the first time the audio function binds to the Pi's USB controller; the virtual USB test could not cover that.

### 09:00 Stage 9: pair and play (bench)

1. `sudo jaguarconnect-pair`. On the iPhone, open Settings > Bluetooth and choose "Jaguar Connect". Expect `Configured phone: <name> (<address>), connected` with **your** phone's name. If it is another phone, run `sudo jaguarconnect-pair --remove` and repeat. If it says that the switch is not complete, follow the lines below that message and check with `sudo jaguarconnect-pair --list`.
2. `bluetoothctl show` reports `Discoverable: no` and `Pairable: no`.
3. Start `sudo jaguarconnect-pair` again and close the SSH window while it waits. Log in again: `bluetoothctl show` must report `no` for both (at the latest 180 s after the start).
4. `sudo reboot`. Expect the iPhone to connect by itself within about a minute of the Pi starting; `sudo jaguarconnect-pair --list` shows `Connected yes`.
5. Play a track. `bluealsa-aplay -L` lists the phone with its codec and rate (44100 or 48000 Hz); record both. With `ssh -L 8080:127.0.0.1:8080 <user>@jaguarconnect.local`, http://127.0.0.1:8080 shows title, artist, position and duration.

### 09:30 Stages 5 to 7 and 10 on a laptop (bench)

Unplug the PWR cable **first**. Then connect the Pi's data port to the laptop, which now powers the Pi. Put the power meter in line and wait for the Pi to boot.

A normal Linux, macOS or Windows computer is **not** an iAP host. It never sends iAP, so stages 8, 11 and 12 cannot be YES here. It usually selects configuration 1 (mass storage), and then the HID and audio interfaces do not appear at all. No sound on a laptop is no proof that the Jaguar will fail, and sound on a laptop is no proof that it will work.

**Linux, read only: inspect both configurations.**

```
D=$(dirname "$(grep -lx 1297 /sys/bus/usb/devices/*/idProduct)"); echo "$D"
sudo lsusb -v -d 05ac:1297 | tee lsusb.txt | grep -E 'bNumConfigurations|bConfigurationValue|bNumInterfaces|bInterfaceNumber|bInterfaceClass'
cat "$D/bConfigurationValue"                # 1 = mass storage, 2 = iPod, empty = none
```

Expect two configurations: 1 with one Mass Storage interface, 2 with interfaces 0 (Audio control), 1 (Audio streaming) and 2 (HID). Keep `lsusb.txt`.

If `usbmuxd` is installed (Ubuntu desktop has it), its udev rule matches this product ID and sets the configuration to 0; the daemon may then select the last one, here 2 (iPod). Do not expect one result: look at `bConfigurationValue`. If it is empty or 0, stage 6 is NO with nothing wrong on the Pi; choose a configuration by hand as below. [Rule read in usbmuxd 1.1.1; untested with the Pi.]

**Linux: select configuration 2 by hand (untested).** Do this only if both conditions hold:

- The Pi has the patched kernel module (08:30 check). With the unpatched module, selecting an incomplete configuration crashed the gadget's kernel in the virtual test.
- `lsusb.txt` lists interfaces 0, 1 and 2 under configuration 2.

```
echo 2 | sudo tee "$D/bConfigurationValue"
sudo dmesg | tail -n 20                     # a HID device and a USB audio device bind [assumed]
arecord -l                                  # a capture card appears [assumed]
arecord -D hw:CARD=<name>,DEV=0 -f S16_LE -r 44100 -c 2 -d 10 bench.wav      # while the iPhone plays
echo 1 | sudo tee "$D/bConfigurationValue"  # back to mass storage
```

While `arecord` runs, `sudo jaguarconnect-diag` on the Pi should show stages 5, 6, 7, 9 and 10 YES, with `44100 Hz` for stage 10.

**macOS, read only.** This project has no tested way to change the configuration on macOS.

```
system_profiler SPUSBDataType | grep -i -A 12 ipod      # product ID 0x1297, vendor ID 0x05ac, current
ioreg -p IOUSB -l -w 0 | grep -E '"(idProduct|bNumConfigurations|kUSBCurrentConfiguration)"'
ioreg -r -c IOUSBHostInterface -l -w 0 | grep -E '"(bConfigurationValue|bInterfaceNumber|bInterfaceClass)"'
```

`idProduct` 4759 is `0x1297`. The last command lists only the interfaces of the selected configuration, of all USB devices; class 8 is mass storage, 1 audio, 3 HID. [assumed: property names, which vary by macOS version; untested with this device]

**Pass:** stage 5 is YES and the laptop lists both configurations. If not, fix the cable, the port or the overlay at home before going to the car.

### 10:30 Rollback check (bench, optional)

Run this from the unpacked offline bundle (INSTALLATION.md section 2); the copy in `/opt/jaguarconnect` has no `dist/`.

```
sha256sum /usr/local/bin/jaguarconnect                        # note the original
sudo deploy/install.sh --offline --binary /tmp/<other build>  # keeps the original, installs the other
sudo deploy/install.sh --rollback
```

Expect the original checksum back, `systemctl is-active jaguarconnect` to print `active`, and the phone still configured in `sudo jaguarconnect-pair --list`.

### 11:00 Car, parked: connect

1. Ignition on or engine running; do not plug in while cranking. Laptop and Pi on the car network.
2. PWR port empty. Plug the Pi's data port into the car's USB socket. Note the meter reading and the time; a trace file appears when the head unit sends its first report, and its name holds that time in UTC. No trace file means the head unit sent the Pi no HID report.
3. SSH in and open two sessions: `journalctl -f -u jaguarconnect -u bluealsa-aplay-ipod -u jaguarconnect-gadget`, and a free shell.

### 11:15 Car, parked: one stage at a time

Run `sudo jaguarconnect-diag` after each action and note the stages.

| Stage | Action | Expected | If not |
|---|---|---|---|
| 5 | plug in | controller state `configured` | charge-only socket, cable, power; try the other socket |
| 6 | none | configuration 2 (iPod) | if the car chose mass storage: follow rule 7, then `echo 'options g_ipod_gadget swap_configs=1' \| sudo tee /etc/modprobe.d/jaguarconnect.conf`, `sudo systemctl restart jaguarconnect-gadget`; record both runs. To undo it: rule 7 again, `sudo rm /etc/modprobe.d/jaguarconnect.conf`, `sudo systemctl restart jaguarconnect-gadget`; stage 6 then names configuration 2 as the iPod again |
| 7 | select the iPod/USB source | the host reads the HID descriptor, then sends reports | record; the host never started iAP |
| 8 | none | `iAP communication established`, then `head unit identified` or `head unit started IDPS`, then `head unit entered extended mode` or `head unit set UI mode 1` | look for `dropping command`; record the trace |
| 8, iAP2 | none | absent, or answered once and followed by iAP1 | stop rule 2 |
| 8, accessory authentication | none | may appear: `auth accessory-* accessory-to-ipod`, ending in `sent passed (not verified)` | record; this direction is harmless |
| 8, iPod authentication | none | ideally absent: `auth ipod-* requested-by-host` | stop rule 1 |
| 9, 10 | play on the phone | sound from the car speakers; stage 10 shows `44100 Hz` and `negotiation: accepted` | note which of 9 and 10 is NO; see "No sound" below |
| 11 | watch the display | title and artist, if the head unit shows them; non-ASCII title readable | photo |
| 12 | play/pause, next, previous on steering wheel and head unit | phone reacts within about a second | record which buttons work |

**No sound.** Play on the phone, select the iPod source, run `sudo jaguarconnect-diag` and compare its stage 10 line:

| Stage 10 line | Meaning | Next |
|---|---|---|
| NO, `negotiation: none` | no digital audio negotiation: authentication has not finished in this session and the car offered no rates | look at stage 8; keep the trace |
| NO, `negotiation: requested` | the app announced 44100 Hz after authentication and the car has not acknowledged it | keep the trace; look at the iAP negotiation first, not at USB audio |
| NO, `negotiation: refused` | the car declined, or does not offer 44100 Hz; `journalctl -u jaguarconnect \| grep 'digital audio:'` says which | keep the trace |
| NO, `negotiation: accepted`, and `the car has selected the stream but is not reading it` | negotiated, but the car does not read: every USB packet is missed | keep the archive before reselecting the source |
| NO, `negotiation: accepted`, and `no packets move` | negotiated, but the car does not read: no packet is even requested | keep the archive, then select the iPod source again |
| NO, `the car reads packets, but gets silence` | the car reads; the phone or the player on the Pi delivers nothing | stage 9; start playback; `systemctl status bluealsa-aplay-ipod` |
| NO, after the car slept or suspended USB, and `journalctl -k -b \| grep 'packet request lost: -11'` finds a line | the driver lost its USB requests during the suspend [suspected from the source code; not seen on hardware] | keep the archive, select another source in the car, then the iPod source again |
| YES | audio flows to the car | volume on the phone and the car, mute, selected source; then the head unit itself |

On a laptop `negotiation: none` or `unknown` is normal, because a laptop does not speak iAP.

**Listening check, parked, 30 minutes**, ideally with a 48 kHz source. The player logs each underrun (`journalctl -u bluealsa-aplay-ipod`); also watch the start time of the stream, which changes whenever playback restarts:

```
watch -n 5 grep trigger_time /proc/asound/iPodUSB/pcm0p/sub0/status
```

The sound lags the phone by 0.6 to 1 s (measured in a VM) plus Bluetooth buffering. That is expected, not a fault.

If the sound stops while the car still shows the source as playing, run `sudo jaguarconnect-diag` **before** reselecting the source: reselecting hides the evidence.

The start time should change only when you pause, skip or switch source. Note the time of each dropout; for regular intervals see TROUBLESHOOTING.md, stage 10.

### 12:30 Car, parked: ignition and power

1. Before every ignition-off or unplug in this section, run `sudo sync` (reason: 13:00, step 1); `sudo jaguarconnect-diag` also does this before it prints the archive path. Ignition off, wait 1 min, ignition on. Expect: the Pi boots or keeps running (depends on the socket), the phone reconnects, audio resumes without SSH. Record the time to audio. The Pi asks the phone every 30 s for 10 minutes after it boots or the USB host changes, later every 5 minutes.
2. Repeat 3 times. Note whether the socket stays powered with the ignition off.
3. Pull the USB plug while playing, wait 10 s, plug back in. Expect full recovery with no manual steps.
4. During engine start: meter reading, and whether the Pi reboots (stage 2 shows the uptime).

### 13:00 Car, parked: collect

1. Collect **before** unplugging the Pi or switching off the ignition, and run `sudo sync` last: the car's USB socket powers the Pi, the journal is in RAM, and the trace reaches the card with a delay, so a power cut may lose roughly its last 30 s. `sudo jaguarconnect-diag` also syncs before it prints the archive path; without a diag run, `sudo sync` is needed.
2. Run `sudo jaguarconnect-diag`, then on the laptop `scp '<user>@jaguarconnect.local:/var/tmp/jaguarconnect-diag-*.tar.gz' .`. The archives belong to the user who ran `sudo`, and `/var/tmp` survives a reboot. Copy the traces as in INSTALLATION.md section 6; they contain track titles.
3. Write the day's results into COMPATIBILITY.md (head-unit acceptance, iAP features used, power).

## Day 2, Wednesday 2026-12-23

Only if day 1 reached stage 10 in the car, or stopped for a reason that is not a stop rule.

1. 09:00, parked: repeat the car stages with the fixes from day 1. New traces for each change.
2. 10:00, parked: five ignition cycles and two cold starts (car off for 30 min). Record the time to audio each time.
3. 11:30, parked: car socket current under load. If the Pi reboots or Bluetooth drops on car power, the only alternative is a supply on the PWR port together with a data cable whose VBUS wire is cut (COMPATIBILITY.md#power). Bench-check that cable first.
4. 12:00, **only if 1 to 3 passed**: 30-minute drive with audio. Start playback before moving off and touch nothing until parked again (rule 3). Then run `sudo jaguarconnect-diag` and `vcgencmd measure_temp`.
5. 13:00: collect as on day 1. List open issues.

Not on these days: the read-only file system (stays off), turning Wi-Fi off, any change to authentication handling.

## Decision point: 2026-12-23 evening

Decide by 20:00 [assumed: leaves time to pack and sleep before 03:00]. After that, change nothing on the Pi.

| Result | Take | Leave at home |
|---|---|---|
| Drive passed, and the phone reconnects without help | Pi with its data cable, the spare SD card as a copy of the working one, the fallback | bench supply, power meter, card reader |
| Works parked, but drops out, reboots or needs SSH | the fallback as the main source; the Pi only if you want to look at it when parked | everything else |
| A stop rule applied, or stage 8 or 10 was never reached | only the fallback | the Pi and all its parts |

**Fallback:** whatever the car plays without the Pi: AUX cable, USB stick with music, or the car's own Bluetooth audio [assumed: not known which of these this car has; find out on day 1]. Test it on 12-23 and pack the cable.

**Spare card:** copy the working card after the last pairing, so the copy holds the same Bluetooth bond. A freshly flashed card would need new pairing: it has the same Bluetooth address but not the bond. Shut the Pi down (`sudo poweroff`), put the card in a Linux laptop, find its device with `lsblk`, and check the device name twice, because `dd` overwrites its target:

```
sudo dd if=/dev/<card> of=card.img bs=4M status=progress       # working card
sudo dd if=card.img of=/dev/<card> bs=4M conv=fsync status=progress   # spare card, same size or larger
```

The copy holds the Wi-Fi password, the SSH host key and the Bluetooth bond, so delete `card.img` afterwards and keep both cards private. Boot the spare once at home and check that the phone connects. [untested]

If the Pi misbehaves on the road, unplug it, use the fallback, and look at it when parked.
