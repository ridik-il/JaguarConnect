#!/bin/bash
# Tier 1: synthetic PCM through an ALSA plug conversion to the iPodUSB
# format (44100 Hz, S16_LE, 2 ch), written to a file instead of a card.
# Needs only alsa-utils and python3; no sound card, no root.
#   test/audio/run_offline.sh [OUTDIR]     (default test/audio/out)
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
out="$(mkdir -p "${1:-$here/out}" && cd "${1:-$here/out}" && pwd)"
py() { python3 -I "$@"; }

# Use the deployed converter when its plugin is installed. Without the
# plugin, the deployed asound.conf makes 48 kHz playback fail outright,
# so fall back to ALSA's built-in linear converter and say so.
shopt -s nullglob
plugin=(/usr/lib/*/alsa-lib/libasound_module_rate_speexrate.so)
if [ "${#plugin[@]}" -gt 0 ]; then
    conv_conf="$(cat "$here/../../deploy/etc/asound.conf")"
    echo "converter: deployed asound.conf (speexrate_medium)"
else
    conv_conf='defaults.pcm.rate_converter "linear"'
    echo "converter: linear (speexrate plugin not installed here)"
fi

# The plug slave mirrors what ipod_audio.c accepts; the file plugin
# records exactly what would reach the card. "null" discards the audio.
cat > "$out/alsa-test.conf" <<EOF
$conv_conf
pcm.ipodsim {
    type plug
    slave { pcm "capfile"; rate 44100; format S16_LE; channels 2 }
}
pcm.capfile {
    type file
    slave.pcm "null"
    file "$out/captured.wav"
    format "wav"
}
EOF

fail=0
for rate in 44100 48000; do
    echo "== $rate Hz source -> plug -> 44100 Hz"
    py "$here/gen_pcm.py" "$out/src-$rate.wav" --rate "$rate"
    rm -f "$out/captured.wav"  # the file plugin will not overwrite it
    ALSA_CONFIG_PATH="/usr/share/alsa/alsa.conf:$out/alsa-test.conf" \
        aplay -q -D ipodsim "$out/src-$rate.wav"
    mv "$out/captured.wav" "$out/conv-$rate.wav"
    py "$here/analyze_pcm.py" "$out/conv-$rate.wav" \
        --expect-seconds 5 --expect-gaps 1 --silence 1 || fail=1
done

# The analyzer must reject broken input, or a green run means nothing.
echo "== analyzer self-check (each case must FAIL)"
expect_fail() {
    if py "$here/analyze_pcm.py" "$@" --expect-gaps 1 --silence 1 > "$out/neg.log"; then
        echo "BAD: analyzer accepted $1"; fail=1
    else
        echo "ok: rejected $(basename "$1"): $(grep '^RESULT' "$out/neg.log")"
    fi
}
for f in swap clip gap; do
    py "$here/gen_pcm.py" "$out/fault-$f.wav" --fault "$f"
    expect_fail "$out/fault-$f.wav"
done
expect_fail "$out/src-48000.wav"  # unconverted: wrong rate

[ "$fail" -eq 0 ] && echo "TIER 1 PASS" || echo "TIER 1 FAIL"
exit "$fail"
