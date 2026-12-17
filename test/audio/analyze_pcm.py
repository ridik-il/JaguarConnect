"""Check a captured WAV against the iPodUSB format and the gen_pcm.py signal.

    python3 -I analyze_pcm.py CAPTURE.wav [--expect-seconds S]
                              [--expect-gaps N] [--silence S]

Checks: 44100 Hz / 2 ch / S16_LE; frames from first tone onset to last
tone end (if --expect-seconds, 10 ms resolution);
no sample at full scale; left 440 Hz and right 1000 Hz in every tone run
(catches swapped or mono channels); exactly N silent gaps between the
first and last tone (dropouts show up as extra gaps); with --silence,
one gap lasts S seconds within 20 ms. Exit status 0 means every check
passed.
"""

import argparse
import math
import sys
import wave
from array import array

RATE, CHANNELS, WIDTH = 44100, 2, 2
LEFT_HZ, RIGHT_HZ = 440.0, 1000.0
WINDOW_S = 0.010
TONE_DBFS = -30.0  # window RMS above this on both channels counts as tone
FREQ_TOL = 0.01
SILENCE_TOL_S = 0.020
SILENCE_DBFS = -50.0  # the designed silence must stay below this peak


def dbfs(x):
    return 20 * math.log10(x / 32768) if x > 0 else -math.inf


def zero_crossing_hz(samples, rate):
    changes = sum((a < 0) != (b < 0) for a, b in zip(samples, samples[1:]))
    return changes / 2 / (len(samples) / rate)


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
    left, right = pcm[0::2], pcm[1::2]

    peak = max((abs(s) for s in pcm), default=0)
    at_fs = sum(1 for s in pcm if s in (32767, -32768))
    check("clipping", at_fs == 0, f"peak {dbfs(peak):.2f} dBFS, {at_fs} samples at full scale")

    win = round(WINDOW_S * rate)
    tone = []
    for i in range(0, n - win + 1, win):
        rms = [math.sqrt(sum(s * s for s in c[i : i + win]) / win) for c in (left, right)]
        tone.append(min(dbfs(r) for r in rms) > TONE_DBFS)

    tone_runs = list(runs(tone))
    check("tone", bool(tone_runs), f"{len(tone_runs)} tone run(s)")
    if a.expect_seconds is not None and tone_runs:
        # Span from first tone onset to last tone end; leading and trailing
        # silence (aplay pads its last period) does not count.
        span = (tone_runs[-1][1] - tone_runs[0][0]) * win
        want, tol = round(a.expect_seconds * rate), round(SILENCE_TOL_S * rate)
        check("frames", abs(span - want) <= tol, f"signal span {span} (want {want} +/- {tol})")
    for k, (s, e) in enumerate(tone_runs, 1):
        if e - s < 3:
            check(f"tone run {k}", False, f"only {(e - s) * WINDOW_S:.3f} s long")
            continue
        lo, hi = (s + 1) * win, (e - 1) * win  # drop the edge windows
        fl, fr = zero_crossing_hz(left[lo:hi], rate), zero_crossing_hz(right[lo:hi], rate)
        ok = abs(fl - LEFT_HZ) <= LEFT_HZ * FREQ_TOL and abs(fr - RIGHT_HZ) <= RIGHT_HZ * FREQ_TOL
        check(f"channels run {k}", ok,
              f"t={s * WINDOW_S:.3f}s L={fl:.1f} Hz R={fr:.1f} Hz (want L={LEFT_HZ:.0f} R={RIGHT_HZ:.0f})")

    # A gap is the stretch between one tone run and the next, in frames.
    gaps = [(e1 * win, s2 * win) for (_, e1), (s2, _) in zip(tone_runs, tone_runs[1:])]
    secs = [round((g1 - g0) / rate, 3) for g0, g1 in gaps]
    check("gaps", len(gaps) == a.expect_gaps, f"{len(gaps)} gap(s) {secs} s (want {a.expect_gaps})")
    if a.silence is not None:
        match = [g for g, sec in zip(gaps, secs) if abs(sec - a.silence) <= SILENCE_TOL_S]
        if match:
            g0, g1 = match[0][0] + win, match[0][1] - win  # skip the edge windows
            quiet = dbfs(max((abs(s) for s in pcm[2 * g0 : 2 * g1]), default=0))
            check("silence", quiet < SILENCE_DBFS,
                  f"gap of {a.silence} s found, peak {quiet:.1f} dBFS (want < {SILENCE_DBFS})")
        else:
            check("silence", False, f"no gap of {a.silence} +/- {SILENCE_TOL_S} s")

    print("RESULT", "FAIL " + ",".join(failed) if failed else "PASS")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
