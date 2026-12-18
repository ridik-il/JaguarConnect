"""Check a captured WAV against the iPodUSB format and the gen_pcm.py signal.

    python3 -I analyze_pcm.py CAPTURE.wav [--expect-seconds S]
                              [--expect-gaps N] [--expect-glitches N]
                              [--silence S]

Checks:
- format: 44100 Hz, 2 ch, S16_LE;
- clipping: no sample at full scale;
- channels: left 440 Hz and right 1000 Hz in every tone run (catches
  swapped or mono audio); the frequency error in ppm shows rate drift;
- frames (with --expect-seconds): first tone onset to last tone end;
- gaps: exactly N silent stretches between tone runs, found with 1 ms
  windows (underruns and writer restarts show up here);
- glitches: exactly N sample-level phase jumps inside tone runs (dropped
  or repeated blocks with no silence, e.g. capture overruns);
- silence (with --silence): one gap lasts S seconds and stays quiet.
Exit status 0 means every check passed.
"""

import argparse
import math
import sys
import wave
from array import array
from itertools import islice

RATE, CHANNELS, WIDTH = 44100, 2, 2
LEFT_HZ, RIGHT_HZ = 440.0, 1000.0
WINDOW_S = 0.001
TONE_DBFS = -30.0  # window RMS above this on both channels counts as tone
FREQ_TOL = 0.01
TIME_TOL_S = 0.005
SILENCE_DBFS = -50.0  # the designed silence must stay below this peak
# A clean sine obeys x[n+1] = 2cos(w)x[n] - x[n-1]. Through ALSA's
# converters the residual stays far below this (about 160 LSB worst case
# for linear interpolation at 1 kHz); dropping or repeating even one
# frame moves it by up to A*w, about 1000-2300 LSB at -6 dBFS.
GLITCH_LSB = 500
MERGE_S = 0.010  # jumps closer than this count as one event
REPORT_MAX = 10


def dbfs(x):
    return 20 * math.log10(x / 32768) if x > 0 else -math.inf


def zero_crossing_hz(x, rate):
    changes = sum((a < 0) != (b < 0) for a, b in zip(x, islice(x, 1, None)))
    return changes / 2 / (len(x) / rate)


def jumps(x, hz, rate):
    """Indices into x where the sine recurrence breaks."""
    k = 2 * math.cos(2 * math.pi * hz / rate)
    return [i + 1 for i, (a, b, c) in enumerate(zip(x, islice(x, 1, None), islice(x, 2, None)))
            if abs(c - k * b + a) > GLITCH_LSB]


def events(idx, merge):
    """Merge sorted indices closer than `merge` into single events."""
    out = []
    for i in idx:
        if not out or i - out[-1] > merge:
            out.append(i)
    return out


def runs(flags):
    """Yield (start, end) index ranges of consecutive True values."""
    start = None
    for i, f in enumerate(flags + [False]):
        if f and start is None:
            start = i
        elif not f and start is not None:
            yield start, i
            start = None


def main():
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    p.add_argument("wav")
    p.add_argument("--expect-seconds", type=float)
    p.add_argument("--expect-gaps", type=int, default=1)
    p.add_argument("--expect-glitches", type=int, default=0)
    p.add_argument("--silence", type=float)
    a = p.parse_args()

    with wave.open(a.wav, "rb") as w:
        rate, ch, width = w.getframerate(), w.getnchannels(), w.getsampwidth()
        raw = w.readframes(w.getnframes())
    # Count frames from the data read: a capture killed mid-run may carry
    # a header with a stale or placeholder length.
    n = len(raw) // (ch * width)
    raw = raw[: n * ch * width]
    print(f"file={a.wav} rate={rate} channels={ch} bits={width * 8} frames={n} seconds={n / rate:.4f}")
    failed = []

    def check(name, ok, detail):
        print(f"{'PASS' if ok else 'FAIL'} {name}: {detail}")
        if not ok:
            failed.append(name)

    fmt_ok = (rate, ch, width) == (RATE, CHANNELS, WIDTH)
    check("format", fmt_ok, f"{rate} Hz, {ch} ch, {width * 8} bit (want {RATE}, {CHANNELS}, 16)")
    if not fmt_ok:
        print("RESULT FAIL format")
        return 1

    pcm = array("h", raw)
    del raw
    left, right = pcm[0::2], pcm[1::2]

    peak = max(max(pcm, default=0), -min(pcm, default=0))
    at_fs = pcm.count(32767) + pcm.count(-32768)
    check("clipping", at_fs == 0, f"peak {dbfs(peak):.2f} dBFS, {at_fs} samples at full scale")

    win = round(WINDOW_S * rate)
    floor = (32768 * 10 ** (TONE_DBFS / 20)) ** 2 * win  # sum of squares at the threshold
    tone = [sum(s * s for s in left[i : i + win]) > floor and sum(s * s for s in right[i : i + win]) > floor
            for i in range(0, n - win + 1, win)]
    tone_runs = list(runs(tone))
    check("tone", bool(tone_runs), f"{len(tone_runs)} tone run(s)")

    if a.expect_seconds is not None and tone_runs:
        # Leading and trailing silence (aplay pads its last period) does not count.
        span = (tone_runs[-1][1] - tone_runs[0][0]) * win
        want, tol = round(a.expect_seconds * rate), round(TIME_TOL_S * rate)
        check("frames", abs(span - want) <= tol, f"signal span {span} (want {want} +/- {tol})")

    glitches = []
    for k, (s, e) in enumerate(tone_runs, 1):
        if e - s < 3:
            check(f"tone run {k}", False, f"only {(e - s) * WINDOW_S * 1000:.0f} ms long")
            continue
        lo, hi = (s + 1) * win, (e - 1) * win  # drop the edge windows
        fl, fr = zero_crossing_hz(left[lo:hi], rate), zero_crossing_hz(right[lo:hi], rate)
        ok = abs(fl - LEFT_HZ) <= LEFT_HZ * FREQ_TOL and abs(fr - RIGHT_HZ) <= RIGHT_HZ * FREQ_TOL
        if not ok or k <= REPORT_MAX:
            check(f"channels run {k}", ok,
                  f"t={s * WINDOW_S:.3f}s len={(e - s) * WINDOW_S:.3f}s L={fl:.2f} Hz R={fr:.2f} Hz"
                  f" ({(fl / LEFT_HZ - 1) * 1e6:+.0f} / {(fr / RIGHT_HZ - 1) * 1e6:+.0f} ppm)")
        idx = sorted(set(jumps(left[lo:hi], LEFT_HZ, rate)) | set(jumps(right[lo:hi], RIGHT_HZ, rate)))
        glitches += [lo + i for i in events(idx, MERGE_S * rate)]
    if len(tone_runs) > REPORT_MAX:
        print(f"     ... {len(tone_runs) - REPORT_MAX} more tone runs, each listed above only if it failed")

    # A gap is the stretch between one tone run and the next, in frames.
    gaps = [(e1 * win, s2 * win) for (_, e1), (s2, _) in zip(tone_runs, tone_runs[1:])]
    secs = [round((g1 - g0) / rate, 3) for g0, g1 in gaps]
    where = [round(g0 / rate, 3) for g0, _ in gaps]
    check("gaps", len(gaps) == a.expect_gaps,
          f"{len(gaps)} gap(s), seconds {secs[:REPORT_MAX]} at t={where[:REPORT_MAX]} (want {a.expect_gaps})")
    check("glitches", len(glitches) == a.expect_glitches,
          f"{len(glitches)} phase jump(s) at t={[round(g / rate, 4) for g in glitches[:REPORT_MAX]]}"
          f" (want {a.expect_glitches})")
    if a.silence is not None:
        match = [g for g, sec in zip(gaps, secs) if abs(sec - a.silence) <= TIME_TOL_S]
        if match:
            g0, g1 = match[0][0] + win, match[0][1] - win  # skip the edge windows
            quiet = dbfs(max((abs(s) for s in pcm[2 * g0 : 2 * g1]), default=0))
            check("silence", quiet < SILENCE_DBFS,
                  f"gap of {a.silence} s found, peak {quiet:.1f} dBFS (want < {SILENCE_DBFS})")
        else:
            check("silence", False, f"no gap of {a.silence} +/- {TIME_TOL_S} s")

    print(f"SUMMARY gaps={len(gaps)} glitches={len(glitches)} runs={len(tone_runs)}")
    print("RESULT", "FAIL " + ",".join(failed) if failed else "PASS")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
