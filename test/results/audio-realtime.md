# Audio data plane: real-time loopback results

Date: 2026-12-17/18 (UTC). Machine: Ubuntu VM, kernel 7.0.0-44-generic
(CONFIG_HZ=1000), alsa-lib 1.2.11, alsa-utils 1.2.9, Python 3.12.3.
`snd-aloop` was loaded by the owner with `sudo modprobe snd-aloop`.

The `snd-aloop` loopback card stands in for the iPodUSB card. The writer
(`aplay`) goes through `plug` with the converter from
`deploy/etc/asound.conf` into `hw:Loopback,0,0` at 44100 Hz, S16_LE, 2 ch.
Those are the limits in `ipod_audio.c` at the pinned SHA. `arecord`
captures `hw:Loopback,1,0`, and `test/audio/analyze_pcm.py` checks the
capture.

Not covered here: BlueALSA, Bluetooth, SBC/AAC decoding, the iPodUSB driver,
USB, and the clock drift between the phone and the head unit. Nothing in
this file validates any of them.

## Converter

`libasound2-plugins` is not installed on the VM, and installing it needs
root. Its Ubuntu package (1.2.7.1-1ubuntu5) was unpacked without
installing it, and ALSA was pointed at the unpacked copy:

```sh
cd /tmp/plug && apt-get download libasound2-plugins && dpkg -x libasound2-plugins_*.deb root
export ALSA_PLUGIN_DIR=/tmp/plug/root/usr/lib/x86_64-linux-gnu/alsa-lib
```

`aplay -v` confirms `Converter: libspeex (external)`, so the runs below use
the deployed `speexrate_medium` converter. Tier 1 was also run with
ALSA's built-in linear converter.

## Commands

```sh
test/audio/run_offline.sh                                  # tier 1, linear
ALSA_PLUGIN_DIR=... test/audio/run_offline.sh              # tier 1, speexrate
ALSA_PLUGIN_DIR=... test/audio/run_loopback.sh test/audio/out/rN    # N = 1, 2, 3
ALSA_PLUGIN_DIR=... SUSTAIN_TONE=300 \
  WRITER_OPTS="--period-time=20000 --buffer-time=320000" \
  test/audio/run_loopback.sh test/audio/out/sus            # suite + 601 s run
ALSA_PLUGIN_DIR=... SUSTAIN_TONE=30 WRITER_OPTS="<opts>" \
  test/audio/run_loopback.sh test/audio/out/q              # period comparison
```

Lint: `shellcheck test/audio/*.sh` reports nothing, and `ruff check --no-cache test/audio`
reports "All checks passed!".

## Results

Tier 1 (offline) passes with both converters. The analyzer rejects all six
faulty inputs: swapped channels, clipping, a 5 ms gap, 1 ms of dropped
frames, 1 ms of repeated frames, and a 48 kHz file.

Tier 2: three repeat runs of the short suite all ended `TIER 2 PASS`. The
first full run, which included the sustained case, ended `TIER 2 FAIL`
because of the small-buffer case. Its pass rule was then corrected (see 4c).

| # | Case | Result (3 repeat runs unless noted) |
|---|------|------|
| 1 | Clean run, 44.1 kHz source | PASS. Signal span 220528 frames (want 220500 ± 220). Gap 0.999 s. 0 phase jumps. 0 xruns. |
| 1 | Clean run, 48 kHz source | PASS. Span 220572 frames. Gap 0.999 s. 0 phase jumps. 0 xruns. |
| 2 | Frame integrity | Gaps are found with 1 ms windows. Dropped or repeated frames are found sample by sample, using the residual of the sine recurrence (threshold 500 LSB; jumps within 10 ms count as one). A single dropped or repeated 1 ms block is detected (offline self-check). |
| 3 | Channel order | Every run: L 439.8–440.1 Hz, R 999.8–1000.0 Hz. Never swapped. |
| 4a | Underrun: writer stopped 1 s | 1 underrun reported by aplay. Capture shows a 0.619–0.624 s gap and no phase jump. Afterwards the signal resumes at the right frequencies. aplay recovered without help. |
| 4b | Overrun: reader stopped 0.7 s | 1 overrun reported by arecord. Capture shows exactly 1 phase jump (t ≈ 1.753–1.757 s) and no silence. The first tone block is 0.74 s short. |
| 4c | 5 ms writer buffer (`--buffer-size=256 --period-size=64`) | Underruns vary from run to run. Earlier runs had 2, 1, 2 and 2; the 3 repeats had 0. With 2 underruns, one run showed 1 gap of 1 ms plus 1 phase jump, and another showed a +1.4 % frequency error and a peak of -5.08 dBFS: the speex converter's output disturbed after each underrun. Every gap or phase jump matched a reported underrun, and the signal recovered each time. |
| 5 | Restart like the unit: `kill -9` the writer, wait 2 s (`RestartSec=2`), start a new writer | PASS. Gap 2.055–2.058 s, then the full signal. 0 phase jumps. |
| 6 | Sustained 601 s (2 × 300 s tone, 48 kHz source, 20 ms period, 320 ms buffer) | PASS. Span 26504148 frames (want 26504100; 48 frames is within the 1 ms window). L -1 ppm, R ±1 ppm. 1 gap (the designed 0.999 s silence). 0 phase jumps. 0 underruns, 0 overruns. Both PCMs were `RUNNING` in all 61 status samples. `hw_ptr` advanced about 441k frames per 10 s. |
| 7 | Memory (RSS, sampled every 10 s during case 6) | aplay: 4220 kB at the start, 4304 kB from 10 s on, flat to the end. arecord: 3664 kB flat. No growth. |

aplay's "underrun!!! (at least N ms long)" figures are not durations: a
1 s stall printed about 1999 ms. Count the messages; do not use their
times.

## Findings

### F1. Mismatched periods make plug convert at the wrong rate

ALSA's rate plugin, speex included, converts at the ratio of the two
period sizes, not the ratio of the two sample rates. The bluez-alsa 4.0.0
manual (`--pcm-period-time`) describes the same effect. 60 s runs, 48 kHz
source:

| Writer periods (client / card) | Predicted | Measured |
|---|---|---|
| 1115 / 1025 frames (`--period-size=1115`) | +580 ppm | L/R -576 ppm; span +1600 frames over 61 s (+595 ppm) |
| 960 / 882 frames (`--period-time=20000 --buffer-time=320000`) | 0 | L/R +1/+6 ppm; span +60 frames (window resolution) |
| 64 / 59 frames (case 4c) | +3400 ppm | -3280 / -3462 ppm |

Before the fix, the unit ran bluealsa-aplay with its default 100 ms period. The
iPodUSB card allows at most 4096 bytes per period, which is 1024 frames,
so the card's period is clamped to 1024 frames. The 48 kHz side then gets
1115 frames per period. That would convert at 1024/1115 against 147/160,
or -396 ppm. The writer would consume 48 kHz input 396 ppm faster than the
phone sends it. With a full 16384-frame buffer, that drains it in about
15 minutes, which means a dropout roughly every 15 minutes on 48 kHz
streams. [assumed: derived from the `ipod_audio.c` limits and the rate
measured here; not measured on the Pi.] 44.1 kHz streams have no rate
plugin in the path and are not affected.

A 20 ms period is a whole number of frames at both rates: 882 frames at
44.1 kHz and 960 at 48 kHz. 882 frames is 3528 bytes, under the 4096-byte
limit. A 320 ms buffer is 16 periods: 14112 frames, 56448 bytes. Both fit
`ipod_audio.c` (at most 64 KiB and 4–16 periods). [assumed: 4 KiB pages
on the Pi Zero 2 W kernel.]

### F2. Without the speexrate plugin, 48 kHz playback failed

The first `asound.conf` named only `speexrate_medium`. With the plugin
missing, plughw did not fall back: 48 kHz playback failed with "Cannot
find rate converter" (reproduced in tier 1). The fallback list
`[ "speexrate_medium" "linear" ]` played 48 kHz with no plugin installed.

### F3. snd-aloop drain artefact (test harness only)

When a writer drains at the end of a file, `snd-aloop` corrupts the
capture. 295 frames become zeros 2155 frames before the end of the data.
After the end, 20 frames of silence follow, then 295 stale frames from the
start of the ring buffer. This happens with `hw:Loopback,0,0` directly too,
so plug and rate are not the cause.

```sh
arecord -D hw:Loopback,1,0 -f S16_LE -r 44100 -c 2 -d 7 x.wav &
sleep 0.3; aplay -D hw:Loopback,0,0 src-44100.wav   # source without --tail
```

Every loopback source now ends with 1 s of silence (`gen_pcm.py --tail 1`)
to keep the artefact off the signal. Whether the iPodUSB driver shows
anything similar at a drain (a pause or a phone disconnect) is untested.

## Deploy changes (applied)

Both findings are applied in `deploy/`:

- F1: `deploy/systemd/bluealsa-aplay-ipod.service` runs
  `bluealsa-aplay --single-audio --pcm=plughw:CARD=iPodUSB,DEV=0 --pcm-period-time=20000 --pcm-buffer-time=320000`.
- F2: `deploy/etc/asound.conf:3` is
  `defaults.pcm.rate_converter [ "speexrate_medium" "linear" ]`.

## Needs hardware

- On the Pi, check which period and buffer bluealsa-aplay actually gets on
  iPodUSB (`cat /proc/asound/iPodUSB/pcm0p/sub0/hw_params` while playing).
- Run the 600 s tap capture from `test/audio/README.md` with a 48 kHz and
  a 44.1 kHz phone stream.
- Measure clock drift between phone and head unit: count dropouts over a
  drive of 30 minutes or more.
- Check that `hw_ptr` advances only while the head unit has selected
  the audio interface.
