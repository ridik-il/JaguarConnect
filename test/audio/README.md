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
| `gen_pcm.py` | Writes a test WAV: 2 s tone, 1 s silence, 2 s tone. Left channel 440 Hz, right channel 1000 Hz, -6 dBFS. |
| `analyze_pcm.py` | Checks a WAV: 44100 Hz, 2 channels, S16_LE, no full-scale samples, L/R frequencies (catches swapped or mono audio), signal length, gap count (catches dropouts) and silence. Exits 0 only if all checks pass. |
| `run_offline.sh` | Tier 1. Plays 44.1 and 48 kHz sources through an ALSA plug converting to 44100/S16_LE/2ch and records the plug output to a file. Also confirms the analyzer rejects swapped, clipped, gapped and wrong-rate input. |
| `run_loopback.sh` | Tier 2. Uses `snd-aloop` as the card, in real time: a clean run, an underrun (writer stopped 1 s) and a writer restart. |
| `ipod-tap.conf` | Hardware day. Records every frame sent to the real iPodUSB card. |

Both Python scripts use only the standard library. Run them with `python3 -I`.
Output goes to `test/audio/out/`, which must be in `.gitignore`.

## On the VM or any Linux machine

```sh
test/audio/run_offline.sh          # tier 1: needs alsa-utils, no sound card, no root
sudo modprobe snd-aloop            # tier 2 only
test/audio/run_loopback.sh         # exits 77 (skip) if there is no Loopback card
sudo modprobe -r snd-aloop
```

`run_offline.sh` uses the deployed `deploy/etc/asound.conf` when the
speexrate plugin (`libasound2-plugins`) is installed. Without the plugin it
uses ALSA's built-in linear converter and prints which one it used.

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
     bluealsa-aplay --pcm=ipodtap; \
   python3 -I test/audio/analyze_pcm.py /tmp/ipod-tap.wav --expect-gaps 1 --silence 2; \
   sudo systemctl start bluealsa-aplay-ipod.service
   ```

   Run it as a user in the `audio` group. The ALSA file plugin does not
   overwrite an old capture, hence the `rm`. An extra gap during a 600 s
   tone is a dropout; note when it happened.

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
