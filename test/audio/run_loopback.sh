#!/bin/bash
# Tier 2: real-time PCM through snd-aloop standing in for the iPodUSB card.
# The writer goes through plug (with the deployed rate converter when its
# plugin is present) into hw:Loopback,0,0 at 44100/S16_LE/2ch, the
# iPodUSB limits; arecord captures hw:Loopback,1,0 and analyze_pcm.py
# checks the capture. No Bluetooth or USB is involved.
#
# Load the loopback card first (this script never loads modules):
#   sudo modprobe snd-aloop        # afterwards: sudo modprobe -r snd-aloop
#   test/audio/run_loopback.sh [OUTDIR]
#   SUSTAIN_TONE=300 test/audio/run_loopback.sh   # adds a 2x300 s run
#   WRITER_OPTS="--period-time=20000 --buffer-time=320000" sets the
#   sustained writer's ALSA period and buffer (aplay options)
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
out="$(mkdir -p "${1:-$here/out}" && cd "${1:-$here/out}" && pwd)"
py() { python3 -I "$@"; }

if [ ! -e /proc/asound/Loopback ]; then
    echo "SKIP: no Loopback card (sudo modprobe snd-aloop)"
    exit 77
fi
# shellcheck source=SCRIPTDIR/converter.sh
. "$here/converter.sh"

cat > "$out/alsa-loop.conf" <<EOF
$conv_conf
pcm.ipodloop {
    type plug
    slave { pcm "hw:Loopback,0,0"; rate 44100; format S16_LE; channels 2 }
}
EOF
export ALSA_CONFIG_PATH="/usr/share/alsa/alsa.conf:$out/alsa-loop.conf"

# Every source ends with 1 s of silence: snd-aloop corrupts the last
# ~50 ms before a drain (see test/results/audio-realtime.md), and the
# pad keeps that off the signal.
for rate in 44100 48000; do
    py "$here/gen_pcm.py" "$out/src-$rate.wav" --rate "$rate" --tail 1
done
py "$here/gen_pcm.py" "$out/src-long.wav" --rate 48000 --tone 4 --tail 1

fail=0 rec=0 name="" alog=""
# start CASE SECONDS: begin a case and record the loopback in the background.
start() {
    name=$1
    echo "== $name"
    alog=$out/$name-aplay.log
    : > "$alog"
    arecord -D hw:Loopback,1,0 -f S16_LE -r 44100 -c 2 -d "$2" "$out/loop-$name.wav" \
        2> "$out/$name-arecord.log" &
    rec=$!
    sleep 0.3
}
# verify ANALYZER-ARGS...: wait for the capture, count xruns, analyze.
verify() {
    wait "$rec"
    under=$(grep -c 'underrun!!!' "$alog" || true)
    over=$(grep -c 'overrun!!!' "$out/$name-arecord.log" || true)
    echo "xruns: underruns=$under overruns=$over"
    py "$here/analyze_pcm.py" "$out/loop-$name.wav" "$@" | tee "$out/$name-analysis.log" || fail=1
}

for rate in 44100 48000; do
    start "clean-$rate" 7
    aplay -D ipodloop "$out/src-$rate.wav" 2>> "$alog"
    verify --expect-seconds 5 --expect-gaps 1 --silence 1
done

# Underrun: stop the writer for 1 s mid-tone. Its 0.5 s buffer drains,
# ALSA stops the stream and aplay must recover after SIGCONT. Expect one
# extra gap and no phase jump.
start underrun 9
aplay -D ipodloop "$out/src-48000.wav" 2>> "$alog" & w=$!
sleep 1; kill -STOP "$w"; sleep 1; kill -CONT "$w"; wait "$w"
verify --expect-gaps 2 --silence 1

# Overrun: stop the reader for 0.7 s inside a 4 s tone. The capture loses
# frames without silence, so expect exactly one phase jump.
start overrun 11
aplay -D ipodloop "$out/src-long.wav" 2>> "$alog" & w=$!
sleep 1.5; kill -STOP "$rec"; sleep 0.7; kill -CONT "$rec"; wait "$w"
verify --expect-gaps 1 --expect-glitches 1 --silence 1

# Small buffer: about 5 ms of writer buffer. Underruns may or may not
# happen, and a tone run that contains one may fail its frequency check.
# Pass if each gap or jump beyond the designed silence matches a
# reported underrun and the last tone run is clean (the signal recovered).
start small-buffer 7
aplay -D ipodloop --buffer-size=256 --period-size=64 "$out/src-48000.wav" 2>> "$alog"
f=$fail; verify --silence 1; fail=$f
log=$out/$name-analysis.log
read -r gaps glitches < <(sed -n 's/^SUMMARY gaps=\([0-9]*\) glitches=\([0-9]*\).*/\1 \2/p' "$log")
events=$((gaps - 1 + glitches))
if [ "$events" -le "$under" ] && grep '^[A-Z]* channels run' "$log" | tail -1 | grep -q '^PASS' &&
    ! grep -qE '^FAIL (format|clipping|silence)' "$log"; then
    echo "PASS small-buffer: $events defect(s) for $under reported underrun(s), signal recovered"
else
    echo "FAIL small-buffer: $events defect(s) for $under reported underrun(s)"; fail=1
fi

# Service-style restart: kill -9 the writer mid-stream and start a new
# one after 2 s, like Restart=always RestartSec=2 in
# bluealsa-aplay-ipod.service. Expect the kill gap plus the designed one.
start restart 10
aplay -D ipodloop "$out/src-48000.wav" 2>> "$alog" & w=$!
sleep 1; kill -9 "$w"; wait "$w" || true
sleep 2
aplay -D ipodloop "$out/src-48000.wav" 2>> "$alog"
verify --expect-gaps 2 --silence 1

if [ "${SUSTAIN_TONE:-0}" != 0 ]; then
    # Sustained: tone, 1 s silence, tone; RSS and card status every 10 s.
    py "$here/gen_pcm.py" "$out/src-sustained.wav" --rate 48000 --tone "$SUSTAIN_TONE" --tail 1
    start sustained "$((2 * SUSTAIN_TONE + 4))"
    read -ra wopts <<< "${WRITER_OPTS:-}"
    aplay -v -D ipodloop "${wopts[@]}" "$out/src-sustained.wav" 2>> "$alog" & w=$!
    status() { grep -E '^(state|hw_ptr)' "$1" | tr -d ' ' | paste -sd,; }
    while kill -0 "$w" 2> /dev/null; do
        echo "$(date +%s) aplay_rss_kb=$(awk '/VmRSS/ {print $2}' "/proc/$w/status")" \
            "arecord_rss_kb=$(awk '/VmRSS/ {print $2}' "/proc/$rec/status")" \
            "play:$(status /proc/asound/Loopback/pcm0p/sub0/status)" \
            "capture:$(status /proc/asound/Loopback/pcm1c/sub0/status)"
        sleep 10
    done > "$out/sustained-monitor.log" 2> /dev/null
    wait "$w"
    verify --expect-seconds "$((2 * SUSTAIN_TONE + 1))" --expect-gaps 1 --silence 1
    [ "$under" -eq 0 ] && [ "$over" -eq 0 ] || fail=1
fi

[ "$fail" -eq 0 ] && echo "TIER 2 PASS" || echo "TIER 2 FAIL"
exit "$fail"
