# Audio data-plane tests

These tests check the PCM path into the iPodUSB card.

```
iPhone A2DP -> bluealsa -> bluealsa-aplay -> plughw (rate/format conversion) -> iPodUSB card -> USB -> head unit
```

An iAP "start audio" response does not show that audio flows. Only PCM
frames do: the card's ALSA status is `RUNNING` with `hw_ptr` advancing,
or a capture of the frames passes the analyzer.

| File | Purpose |
|------|---------|
| `gen_pcm.py` | Writes a test WAV: 2 s tone, 1 s silence, 2 s tone (lengths adjustable, optional trailing silence). Left channel 440 Hz, right channel 1000 Hz, -6 dBFS. |
| `analyze_pcm.py` | Checks a WAV: 44100 Hz, 2 channels, S16_LE, no full-scale samples, L/R frequencies and their error in ppm (catches swapped or mono audio and rate errors), signal length, silent gaps at 1 ms resolution, sample-level phase jumps (dropped or repeated frames with no silence) and the designed silence. Exits 0 only if all checks pass. |
| `converter.sh` | Loads the deployed `asound.conf`: speexrate when the plugin is present, else ALSA's linear converter. |
| `run_offline.sh` | Tier 1. Plays 44.1 and 48 kHz sources through an ALSA plug converting to 44100/S16_LE/2ch and records the plug output to a file. Also confirms the analyzer rejects swapped, clipped, gapped, dropped-frame, repeated-frame and wrong-rate input. |
| `run_loopback.sh` | Tier 2. Uses `snd-aloop` as the card, in real time: clean runs at 44.1 and 48 kHz, a forced underrun, a forced capture overrun, a 5 ms writer buffer, a kill-and-restart like the systemd unit, and optionally a sustained run with RSS and card status every 10 s. Results: `test/results/audio-realtime.md`. |
| `run_lifecycle.sh`, `lifecycle/` | Lifecycle. Boots a Debian bookworm guest and interrupts the audio path in every way the car and the phone can; checks that sound comes back by itself. See below. |
| `ipod-tap.conf` | Hardware day. Records every frame sent to the real iPodUSB card. |

Both Python scripts use only the standard library. Run them with `python3 -I`.
Output goes to `test/audio/out/`, which must be in `.gitignore`.

## On the VM or any Linux machine

```sh
test/audio/run_offline.sh          # tier 1: needs alsa-utils, no sound card, no root
sudo modprobe snd-aloop            # tier 2 only
test/audio/run_loopback.sh         # about 1 minute; exits 77 (skip) without a Loopback card
SUSTAIN_TONE=300 WRITER_OPTS="--period-time=20000 --buffer-time=320000" \
  test/audio/run_loopback.sh       # adds a 601 s run (about 11 minutes)
sudo modprobe -r snd-aloop
```

Both scripts use the deployed `deploy/etc/asound.conf`. It picks the
speexrate plugin (`libasound2-plugins`) when installed and falls back to
`linear`. Without root, unpack the plugin and point ALSA at it:

```sh
mkdir -p /tmp/plug && cd /tmp/plug && apt-get download libasound2-plugins && \
  dpkg -x libasound2-plugins_*.deb root
ALSA_PLUGIN_DIR=/tmp/plug/root/usr/lib/x86_64-linux-gnu/alsa-lib test/audio/run_loopback.sh
```

The sustained run's large WAVs stay in `test/audio/out/`; delete them
afterwards.

## Lifecycle tests

```sh
test/audio/run_lifecycle.sh [OUTDIR]     # about 10 minutes; needs Docker and Go
```

Exit status: 0 passed, 1 failed, 77 `BLOCKED` (no Docker or Go, or the image is missing and
cannot be built). The first build downloads packages from snapshot.debian.org, the kernel
driver source and ipod-gadget; later runs use Docker's cache and no network, except that a
change to `deploy/pins.sh` or `deploy/kernel/patches` fetches both sources again. The script
runs QEMU in an unprivileged container and changes nothing on the host. `DEPLOY=DIR` tests
another copy of `deploy/`. The app is built from the working tree, and every patch in
`deploy/kernel/patches` is applied.

`OUTDIR/lifecycle.log` has the checks, `OUTDIR/lifecycle-console.log` the guest's kernel log
and journal (`journal-to-console.service`). A failed run prints the end of the second and the failed checks; the CI job
keeps both files for 7 days as the artifact `audio-lifecycle-logs`.

| In the guest | Real or stand-in |
|---|---|
| systemd 252, udev, D-Bus, `bluealsa-aplay` 4.0.0, alsa-lib 1.2.8, speexrate | Real, the target's versions (amd64) |
| The app, under `deploy/systemd/jaguarconnect.service` | Real, built for amd64. Audio does not pass through it |
| `bluetoothd`, the phone's media player | `fake_bluez.py`: one connected phone with an AVRCP player, so that the app presents the iPod at once. The real `bluetoothd` runs in one scenario |
| `deploy/systemd`, `asound.conf`, `70-jaguarconnect.rules` | Real, unchanged |
| `g_ipod_audio`, `g_ipod_hid`, `g_ipod_gadget` with the patches from `deploy/kernel` | Real code on Debian's 6.12 kernel, amd64 |
| USB controller and car | `dummy_hcd` with `dummy_hcd-iso.patch`, which takes one audio packet per millisecond while the streaming interface is selected; `car.py` selects it, cuts the port's power, or plays the accessory (below) |
| `bluealsa`, Bluetooth, iPhone | `fake_bluealsa.py`: the D-Bus interface and the FIFO of BlueALSA 4.0.0 |

`car.py drive` speaks iAP over the host's hidraw node: it identifies, answers the
authentication requests with filler bytes, offers 32, 44.1 and 48 kHz, and selects the
streaming interface only after the app has agreed one of these rates. It shares no code with
the app. The interruption tests select the interface directly (`car.py stream`). The car's
behaviour is our reading of the protocol, so a pass shows that our side is consistent with
that reading. It does not show what the Jaguar does.

"The car hears sound" means that packets that are not all zero left `g_ipod_audio`. No
isochronous USB transfer takes place, so this says nothing about dwc2 or the head unit.

## On the Pi (hardware day)

1. Make the test signal and play it from the iPhone at full volume (for
   example from the Files app). Longer blocks make clock drift visible:

   ```sh
   python3 -I test/audio/gen_pcm.py jc-test.wav --tone 600 --silence 2
   ```

2. Check that frames reach USB while the phone is playing:

   ```sh
   cat /proc/asound/iPodUSB/pcm0p/sub0/status; sleep 1; cat /proc/asound/iPodUSB/pcm0p/sub0/status
   ```

   `state: RUNNING` with `hw_ptr` higher in the second read means the head
   unit is consuming audio. If `hw_ptr` stays the same, the host has not
   selected the audio streaming interface. `ipod_audio.c` advances `hw_ptr`
   only when USB isochronous transfers complete.

3. Record exactly what goes into the card and analyze it (one command, stop
   with Ctrl-C after the phone finishes playing):

   ```sh
   rm -f /tmp/ipod-tap.wav; sudo systemctl stop bluealsa-aplay-ipod.service && \
   ALSA_CONFIG_PATH=/usr/share/alsa/alsa.conf:$PWD/test/audio/ipod-tap.conf \
     bluealsa-aplay --pcm=ipodtap --pcm-period-time=20000 --pcm-buffer-time=320000; \
   python3 -I test/audio/analyze_pcm.py /tmp/ipod-tap.wav --expect-gaps 1 --silence 2; \
   sudo systemctl start bluealsa-aplay-ipod.service
   ```

   Run it as a user in the `audio` group, with the same period and buffer
   options as the unit's `ExecStart`. The ALSA file plugin does not
   overwrite an old capture, hence the `rm`. An extra gap or a phase jump
   during a 600 s tone is a dropout; the analyzer prints when it happened.
   The ppm figures show the rate error of the conversion. They do not show
   the phone-to-USB clock drift: the tap records before the card.

4. For a true far-end capture, connect the Pi's USB data port to a Linux
   laptop instead of the car. On the laptop, find the card with `arecord -l`,
   then run:

   ```sh
   arecord -D hw:CARD=<name>,DEV=0 -f S16_LE -r 44100 -c 2 -d 30 far.wav && \
     python3 -I test/audio/analyze_pcm.py far.wav --expect-gaps 1 --silence 2
   ```

   [assumed: a Linux host binds snd-usb-audio to the gadget's UAC1
   interface without an iAP session; not tested.]

## What these tests do not show

- The SBC/AAC decode and the Bluetooth link. They need a phone and a Pi.
- What the head unit plays. Use step 2 or 4 above, then listen in the car.
