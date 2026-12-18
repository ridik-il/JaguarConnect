"""Write a synthetic stereo test WAV: tone, silence, tone.

Left is 440 Hz and right is 1000 Hz at -6 dBFS, so a swapped or mono
path is visible to analyze_pcm.py.

    python3 -I gen_pcm.py OUT.wav [--rate 48000] [--tone 2] [--silence 1]
                          [--tail 0] [--fault swap|clip|gap|drop|dup]

--fault writes a deliberately broken file for the analyzer's own tests.
"""

import argparse
import math
import wave
from array import array

LEFT_HZ = 440.0
RIGHT_HZ = 1000.0
AMPLITUDE = 0.5  # -6 dBFS


def tone(rate, seconds, left_hz, right_hz, amplitude):
    out = array("h")
    for i in range(round(rate * seconds)):
        t = i / rate
        for hz in (left_hz, right_hz):
            v = amplitude * math.sin(2 * math.pi * hz * t)
            out.append(max(-32768, min(32767, round(v * 32767))))
    return out


def main():
    p = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    p.add_argument("out")
    p.add_argument("--rate", type=int, default=44100)
    p.add_argument("--tone", type=float, default=2.0, help="seconds per tone block")
    p.add_argument("--silence", type=float, default=1.0, help="seconds of silence")
    p.add_argument("--tail", type=float, default=0.0,
                   help="seconds of trailing silence, to keep drain effects off the signal")
    p.add_argument("--fault", choices=["swap", "clip", "gap", "drop", "dup"])
    a = p.parse_args()

    left, right, amp = LEFT_HZ, RIGHT_HZ, AMPLITUDE
    if a.fault == "swap":
        left, right = right, left
    if a.fault == "clip":
        amp = 1.2

    block = tone(a.rate, a.tone, left, right, amp)
    # Faults sit in the middle of the first tone block: 5 ms of zeros
    # (gap), 1 ms removed (drop) or 1 ms played twice (dup).
    mid, ms = len(block) // 4 * 2, round(a.rate * 0.001) * 2  # frame-aligned
    if a.fault == "gap":
        block[mid : mid + 5 * ms] = array("h", [0] * (5 * ms))
    if a.fault == "drop":
        del block[mid : mid + ms]
    if a.fault == "dup":
        block[mid:mid] = block[mid : mid + ms]
    silence = array("h", [0] * (round(a.rate * a.silence) * 2))
    pcm = block + silence + tone(a.rate, a.tone, left, right, amp)
    pcm += array("h", [0] * (round(a.rate * a.tail) * 2))

    with wave.open(a.out, "wb") as w:
        w.setnchannels(2)
        w.setsampwidth(2)
        w.setframerate(a.rate)
        w.writeframes(pcm.tobytes())


if __name__ == "__main__":
    main()
