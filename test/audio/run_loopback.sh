#!/bin/bash
# Tier 2: real-time PCM through snd-aloop standing in for the iPodUSB card.
# The writer goes through plug into hw:Loopback,0,0 at 44100/S16_LE/2ch
# (the iPodUSB limits); arecord captures hw:Loopback,1,0 and the analyzer
# checks the capture. Cases: clean pass, writer stalled long enough to
# underrun (SIGSTOP/SIGCONT), and writer killed and restarted.
# This script does not load modules. Load the loopback card first:
#   sudo modprobe snd-aloop      (remove afterwards: sudo modprobe -r snd-aloop)
#   test/audio/run_loopback.sh [OUTDIR]
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
out="$(mkdir -p "${1:-$here/out}" && cd "${1:-$here/out}" && pwd)"
py() { python3 -I "$@"; }

if [ ! -e /proc/asound/Loopback ]; then
    echo "SKIP: no Loopback card (sudo modprobe snd-aloop)"
    exit 77
fi

cat > "$out/alsa-loop.conf" <<'EOF'
pcm.ipodloop {
    type plug
    slave { pcm "hw:Loopback,0,0"; rate 44100; format S16_LE; channels 2 }
}
EOF
export ALSA_CONFIG_PATH="/usr/share/alsa/alsa.conf:$out/alsa-loop.conf"
py "$here/gen_pcm.py" "$out/src-48000.wav" --rate 48000

fail=0 rec=0
# capture NAME SECONDS: record the loopback in the background.
capture() {
    echo "== $1"
    arecord -q -D hw:Loopback,1,0 -f S16_LE -r 44100 -c 2 -d "$2" "$out/loop-$1.wav" &
    rec=$!
    sleep 0.3
}
# verify NAME GAPS: wait for the capture to end, then analyze it.
verify() {
    wait "$rec"
    py "$here/analyze_pcm.py" "$out/loop-$1.wav" --expect-gaps "$2" --silence 1 || fail=1
}

capture clean 7
aplay -q -D ipodloop "$out/src-48000.wav"
verify clean 1

# Stop the writer for 1 s mid-tone: the buffer drains, ALSA reports an
# underrun and aplay must recover by itself after SIGCONT.
capture xrun 9
aplay -D ipodloop "$out/src-48000.wav" 2> "$out/xrun-aplay.log" &
w=$!
sleep 1; kill -STOP "$w"; sleep 1; kill -CONT "$w"
wait "$w"
grep -i underrun "$out/xrun-aplay.log" || echo "note: aplay reported no underrun"
verify xrun 2

# The writer disappears (as bluealsa-aplay does when the phone
# disconnects), then a new writer opens the same device.
capture restart 9
aplay -q -D ipodloop "$out/src-48000.wav" &
w=$!
sleep 1; kill "$w"; wait "$w" || true
sleep 1
aplay -q -D ipodloop "$out/src-48000.wav"
verify restart 2

[ "$fail" -eq 0 ] && echo "TIER 2 PASS" || echo "TIER 2 FAIL"
exit "$fail"
