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
