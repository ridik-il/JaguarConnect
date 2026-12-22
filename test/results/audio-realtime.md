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

The loopback runs do not cover BlueALSA, Bluetooth, SBC/AAC decoding, the iPodUSB
driver, USB, or the clock drift between the phone and the head unit. The lifecycle runs
at the end use the real player and the real iPodUSB driver. **No test in this file sent
isochronous USB audio.**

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

On 2026-12-18 `run_offline.sh` and the short `run_loopback.sh` suite were repeated with
speexrate: both exit 0, `TIER 1 PASS` and `TIER 2 PASS`.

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

## Lifecycle: does sound come back by itself? (2026-12-18)

`test/audio/run_lifecycle.sh` boots a Debian bookworm guest; `test/audio/README.md` lists
what is real in it. Guest: kernel 6.12.122+deb13-amd64, systemd 252, bluez 5.66-1+deb12u3,
bluez-alsa-utils 4.0.0-2, libasound2 1.2.8-1+b1. QEMU emulates the CPU (no KVM), so CPU
figures do not carry over to the Pi.

```sh
flock ~/jc-work/heavy.lock test/audio/run_lifecycle.sh OUTDIR      # FIXED: exit 0, LIFECYCLE PASS
DEPLOY=OLD_DEPLOY flock ~/jc-work/heavy.lock test/audio/run_lifecycle.sh OUTDIR2   # BASELINE: exit 1, LIFECYCLE FAIL
```

The fixed run used `deploy/` plus `bluetooth.service.d/restart.conf` (see L4). The baseline
used the units of commit cf0c738 with only the user changed (L1); with the original user
there is no sound to interrupt. The fixed run was done twice, the second time with the
finished files: 53 PASS, 0 FAIL both times, about 7 minutes each. The tables give both runs.
The run was repeated on 2026-12-18 with all four patches: 0 failures, 53 PASS lines, 565 s.
Its emulated controller never reports missed packets, so it is only a regression check for
patch 0004; that fault is tested by injection in [usb-virtual.md](usb-virtual.md).

Kernel patches in the first runs (sha256). Patch 0004 came later and was not in them.

```
369e9effd3f1540eb149e076daa613cbf3f5af823fc2f374075b296c636b8534  0001-ipod_gadget-fail-the-bind-when-a-function-or-config-fails.patch
2156c03f0d4fd95fcca0cadec89cd2ac33c084d3821c31e1a1a6674b5f7563b6  0002-ipod_hid-undo-partial-setup-when-alloc-or-bind-fails.patch
17d8658e3ae07dc30b35c3b863b5a44a496ed819045f0f41d4bd0d7c6e55d6a4  0003-ipod_audio-undo-partial-setup-when-bind-fails.patch
```

### L1. The player could not reach BlueALSA on the Pi (fixed)

The unit had `DynamicUser=yes`. dbus-daemon disconnects a client whose user it cannot look
up. Looking up a dynamic user needs `libnss-systemd`, which is not among the 596 packages
of the base image (`2025-05-13-raspios-bookworm-arm64-lite.info`) and which `install.sh`
did not add. In the guest, without that package, every start failed with "Couldn't
initialize D-Bus context" and no sound was played. `bluealsa-aplay -L` in a container:
exit 1 as an unknown UID in group audio, exit 0 as the same UID once it was in
`/etc/passwd`. The unit now runs as `jaguarconnect`, which `install.sh` creates.

### L2. One stall silenced the player for good (fixed)

While the head unit does not take audio, the card's position stands still:

1. `wait_for_avail()` gives up after 1.1 times the buffer, 352 ms here, and the write
   returns `-EIO` (Linux 6.12.119 `sound/core/pcm_lib.c:1967-1973, 2025-2027`).
2. bluealsa-aplay 4.0.0 treats every write error except `EPIPE` as fatal for that playback
   thread (`utils/aplay/aplay.c:594-605`), but the process stays alive, so systemd sees
   nothing wrong.
3. A later property change finds the dead thread's entry and returns it
   (`aplay.c:655-664`). Only removal of the BlueALSA PCM, that is a Bluetooth disconnect,
   clears it.

Seen in the guest with the real driver: `Couldn't write to PCM: Input/output error`, then
`Exiting PCM worker`, then silence with the unit `active`. In the baseline, 10 of 10 stalls
at 44.1 kHz were still silent 15 s after the car took audio again.

48 kHz streams behave differently. They go through alsa-lib's rate plugin, which waits
without a time limit (alsa-lib 1.2.8 `pcm.c:7530`), so the write blocks and carries on
when the car returns.

The unit now watches the player's log and stops the player when a playback thread ends;
`Restart=always` starts a new one.

| Measured in the guest | 44.1 kHz | 48 kHz |
|---|---|---|
| Car takes audio again until sound, 2 x 10 stalls of 1 to 5 s | 180 to 2730 ms | 163 to 331 ms |
| The same after a 10 s stall or unplug (resolution 0.5 s) | 2823 to 2984 ms | 605 to 620 ms |
| How late the sound is afterwards | 631 to 827 ms | 836 to 1041 ms |

During a 60 s stall at 44.1 kHz: 21 restarts, 40 journal entries, 36258 and 36255 bytes (journal
export format). That is about 1260 restarts and 2.2 MB per hour, so the 32 MB journal holds
some 14 hours of it. 20 forced underruns logged 20 messages, 17760 bytes.

The alternative was one line in `g_ipod_audio`, a long `substream->wait_time`, which would
make 44.1 kHz writes block as 48 kHz writes do. It would save up to 2.4 s after a stall
and the restarts. It was not chosen: the sound then stays later, as the 48 kHz column shows,
it does not cover the other ways a playback thread ends (FIFO closed, read or open error),
and it needs new kernel modules. The 48 kHz figures are a lower limit for it.
`fake_bluealsa.py` drops what the full FIFO cannot take; the Bluetooth socket of the real
bluealsa also holds audio. [assumed: from `src/io.c`, not measured]

The restart does not help when the car still has the stream selected but the driver has no
packets queued. The driver drops a packet that completes with an error and queues new ones
only when the car selects the stream (`ipod_audio.c`, `ipod_audio_iso_complete()` and
`ipod_audio_start()`), so after four errors nothing moves. Opening the card again does not
change that: at 44.1 kHz the player would restart about every 3 s without sound, at 48 kHz
it would block, until the car selects the stream again or USB reconnects. Patch 0004
addresses this. [assumed: from source; the stand-in controller never reports an error, so
these tests neither show the fault nor test 0004. The 2026-12-18 run with all four patches
only checks that 0004 breaks nothing; the injected-fault test is in
[usb-virtual.md](usb-virtual.md)]

The fix depends on the log text `Exiting PCM worker`. The guest test takes the text from
the unit and looks for it in the installed player. Its control run changes the text in the
player: the check fails, and the car stays silent after a stall.

### L3. A crash of bluealsa left the player stopped (fixed)

`BindsTo=` stops the player when bluealsa dies. systemd does not apply `Restart=` to a unit
stopped that way, and bluealsa's automatic restart only passes on a try-restart, which does
nothing for a stopped unit (systemd 252 `transaction.c`, `JOB_TRY_RESTART`). `bluealsa.service.d`
now has `Wants=bluealsa-aplay-ipod.service`, so every start of bluealsa starts the player,
and no start limit: bluealsa's default of 5 starts in 10 s with a 100 ms delay gave up quickly.

### L4. Nothing restarts bluetoothd (needs a change outside this directory)

Debian's `bluetooth.service` has `Restart=` commented out. After `kill -9`, bluetoothd
stayed dead in a run without the drop-in; `bluetoothctl devices` did not start it. With
`bluetooth.service.d/restart.conf` (`Restart=on-failure`, `RestartSec=2`) it came back.

### Results

| Interruption | What brings the sound back | Baseline | Fixed |
|---|---|---|---|
| 44.1 kHz: phone plays before the car takes audio | log watch, `Restart=` | FAIL | PASS |
| 44.1 kHz: car stops taking audio for 10 s | log watch, `Restart=` | FAIL | PASS |
| 44.1 kHz: USB unplugged for 10 s | log watch, `Restart=` | FAIL | PASS |
| 44.1 kHz: Bluetooth drops while the car takes no audio | log watch, `Restart=` | FAIL | PASS |
| 48 kHz: the same four | the blocked write carries on | PASS | PASS |
| Phone pauses; Bluetooth drops and returns (both rates) | bluealsa-aplay itself | PASS | PASS |
| Underrun | bluealsa-aplay itself | PASS | PASS |
| Player crashes (SIGSEGV) | `Restart=always` | PASS | PASS |
| bluealsa crashes | `Restart=`, then `Wants=` | FAIL | PASS |
| bluealsa stopped and started | `Wants=` | FAIL | PASS |
| `systemctl restart bluealsa` | restart passed on through `BindsTo=` | PASS | PASS |
| bluealsa crashes 8 times in a row | no start limit | not reached | PASS |
| Gadget service stopped and started, or restarted | udev rule | PASS | PASS |
| A second phone after the first one stalled | log watch, `Restart=` | not reached | PASS |
| bluetoothd crashes | proposed `bluetooth.service.d` | FAIL (L4) | PASS |

Also PASS in the fixed run: one player process; stock `bluealsa-aplay.service` not running;
no player process left after a SIGTERM stop (190 ms), after a crash, and after a stop during
a stall; the crash status `11/SEGV` is in the journal; an underrun is in the journal within
2 s; `plughw:CARD=iPodUSB` without the card fails with "No such device" and does not fall
back to another device; no kernel warning. The baseline ended at the crash loop: the test
then killed itself with `kill -9 0`, since fixed. [assumed: PID 0 because bluealsa had
reached its start limit]

### The car negotiates before it streams (2026-12-19)

In the runs above a stand-in process held `/dev/iap0` open and the car selected the
streaming interface unasked. The guest now runs the real app under the real
`jaguarconnect.service`. `car.py drive` speaks iAP over the host's hidraw node and selects
the interface only after the exchange below. `>` is from the car.

```
> 00 13 ... 00 00 00 02 00 00 02 00   identify: lingoes 0, 2, 4, 0x0A, authenticate now
< 00 02 00 13    < 00 14              accepted; certificate request
> 00 15 (2 sections, filler)          < 00 02 00 15, then < 00 16 00
< 00 17 (challenge, counter 1)        > 00 18 (filler)     < 00 19 00
< 0A 02                               > 0A 03: 32000, 44100, 48000 Hz
< 0A 04 00 00 AC 44 ...               44100 Hz             > 0A 00 00 04
car: SELECTED the stream at 44100 Hz
```

| Scenario | Expected | Result |
|---|---|---|
| Car with authentication | stream selected after the exchange, then sound | PASS |
| Car that declines authentication (device ID 0) | the app still asks for the rates, then as above | PASS; FAIL before the app was changed (below) |
| App crashes while streaming (SIGSEGV) | car loses the iPod, silence, systemd restarts the app, the car negotiates again, sound | PASS |
| Control: the car never sends its rates | "NOT selecting the stream, never got: sample rate agreed", no audio packet | PASS |
| Control: a process that holds `/dev/iap0` and never answers | "NOT selecting the stream, never got: identification accepted, ...", no audio packet | PASS |
| Control: the real app put back, same car | stream selected, sound | PASS |
| All interruption tests in the Results table above, now with the real app | sound comes back | PASS |

Full run with patches 0001 to 0008 and the uncommitted app of 2026-12-19: exit 0, 70 PASS, 0 FAIL,
575 s without KVM. An earlier short run used the app before its digital audio change was
finished. The car that declines authentication was then never asked for its rates, did not
select the stream, and the test failed. No capture shows a real car doing this; the case
covers hosts that never send authentication data.

The stand-in car follows our reading of the protocol. A pass shows that our sequence is
consistent with that reading. **It does not show that the Jaguar sends these requests, accepts
these answers or selects the stream after them.** The app does not check the filler
certificate and signature. The USB audio packets still do not reach an emulated host.

Since 2026-12-22 the app presents the iPod only once a phone's media player is connected, or
after 60 s. The guest has no Bluetooth, so `fake_bluez.py` owns `org.bluez` with one connected
phone and its AVRCP player; every start of the app logs `presenting the iPod: phone connected`
about 0.25 s after it starts waiting. The real `bluetoothd` gets the name for its own scenario.
Full run of 2026-12-22 on commit 31aa30b with these test changes: exit 0, 72 PASS, 0 FAIL,
661 s without KVM. Without the fake (CI run 51144374910 and here) the gadget did not enumerate
in time and the run failed after 69 s.

The console log has the guest's journal only since 2026-12-22 (`journal-to-console.service`).
The kernel command line options used before put nothing of the journal there.

### CI run 50521874895 failed on a notice, not on a fault (fixed)

All audio checks passed on the hosted runner. The last check, "kernel log has no warning or
oops", matched `WARNING:` anywhere in a line:

```
[    0.030746] Speculative Return Stack Overflow: WARNING: See https://kernel.org/doc/html/latest/admin-guide/hw-vuln/srso.html for mitigation options.
FAIL kernel log has no warning or oops
```

The guest kernel prints this advice at boot on an AMD Zen CPU. The runner has KVM, so the
guest sees the runner's CPU; this VM has no KVM, and QEMU's emulated default CPU is not
affected. `-cpu EPYC-Milan` without KVM gives the same line and the same failure; with
`-cpu max` the old check passes.

The check now looks for `WARNING:` at the start of a message, where the kernel's `WARN()` puts
it, and for the `cut here` line above every `WARN()`. Each run writes the notice to the kernel
log and requires a pass, then writes a `WARNING: CPU:` line and requires the check to notice.
NOT TESTED on GitHub until it is pushed.

Also checked: after a reinstall of `bluez-alsa-utils` through its package scripts, the
disabled stock `bluealsa-aplay.service` stays disabled, and no other unit starts it.

Not tested: a real iPhone or Bluetooth link, dwc2, the Pi, how the head unit behaves.

## Needs hardware

- On the Pi, check which period and buffer bluealsa-aplay actually gets on
  iPodUSB (`cat /proc/asound/iPodUSB/pcm0p/sub0/hw_params` while playing).
- Run the 600 s tap capture from `test/audio/README.md` with a 48 kHz and
  a 44.1 kHz phone stream.
- Measure clock drift between phone and head unit: count dropouts over a
  drive of 30 minutes or more.
- Check that `hw_ptr` advances only while the head unit has selected
  the audio interface.
