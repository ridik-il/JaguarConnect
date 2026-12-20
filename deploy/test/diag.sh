#!/bin/bash
# Tests for jaguarconnect-diag: stage summary, detected problems and masking, on fixture
# trees with stub commands; no hardware or root needed. The fixtures use the log lines of
# the app and the kernel modules, but no real Pi or car produced them.
# Usage: deploy/test/diag.sh
set -u
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
work="$(mktemp -d)"
trap 'rm -r "$work"' EXIT
mkdir "$work/path"
cp "$here/stub-bluetoothctl" "$work/path/bluetoothctl"
for c in vcgencmd dmesg journalctl curl bluealsa-aplay systemctl sleep sync chown; do
    cat >"$work/path/$c" <<'STUB'
#!/bin/bash
# Prints $STUB_DIR/<name>.out; journalctl -k prints kernel.out. sleep copies next/ into the fixture.
# sync reports on stdout whether the archive is complete at that moment; chown its arguments.
name="$(basename "$0")"
case "$name $*" in
    "journalctl -k"*) name=kernel ;;
    "systemctl status"*) exit 0 ;;
    sync*) if tar -tzf "$STUB_DIR"/*.tar.gz | grep -q summary.txt; then echo "synced complete archive"; fi; exit 0 ;;
    chown*) echo "chown $*"; exit 0 ;;
    sleep*) if [ -d "$STUB_DIR/next" ]; then cp -r "$STUB_DIR/next/." "$JC_TEST_ROOT"; fi; exit 0 ;;
esac
cat "$STUB_DIR/$name.out" 2>/dev/null
STUB
    chmod +x "$work/path/$c"
done
export PATH="$work/path:$PATH"
unset SUDO_UID SUDO_GID
fail=0 count=0 n=0

check() { # check DESCRIPTION CONDITION-COMMAND...
    local desc="$1"; shift
    count=$((count + 1))
    if "$@"; then echo "ok   $desc"; else echo "FAIL $desc"; fail=$((fail + 1)); fi
}
app() { printf 'Dec 22 11:15:00 jaguarconnect jaguarconnect[500]: %s\n' "$@" >>"$STUB_DIR/journalctl.out"; }
kernel() { printf 'Dec 22 11:15:00 jaguarconnect kernel: %s\n' "$@" >>"$STUB_DIR/kernel.out"; }
link() { # link HID IAP TITLE [HEADUNIT-FIELDS]: the app's state; without fields, as from an older app
    printf '{"player":{"track":{"title":"%s","artist":"x"},"status":"playing","playerConnected":true,"link":{"deviceExists":true,"deviceOpen":true,"udcState":"configured","hostConnected":true,"configured":true,"hidActive":%s,"iapActive":%s,"audioStreaming":true}%s},"events":[{"message":"track \\"Secret Song\\""}],"headUnit":null}\n' "$3" "$1" "$2" "${4:+,\"headUnit\":{$4}}" >"$STUB_DIR/curl.out"
}
hu() { # hu TEXT-REQUESTS OK FAILED LAST LAST-OK DIGITAL-AUDIO: fields of the current session
    printf '"session":3,"textRequests":%s,"controlsOK":%s,"controlsFailed":%s,"lastControl":"%s","lastControlOK":%s,"digitalAudio":"%s"' "$@"; }
pcm() { # pcm DIR STATE HW_PTR TRIGGER-TIME; hw_ptr proves nothing and is not used
    mkdir -p "$1/proc/asound/iPodUSB/pcm0p/sub0"
    printf 'state: %s\nowner_pid   : 1\ntrigger_time: %s\n-----\nhw_ptr      : %s\n' "$2" "$4" "$3" >"$1/proc/asound/iPodUSB/pcm0p/sub0/status"; }
packets() { # packets DIR SENT MISSED; as in kernel patch 0008, a missed packet is not in SENT
    mkdir -p "$1/sys/module/g_ipod_audio/parameters"
    echo "$2" >"$1/sys/module/g_ipod_audio/parameters/packets_sent"; echo "$3" >"$1/sys/module/g_ipod_audio/parameters/packets_missed"; }
still() { rm -r "$STUB_DIR/next"; }   # nothing moves between the two reads
healthy() { # a new fixture with everything working
    n=$((n + 1))
    export STUB_DIR="$work/$n" JC_TEST_ROOT="$work/$n/root"
    local r="$JC_TEST_ROOT"
    mkdir -p "$r"/{proc,dev,etc/jaguarconnect} "$r"/sys/module/g_ipod_{audio,hid,gadget} "$r/sys/class/udc/3f980000.usb" \
        "$r/proc/asound/iPodUSB/pcm0p/sub0" "$r/var/lib/jaguarconnect/traces"
    echo "95.10 1.0" >"$r/proc/uptime"
    echo g_ipod >"$r/sys/class/udc/3f980000.usb/function"
    echo configured >"$r/sys/class/udc/3f980000.usb/state"
    touch "$r/dev/iap0"
    pcm "$r" RUNNING 1000 120.5; packets "$r" 5000 7
    pcm "$STUB_DIR/next" RUNNING 45100 120.5; packets "$STUB_DIR/next" 6000 7
    echo "rate: 44100 (44100/1)" >"$r/proc/asound/iPodUSB/pcm0p/sub0/hw_params"
    printf '< 07 00 55 07 04 00 20 00 00 00 00 D5 00\n> 01 00 55 04 04 00 21 00 D7 00 00 00 00\n' >"$r/var/lib/jaguarconnect/traces/iap-20261222T101500.000Z.trace"
    echo "AA:AA:AA:AA:AA:08" >"$r/etc/jaguarconnect/phones"
    printf 'AA:AA:AA:AA:AA:07|Li|1|0|0\nAA:AA:AA:AA:AA:08|Ann'"'"'s iPhone|1|1|1\n' >"$STUB_DIR/devices"
    echo "throttled=0x0" >"$STUB_DIR/vcgencmd.out"
    printf 'NRestarts=0\nId=jaguarconnect.service\nActiveState=active\n\nNRestarts=0\nId=bluealsa-aplay-ipod.service\nActiveState=active\n' >"$STUB_DIR/systemctl.out"
    printf "bluealsa:SRV=org.bluealsa,DEV=AA:AA:AA:AA:AA:08,PROFILE=a2dp\n    Ann's iPhone, trusted phone, capture\n    A2DP (SBC): S16_LE 2 channels 44100 Hz\n" >"$STUB_DIR/bluealsa-aplay.out"
    kernel 'ipod-gadget: init' 'g_ipod gadget.0:  = ipod_audio_bind() ' 'g_ipod gadget.0:  = ipod_hid_bind(), deactivs=1 ' \
        'g_ipod gadget.0:  = ipod_audio_set_alt(0,0) ' 'g_ipod gadget.0:  = ipod_audio_set_alt(1,0) ' \
        'g_ipod gadget.0:  = ipod_hid_set_alt() ' 'g_ipod gadget.0: get hid descriptor'
    app 'bluez: following player /org/bluez/hci0/dev_AA_AA_AA_AA_AA_08/player0' 'bluez: track "Secret Song" by "Artist"' \
        'iap: first HID report from the host' 'iap: iAP communication established' \
        'iap: head unit identified (lingoes 0x1d)' 'iap: head unit entered extended mode' 'iap: button next'
    link true true "Secret Song" "$(hu 12 1 0 next true accepted)"
}
diag() { # run it; $s is the summary on stdout, $d the unpacked archive
    s="$("$here/../bin/jaguarconnect-diag" "$STUB_DIR" 2>"$STUB_DIR/err")"
    mkdir "$STUB_DIR/x" && tar -C "$STUB_DIR/x" -xzf "$(tail -n1 <<<"$s")"
    d="$(echo "$STUB_DIR"/x/*)"
}
stage() { grep -qE "^ *$1  $2 .*${3:-}" <<<"$s"; }   # stage NUMBER STATUS [EVIDENCE]
problem() { sed '1,/^Problems:/d' <<<"$s" | grep -qE -- "$1"; }
not() { ! "$@"; }

healthy; diag
check "healthy: no errors on stderr" test ! -s "$STUB_DIR/err"
check "healthy: twelve stages in order" test "$(grep -oE '^ ?[0-9]+  ' <<<"$s" | tr -d ' ' | paste -sd' ' -)" = "1 2 3 4 5 6 7 8 9 10 11 12"
check "healthy: power is UNKNOWN on a Zero" stage 1 UNKNOWN
for i in $(seq 2 12); do check "healthy: stage $i YES" stage "$i" YES; done
check "healthy: iAP evidence is the last head-unit line" stage 8 YES "entered extended mode"
check "healthy: evidence for configuration, codec and rate" test "$(stage 6 YES "configuration 2" && stage 9 YES "SBC.*44100" && stage 10 YES "44100 Hz" && echo yes)" = yes
check "healthy: no failed stage, no problems" test "$(grep -q 'First stage with NO: none' <<<"$s" && problem "none found" && echo yes)" = yes
check "healthy: summary is in the archive" grep -q "Media controls" "$d/summary.txt"
check "archive complete before sync, path printed after it" \
    test "$(tail -n2 <<<"$s")" = "synced complete archive"$'\n'"$(echo "$STUB_DIR"/*.tar.gz)"
a="$(tail -n1 <<<"$s")"
check "archive: readable by its owner only" test "$(stat -c %a "$a")" = 600
check "archive: no owner change without sudo" not grep -q '^chown' <<<"$s"
rm -r "$STUB_DIR/x" "$a"; export SUDO_UID=1234 SUDO_GID=1235; diag; unset SUDO_UID SUDO_GID
check "archive: given to the user who ran sudo, before sync" \
    test "$(tail -n3 <<<"$s")" = "chown 1234:1235 $(echo "$STUB_DIR"/*.tar.gz)"$'\n'"synced complete archive"$'\n'"$(echo "$STUB_DIR"/*.tar.gz)"
a="$("$here/../bin/jaguarconnect-diag" 2>/dev/null | tail -n1)"; rm "$a"
check "archive: by default in /var/tmp, which survives a reboot" test "$(dirname "$a")" = /var/tmp
check "masking: addresses, also in D-Bus paths" test "$(grep -rlE 'AA[:_]AA[:_]AA' "$d" | wc -l)" -eq 0
check "masking: last octet kept" grep -q "XX:XX:XX:XX:XX:08" "$d/bluetoothctl-paired.txt"
check "masking: device names in the paired list" test "$(grep -c '<device>' "$d/bluetoothctl-paired.txt")" -eq 2
check "masking: no long device name anywhere" not grep -rq "Ann's iPhone" "$d"
check "masking: a short name does not mangle other output" grep -q Linux "$d/uname.txt"
check "masking: no track title anywhere" not grep -rq "Secret Song" "$d"
check "masking: phones file not collected" not grep -rql "etc/jaguarconnect/phones" "$d"

healthy
rm -r "$JC_TEST_ROOT/proc/asound/iPodUSB" "$JC_TEST_ROOT/dev/iap0"
: >"$JC_TEST_ROOT/sys/class/udc/3f980000.usb/function"; echo "not attached" >"$JC_TEST_ROOT/sys/class/udc/3f980000.usb/state"
: >"$STUB_DIR/kernel.out"; link false false ""
kernel 'ipod-gadget: init' 'g_ipod gadget.0: no isochronous IN endpoint for ipod_audio' \
    'g_ipod gadget.0: cannot add function ipod_audio: -19' "udc 3f980000.usb: failed to start g_ipod: -19"
diag
check "not bound: stage 3 NO although the modules are loaded" stage 3 NO "not bound"
check "not bound: first failed stage is 3" grep -q "First stage with NO: 3" <<<"$s"
check "not bound: the bind error is named" problem "cannot add function ipod_audio: -19"
check "not bound: later stages NO" test "$(stage 4 NO && stage 5 NO && stage 6 NO && stage 7 NO "no /dev/iap0" && echo yes)" = yes

healthy; rm -r "$JC_TEST_ROOT/proc/asound/iPodUSB"; diag
check "bound without sound card: warns not to use the car" test "$(stage 3 YES && stage 4 NO && problem "Do not connect it to the car" && echo yes)" = yes

for case in "no iPod interface ever selected" "switched away from the iPod configuration"; do
    healthy; link false false "Secret Song"; : >"$STUB_DIR/kernel.out"
    kernel 'ipod-gadget: init' 'g_ipod gadget.0:  = ipod_hid_bind(), deactivs=1 '
    [[ "$case" == no* ]] || kernel 'g_ipod gadget.0:  = ipod_hid_set_alt() ' 'g_ipod gadget.0: get hid descriptor' 'g_ipod gadget.0:  = ipod_hid_disable() '
    diag
    check "configuration 1, $case: stage 6 NO, mass storage" stage 6 NO "configuration 1 \(mass storage\)"
    check "configuration 1, $case: open /dev/iap0 is no evidence" stage 7 NO "no host activity"
    check "configuration 1, $case: named as a problem" problem "mass-storage configuration"
done
healthy; sed -i '1a Dec 22 11:15:00 jaguarconnect kernel: ipod-gadget: swapping usb configuration: ipod is #1' "$STUB_DIR/kernel.out"; diag
check "swap_configs: iPod is configuration 1" stage 6 YES "configuration 1"
healthy; kernel 'ipod-gadget: init' 'ipod-gadget: swapping usb configuration: ipod is #1' 'g_ipod gadget.0:  = ipod_hid_set_alt() '
kernel 'ipod-gadget: init' 'g_ipod gadget.0:  = ipod_hid_set_alt() ' 'g_ipod gadget.0: get hid descriptor'; diag
check "swap_configs removed and gadget restarted: iPod is configuration 2 again" stage 6 YES "configuration 2"
healthy; link false false ""; kernel 'ipod-gadget: init'; diag
check "gadget restarted: selection and HID read before it do not count" test "$(stage 6 NO && stage 7 NO && echo yes)" = yes
healthy; kernel 'ipod-gadget-audio: audio start' 'ipod-gadget-audio: packet request lost: -108' 'ipod-gadget-audio: audio stop'; diag
check "packet requests lost with -108 when the service stops: not a problem" problem "none found"
healthy; : >"$STUB_DIR/kernel.out"; kernel 'something else'; link false false ""; diag
check "kernel log lost: configuration UNKNOWN, not guessed" test "$(stage 6 UNKNOWN && stage 7 UNKNOWN && echo yes)" = yes

healthy; link true false "Secret Song"; : >"$STUB_DIR/journalctl.out"
app 'iap: first HID report from the host' 'iap: dropping malformed packet: bad checksum'; diag
check "no iAP: stage 8 NO, stage 7 still YES" test "$(stage 7 YES && stage 8 NO "established 0 times" && echo yes)" = yes
check "no iAP: named, with the dropped packet" test "$(problem "none holds a valid iAP command" && problem "1 dropped.*bad checksum" && echo yes)" = yes
check "no iAP: controls UNKNOWN" stage 12 UNKNOWN

healthy; sed -i '/get hid descriptor/d' "$STUB_DIR/kernel.out"; link false false ""; diag
check "HID descriptor never read: named" test "$(stage 7 NO && problem "never read the HID report descriptor" && echo yes)" = yes

healthy; app 'iap: auth accessory-certificate accessory-to-ipod: requested' \
    'iap: auth ipod-certificate requested-by-host: unsupported (ACK 0x02)' 'iap: stall after ipod-certificate requested-by-host for 10s' \
    'iap: dropping command 00 EE: unknown cmd' 'iap: protocol iap2-detect requested-by-host: unsupported (ACK 0x04)'; diag
check "auth: request by the head unit named with the stop rule" problem "asked this iPod to authenticate.*stop rule 1.*ipod-certificate requested-by-host"
check "auth: other direction reported as harmless" problem "harmless direction.*accessory-certificate"
check "auth: stall named" problem "stalled: iap: stall after ipod-certificate"
check "iAP2: named with the stop rule" problem "iAP2.*stop rule 2"

healthy; still; rm "$STUB_DIR/bluealsa-aplay.out"; echo "throttled=0x50005" >"$STUB_DIR/vcgencmd.out"
printf 'NRestarts=0\nId=bluealsa.service\nActiveState=active\n\nNRestarts=3\nId=jaguarconnect.service\nActiveState=active\n' >"$STUB_DIR/systemctl.out"
app 'connect 08 failed: Failed to connect: org.bluez.Error.Failed br-connection-page-timeout'
app 'bluealsa-aplay: D: aplay.c:606: An underrun has occurred'; diag
check "no packets: not streaming" stage 10 NO "no packets move"
check "phone connected without audio" stage 9 NO "without audio"
check "under-voltage bit: stage 1 NO and a problem" test "$(stage 1 NO && problem "Possible power problem" && echo yes)" = yes
check "service restarts, failed reconnects, underruns counted" \
    test "$(problem "jaguarconnect.service was restarted 3" && problem "1 failed Bluetooth reconnects" && problem "1 audio underruns" && echo yes)" = yes

player() { # player RESTARTS STATE
    printf 'NRestarts=%s\nId=bluealsa-aplay-ipod.service\nActiveState=%s\n' "$1" "$2" >"$STUB_DIR/systemctl.out"; }
healthy; player 21 active; diag
check "player restarts while streaming: named, as no fault by itself" problem "aplay-ipod.service was restarted 21 times; not a fault by itself"
healthy; still; player 21 active; diag
check "player restarts, car takes no audio: expected, not a problem" \
    test "$(stage 10 NO "no packets move.*restarted 21 times, expected" && problem "none found" && echo yes)" = yes
healthy; still; echo closed >"$JC_TEST_ROOT/proc/asound/iPodUSB/pcm0p/sub0/status"; player 21 activating
kernel 'ipod-gadget-audio: audio start' 'ipod-gadget-audio: audio stop'; diag
check "player between restarts, stream not selected: expected, not a problem" \
    test "$(stage 10 NO "not opened the card.*restarted 21 times, expected" && problem "none found" && echo yes)" = yes
kernel 'ipod-gadget-audio: audio start'; rm -r "$STUB_DIR/x" "$STUB_DIR"/*.tar.gz; diag
check "player between restarts, stream selected: a problem, not called expected" \
    test "$(problem "stream selected, but no audio moves" && ! stage 10 NO "expected" && echo yes)" = yes
healthy; still; kernel 'ipod-gadget-audio: audio start'; diag
check "card open, stream selected, no packets: a problem" problem "stream selected, but no audio moves"
healthy; kernel 'ipod-gadget-audio: audio start'; diag
check "stream selected and audio moves: no problem" test "$(stage 10 YES && problem "none found" && echo yes)" = yes

# False successes of stage 10. Since kernel patch 0004 missed packets move hw_ptr too.
healthy; pcm "$STUB_DIR/next" RUNNING 45100 121.9; diag
check "playback restarted between the reads, card reopened: stage 10 NO" stage 10 NO "playback restarted"
check "  and silence is not claimed while packets flow" not stage 10 NO "silence"
healthy; for d in "$JC_TEST_ROOT" "$STUB_DIR/next"; do echo closed >"$d/proc/asound/iPodUSB/pcm0p/sub0/status"; done; diag
check "card closed while the car reads: stage 10 NO, the player is named" stage 10 NO "player has not opened the card.*the car reads packets"
healthy; pcm "$JC_TEST_ROOT" PREPARED 0 120.5; pcm "$STUB_DIR/next" PREPARED 0 120.5; diag
check "card open but not playing while the car reads: stage 10 NO, silence" test "$(stage 10 NO "PREPARED; the car reads packets, but gets silence" && echo yes)" = yes
healthy; packets "$STUB_DIR/next" 5000 1007; diag
check "only missed packets: stage 10 NO, the car does not read" stage 10 NO "the car has selected the stream but is not reading it"
check "only missed packets: named as a problem" problem "stream selected, but no audio moves"
healthy; packets "$STUB_DIR/next" 6000 10; diag
check "a few missed packets: stage 10 YES, with the count" stage 10 YES "1000 packets read, 3 missed"
healthy; packets "$STUB_DIR/next" 5400 607; diag
check "more packets missed than read: stage 10 still YES, with both counts" stage 10 YES "400 packets read, 600 missed"
healthy; rm -r "$JC_TEST_ROOT/sys/module/g_ipod_audio/parameters" "$STUB_DIR/next/sys"; diag
check "older module without packet counts: stage 10 UNKNOWN" stage 10 UNKNOWN "no packet counts"
for v in none requested refused; do
    healthy; still; link true true "Secret Song" "$(hu 12 1 0 next true $v)"; diag
    check "digital audio $v: shown in stage 10" stage 10 NO "digital audio negotiation: $v"
done
healthy; still; link true true "Secret Song"; diag
check "older app: negotiation unknown in stage 10" stage 10 NO "digital audio negotiation: unknown"

# False successes of stages 11 and 12: only the current session counts.
healthy; link true true "Secret Song" "$(hu 0 0 0 "" false none)"; diag
check "new session, requests only in the trace of the earlier one: stage 11 NO" stage 11 NO "has not asked for it"
check "new session, command only in the earlier one: stage 12 UNKNOWN" stage 12 UNKNOWN "no command seen in this session"
healthy; app 'iap: button next: no Bluetooth media player'; link true true "Secret Song" "$(hu 12 1 1 next false accepted)"; diag
check "command failed after one that worked: stage 12 NO, with the reason" stage 12 NO "next failed.*no Bluetooth media player"
healthy; link true true "Secret Song" "$(hu 12 1 1 next true accepted)"; diag
check "command worked after one that failed: stage 12 YES" stage 12 YES "last: next"
healthy; link true false "Secret Song" "$(hu 12 1 0 next true accepted)"; diag
check "session ended: stage 11 NO, stage 12 UNKNOWN" test "$(stage 11 NO "no iAP session now" && stage 12 UNKNOWN "no iAP session now" && echo yes)" = yes
healthy; link true true "Secret Song"; diag
check "older app without session counts: stages 11 and 12 UNKNOWN" test "$(stage 11 UNKNOWN "older" && stage 12 UNKNOWN "older" && echo yes)" = yes
healthy; link true true "Secret Song" '"digitalAudio":"accepted","lastControlOK":false,"lastControl":"pause","controlsFailed":2,"controlsOK":0,"textRequests":4,"session":9'; diag
check "fields in another order: read all the same" test "$(stage 10 YES "accepted" && stage 11 YES " 4 times" && stage 12 NO "pause failed" && echo yes)" = yes
healthy; link true true "Secret Song" "$(hu 12 1 0 next true accepted)"; sed -i 's/"headUnit":null/"headUnit":{"title":"x","textRequests":0}/; s/^{"player":\(.*\),"events":\(.*\),"headUnit":\(.*\)}$/{"headUnit":\3,"events":\2,"player":\1}/' "$STUB_DIR/curl.out"; diag
check "the simulator's own headUnit object is not mistaken for the session" stage 11 YES " 12 times"
healthy; app 'iap: device open' 'iap: trace: open /var/lib/jaguarconnect/traces/iap-x.trace: no space left on device'; diag
check "trace not recorded: error named" problem "could not record a trace.*no space left"
healthy; app 'iap: Simple Remote ContextButtonStatus ignored' 'iap: play control 0x0b not implemented'
app 'iap: Simple Remote AccessibilityEvent ignored'; diag
check "ignored Simple Remote commands counted as unsupported" problem "3 unsupported commands; last: iap: Simple Remote AccessibilityEvent ignored"

healthy; rm -r "$JC_TEST_ROOT"/sys/module/g_ipod_* "$JC_TEST_ROOT/proc/asound/iPodUSB"; : >"$JC_TEST_ROOT/sys/class/udc/3f980000.usb/function"
echo 'Dec 22 11:15:00 jaguarconnect sh[600]: the iPod gadget did not bind to the USB controller: see journalctl -k' >>"$STUB_DIR/journalctl.out"; diag
check "gadget service failed: stage 3 gives its message" stage 3 NO "retries every 30 s: the iPod gadget did not bind"
healthy; echo 'Dec 22 11:14:00 jaguarconnect sh[600]: the iPod gadget did not bind to the USB controller: see journalctl -k' >>"$STUB_DIR/journalctl.out"; diag
check "gadget bound after a retry: stage 3 YES" stage 3 YES "loaded and bound"

healthy; echo "not attached" >"$JC_TEST_ROOT/sys/class/udc/3f980000.usb/state"; diag
check "no host: stage 5 NO, cable or socket" stage 5 NO "charge-only"
healthy; echo "not attached" >"$JC_TEST_ROOT/sys/class/udc/3f980000.usb/state"
printf 'NRestarts=9\nId=jaguarconnect.service\nActiveState=activating\n\nNRestarts=0\nId=bluealsa.service\nActiveState=active\n' >"$STUB_DIR/systemctl.out"; diag
check "app not running: stage 5 names it as the reason" stage 5 NO "jaguarconnect.service is not running"

healthy; rm "$STUB_DIR/curl.out"; diag
check "app not answering: stages 8, 11 and 12 UNKNOWN" test "$(stage 8 UNKNOWN "established 1 times" && stage 11 UNKNOWN && stage 12 UNKNOWN && echo yes)" = yes

echo "$((count - fail))/$count passed"
[ "$fail" -eq 0 ]
