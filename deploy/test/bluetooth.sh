#!/bin/bash
# Tests for jaguarconnect-pair and jaguarconnect-reconnect with a stub bluetoothctl; no
# Bluetooth, hardware or root needed. They do not show that an iPhone pairs.
# bluetooth-real.sh runs the same scripts against the real BlueZ 5.66 client.
# Usage: deploy/test/bluetooth.sh
set -u
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
pair="$here/../bin/jaguarconnect-pair" reconnect="$here/../bin/jaguarconnect-reconnect"
work="$(mktemp -d)"
trap 'rm -r "$work"' EXIT
mkdir "$work/path"
cp "$here/stub-bluetoothctl" "$work/path/bluetoothctl"
ln -s "$here/stub-cmd" "$work/path/sync"
export PATH="$work/path:$PATH"
fail=0 count=0 n=0

check() { # check DESCRIPTION CONDITION-COMMAND...
    local desc="$1"; shift
    count=$((count + 1))
    if "$@"; then echo "ok   $desc"; else echo "FAIL $desc"; fail=$((fail + 1)); fi
}
reset() { # reset DEVICE-LINE...: new BlueZ state and scratch root. MAC|name|paired|trusted|connected[|input]
    n=$((n + 1))
    export STUB_DIR="$work/$n" JC_TEST_ROOT="$work/$n/root"
    mkdir -p "$JC_TEST_ROOT"/{etc,run,proc,sys/class/udc/x}
    : >"$STUB_DIR/log"
    : >"$STUB_DIR/devices"
    [ $# -eq 0 ] || printf '%s\n' "$@" >"$STUB_DIR/devices"
    uptime 40
    usb "not attached"
}
uptime() { echo "$1.00 1.00" >"$JC_TEST_ROOT/proc/uptime"; }
usb() { echo "$1" >"$JC_TEST_ROOT/sys/class/udc/x/state"; }
incoming() { printf '%s\n' "$@" >"$STUB_DIR/incoming"; }
configure() { mkdir -p "$JC_TEST_ROOT/etc/jaguarconnect"; printf '%s\n' "$@" >"$JC_TEST_ROOT/etc/jaguarconnect/phones"; }
configured_is() { [ "$(grep -v '^#' "$JC_TEST_ROOT/etc/jaguarconnect/phones" 2>/dev/null | paste -sd' ' -)" = "$1" ]; }
run() { "$@" >"$STUB_DIR/out" 2>&1 </dev/null; rc=$?; }
said() { grep -q -- "$1" "$STUB_DIR/out"; }
logged() { grep -qx -- "$1" "$STUB_DIR/log"; }
not() { ! "$@"; }
closed() { [ "$(cat "$STUB_DIR/pairable")$(cat "$STUB_DIR/discoverable")" = offoff ]; }
trusted() { grep -qE "^$1\|.*\|1\|[01]$" "$STUB_DIR/devices"; }
device_is() { grep -qE "^$1\|.*\|1\|$2\|$3(\||$)" "$STUB_DIR/devices"; }   # device_is MAC TRUSTED CONNECTED
connects() { grep -c '^connect ' "$STUB_DIR/log"; }
wait_for() { for _ in $(seq 100); do "$@" 2>/dev/null && return; sleep 0.05; done; return 1; }
a=AA:AA:AA:AA:AA:01 b=AA:AA:AA:AA:AA:02 c=AA:AA:AA:AA:AA:03 k=AA:AA:AA:AA:AA:04

# --- pairing window --------------------------------------------------------------------
reset
for arg in 0 -5 abc 999 181 "" "1;x" 1.5 --lst; do
    run "$pair" "$arg"
    check "pair: '$arg' is refused with usage" test "$rc" -eq 2 -a -n "$(grep Usage -i "$STUB_DIR/out"; grep 'jaguarconnect-pair \[seconds\]' "$STUB_DIR/out")"
done
run "$pair" 60 60
check "pair: a second argument is refused" test "$rc" -eq 2
run "$pair" --remove "1;x"
check "pair: --remove with an invalid address is refused" test "$rc" -eq 2
check "pair: refused arguments never reach the adapter" test ! -s "$STUB_DIR/log"

reset "$b|Old phone|1|0|0"; incoming "$a|My iPhone|1|0|0"
start=$SECONDS
run "$pair" 60
check "pair: succeeds" test "$rc" -eq 0
check "pair: the window closes once a phone has paired" test $((SECONDS - start)) -lt 20
check "pair: window closed" closed
check "pair: agent is NoInputNoOutput" logged "--agent NoInputNoOutput"
check "pair: agent gets no commands on stdin" not grep -q '^stdin:' "$STUB_DIR/log"
check "pair: agent is gone" wait_for logged "agent: terminated"
check "pair: Bluetooth name set" logged "system-alias Jaguar Connect"
check "pair: new phone trusted" trusted "$a"
check "pair: previously paired device not trusted" not trusted "$b"
check "pair: new phone configured" configured_is "$a"
check "pair: phones file is 0600" test "$(stat -c %a "$JC_TEST_ROOT/etc/jaguarconnect/phones")" = 600
check "pair: no temporary file left" test "$(ls "$JC_TEST_ROOT/etc/jaguarconnect")" = phones
check "pair: bonds flushed to disk" logged "sync "
check "pair: audio connection requested after trusting" logged "connect $a"

reset "$b|Old phone|1|1|0"; configure "$b"; incoming "$a|My iPhone|1|0|0"
run "$pair" 60
check "replace: new phone configured" configured_is "$a"
check "replace: old phone no longer trusted" not trusted "$b"

reset; incoming "$a|One|1|0|0" "$b|Two|1|0|0"
run "$pair" 60
check "two phones: fails and says so" test "$rc" -ne 0 -a -n "$(grep 'More than one' "$STUB_DIR/out")"
check "two phones: neither trusted nor configured" not grep -rq "^trust\|$a" "$STUB_DIR/log" "$JC_TEST_ROOT/etc"
check "two phones: window closed" closed

reset "$b|Old phone|1|0|0"
start=$SECONDS
run "$pair" 2
check "no phone: window lasts the requested time" test $((SECONDS - start)) -ge 2
check "no phone: fails and explains re-pairing" test "$rc" -ne 0 -a -n "$(grep -- --remove "$STUB_DIR/out")"
check "no phone: old device still untrusted, nothing configured" not trusted "$b"
check "no phone: window closed" closed

for sig in INT HUP TERM; do
    reset "$b|Old phone|1|0|0"
    # setsid + env: a background job of a script would start with SIGINT ignored.
    setsid env --default-signal=INT "$pair" 60 >"$STUB_DIR/out" 2>&1 &
    pid=$!
    wait_for said "window open"
    kill -"$sig" "$pid"; wait "$pid"; rc=$?
    check "SIG$sig: nonzero exit" test "$rc" -gt 128
    check "SIG$sig: window closed" closed
    check "SIG$sig: nothing trusted" not trusted "$b"
done
reset
setsid "$pair" 60 >"$STUB_DIR/out" 2>&1 &
pid=$!
wait_for said "window open"
kill -KILL "$pid"; wait "$pid" 2>/dev/null
check "SIGKILL: the agent ends with the script" wait_for logged "agent: eof"

reset "$a|My iPhone|1|0|0"
STUB_NO_CONTROLLER=1 run "$pair" 60
check "no adapter: fails before opening" test "$rc" -ne 0 -a ! -e "$STUB_DIR/pairable"

# --- list, select, remove --------------------------------------------------------------
esc=$'\033'
reset "$a|My iPhone|1|1|1" "$b|Evil${esc}[2J|1|0|0"; configure "# mine" "aa:aa:aa:aa:aa:01  # comment" "not-a-mac"
run "$pair" --list
check "list: configured phone with its state" said "$a  My iPhone  \[Paired yes,Trusted yes,Connected yes\]"
check "list: other device shown" said "$b"
check "list: control characters in names are dropped" not said "$esc"
check "list: changes nothing" not grep -qE '^(trust|untrust|remove|connect|pairable)' "$STUB_DIR/log"

reset "$a|My iPhone|1|0|0" "$b|Other|1|1|0"
"$pair" --select <<<2 >/dev/null
check "select: chosen device configured" configured_is "$b"
"$pair" --select <<<1 >/dev/null
check "select: choice can be changed" configured_is "$a"
check "select: only the chosen one is trusted" test "$(trusted "$a" && ! trusted "$b" && echo yes)" = yes
for input in "" 0 3 x "1;x"; do
    "$pair" --select <<<"$input" >/dev/null 2>&1
    check "select: '$input' changes nothing" test $? -ne 0 -a "$(configured_is "$a" && echo yes)" = yes
done

run "$pair" --remove
check "remove: bond deleted, config emptied" test "$rc" -eq 0 -a -z "$(grep "$a" "$STUB_DIR/devices" "$JC_TEST_ROOT/etc/jaguarconnect/phones")"
check "remove: other device kept" grep -q "$b" "$STUB_DIR/devices"
incoming "$a|My iPhone|1|0|0"
run "$pair" 60
check "re-pair after remove works" configured_is "$a"
run "$pair" --remove "${b,,}"
check "remove ADDRESS: other device gone, configured phone kept" test -z "$(grep "$b" "$STUB_DIR/devices")" -a "$(configured_is "$a" && echo yes)" = yes
reset; configure "$a"
run "$pair" --remove
check "remove: works when BlueZ already lost the bond" test "$rc" -eq 0 -a "$(configured_is "" && echo yes)" = yes

# --- switching phones: the app follows whichever phone has the audio ---------------------
select_as() { "$pair" --select <<<"$1" >"$STUB_DIR/out" 2>&1; rc=$?; }   # select_as NUMBER
old_playing() { reset "$a|New|1|0|0" "$b|Old|1|1|1" "$@"; configure "$b"; }
old_playing; select_as 1
check "switch: the old phone is neither connected nor trusted" device_is "$b" 0 0
check "switch: the chosen phone is connected and trusted" test "$rc" -eq 0 -a "$(device_is "$a" 1 1 && said "^Configured phone: New ($a)" && echo yes)" = yes
check "switch: untrusted before disconnected, so it cannot come back with audio" \
    test "$(grep -nE "^(untrust|disconnect) $b" "$STUB_DIR/log" | cut -d: -f2 | cut -d' ' -f1 | paste -sd' ' -)" = "untrust disconnect"

old_playing "$c|Third|1|0|1" "$k|Keyboard|1|0|1|input"; select_as 1
check "switch: another connected phone is disconnected too" device_is "$c" 0 0
check "switch: a keyboard stays connected" test "$rc" -eq 0 -a "$(grep -c "^$k|.*|1|input" "$STUB_DIR/devices")" = 1

old_playing; touch "$STUB_DIR/keep-connected"; select_as 1
check "switch: old phone does not disconnect: no success, and it is named" \
    test "$rc" -ne 0 -a "$(said "$b .*still connected" && not said "^Configured phone" && echo yes)" = yes
old_playing; touch "$STUB_DIR/keep-trusted"; select_as 1
check "switch: old phone stays trusted: no success, and it is named" \
    test "$rc" -ne 0 -a "$(said "$b .*still trusted" && not said "^Configured phone" && echo yes)" = yes
old_playing; touch "$STUB_DIR/absent"; select_as 1
check "switch: chosen phone out of range: no success, says so" \
    test "$rc" -ne 0 -a "$(said "$a .*not connected" && not said "^Configured phone" && echo yes)" = yes
check "switch: and it is configured, the old phone gone" test "$(configured_is "$a" && device_is "$b" 0 0 && echo yes)" = yes

reset "$b|Old|1|1|1"; configure "$b"; incoming "$a|New|1|0|1"
run "$pair" 60
check "pair a new phone while the old one plays: switched" test "$rc" -eq 0 -a "$(device_is "$a" 1 1 && device_is "$b" 0 0 && echo yes)" = yes
reset "$a|Phone|1|1|1"; configure "$a"
run "$pair" --remove
check "remove a connected phone: gone from BlueZ" test "$rc" -eq 0 -a ! -s "$STUB_DIR/devices"
reset "$a|Phone|0|1|1"; configure "$a"; touch "$STUB_DIR/keep-connected"
run "$pair" --remove
check "remove: a phone that stays connected is not reported as removed" test "$rc" -ne 0 -a "$(said "did not remove $a" && configured_is "$a" && echo yes)" = yes

# --- reconnect -------------------------------------------------------------------------
reset "$a|Phone|1|1|0" "$b|Trusted too|1|1|0"; configure "$a"
run "$reconnect"
check "reconnect: connects the configured phone" logged "connect $a"
check "reconnect: leaves other trusted devices alone" not logged "connect $b"
run "$reconnect"
check "reconnect: connected phone is left alone" test "$(connects)" -eq 1

reset "$a|Phone|1|1|0"; configure "garbage" "$a;reboot" "AA:AA:AA:AA:AA"
run "$reconnect"
check "reconnect: invalid lines are ignored" test "$rc" -eq 0 -a "$(connects)" -eq 0

reset "$a|Phone|1|1|0"
run "$reconnect"
check "reconnect: old install gets a hint, no connect" test "$rc" -eq 0 -a "$(connects)" -eq 0 -a -n "$(grep -- --select "$STUB_DIR/out")"
run "$reconnect"
check "reconnect: the hint comes once" test ! -s "$STUB_DIR/out"
reset
run "$reconnect"
check "reconnect: nothing configured is quiet success" test "$rc" -eq 0 -a ! -s "$STUB_DIR/out"

reset "$a|Phone|1|1|0"; configure "$a"; touch "$STUB_DIR/absent"
for t in 40 100 640 670 700 939; do uptime $t; run "$reconnect"; done
check "reconnect: absent phone, 10 minutes of tries, then a pause" test "$(connects)" -eq 3
uptime 941; run "$reconnect"
check "reconnect: then one try every 5 minutes" test "$(connects)" -eq 4
check "reconnect: failure is logged without the full address" said "connect 01 failed: Failed to connect: org.bluez.Error.Failed br-connection-page-timeout"
uptime 960; usb configured; run "$reconnect"; uptime 990; run "$reconnect"
check "reconnect: USB host change (ignition) restarts the fast tries" test "$(connects)" -eq 6

reset "$a|Phone|1|1|0"; configure "$a"
flock "$JC_TEST_ROOT/run/jaguarconnect-bluetooth.lock" "$reconnect"
check "reconnect: does not run beside another run or a pairing window" test ! -s "$STUB_DIR/log"
STUB_NO_CONTROLLER=1 run "$reconnect"
check "reconnect: no adapter yet exits 0" test "$rc" -eq 0

echo "$((count - fail))/$count passed"
[ "$fail" -eq 0 ]
