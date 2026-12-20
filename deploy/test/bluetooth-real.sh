#!/bin/bash
# Run jaguarconnect-pair and jaguarconnect-reconnect with the real BlueZ 5.66 bluetoothctl
# (Debian Bookworm container) against fakebluez.py on a private D-Bus. This checks the
# client's real output, exit codes and agent prompts; there is no radio and no iPhone.
# Needs Docker, and network access for the first build. Usage: deploy/test/bluetooth-real.sh
set -euo pipefail
deploy="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
if [ "${1:-}" != --inside ]; then
    docker build -q -t jaguarconnect-bluez-test - >/dev/null <<'DOCKERFILE'
FROM debian:bookworm@sha256:1d04200c2ece1d4d75a2a6f8e11ebce7d86a2ae28b34bb2c9cbb3ee9f4953e75
RUN apt-get update -qq && apt-get install -y -qq --no-install-recommends bluez dbus python3-dbus python3-gi >/dev/null
DOCKERFILE
    exec docker run --rm --network none -v "$deploy:/deploy:ro" jaguarconnect-bluez-test \
        timeout 300 /deploy/test/bluetooth-real.sh --inside
fi

set +e
bluetoothctl --version
pair="$deploy/bin/jaguarconnect-pair" reconnect="$deploy/bin/jaguarconnect-reconnect"
a=AA:AA:AA:AA:AA:01 b=AA:AA:AA:AA:AA:02 k=AA:AA:AA:AA:AA:04
fail=0
check() { # check DESCRIPTION CONDITION-COMMAND...
    local desc="$1"; shift
    if "$@"; then echo "ok   $desc"; else echo "FAIL $desc"; fail=$((fail + 1)); fi
}
wait_for() { for _ in $(seq 200); do "$@" 2>/dev/null && return; sleep 0.05; done; return 1; }
start() { # start DEVICE-LINE...: fresh bus and fake BlueZ
    S="$(mktemp -d)"
    export JC_TEST_ROOT="$S/root" DBUS_SYSTEM_BUS_ADDRESS="unix:path=$S/bus"
    mkdir -p "$JC_TEST_ROOT"/{etc,run,proc}
    echo "40.00 1.00" >"$JC_TEST_ROOT/proc/uptime"
    printf '%s\n' "$@" | grep . >"$S/devices"
    cat >"$S/bus.conf" <<X
<busconfig><type>system</type><listen>unix:path=$S/bus</listen><auth>EXTERNAL</auth>
<policy context="default"><allow send_destination="*" eavesdrop="true"/><allow eavesdrop="true"/><allow own="*"/><allow user="*"/></policy></busconfig>
X
    dbus-daemon --config-file="$S/bus.conf" --nofork &
    wait_for test -S "$S/bus"
    python3 "$deploy/test/fakebluez.py" "$S" &
    wait_for event ready || { echo "FAIL the fake BlueZ did not start"; exit 1; }
}
event() { grep -qx -- "$1" "$S/events"; }
no_event() { ! grep -q -- "$1" "$S/events"; }
closed() { [ "$(grep '^Pairable=' "$S/events" | tail -n1)$(grep '^Discoverable=' "$S/events" | tail -n1)" = "Pairable=0Discoverable=0" ]; }
configured_is() { [ "$(grep -v '^#' "$JC_TEST_ROOT/etc/jaguarconnect/phones" 2>/dev/null)" = "$1" ]; }
open_window() { setsid env --default-signal=INT "$pair" "$1" >"$S/out" 2>&1 & pid=$!; wait_for event Discoverable=1; }

start "$b|Old|1|0"
open_window 60
echo "pair $a My iPhone" >"$S/cmd"
wait "$pid"
check "pair: succeeds and configures the new phone" test $? -eq 0 -a "$(configured_is $a && echo yes)" = yes
check "pair: window closed, agent gone" closed
check "pair: agent was registered as NoInputNoOutput" event "agent NoInputNoOutput"
check "pair: agent unregistered" wait_for event "agent gone"
check "pair: Bluetooth name set" event "Alias=Jaguar Connect"
check "pair: only the new phone trusted" test "$(grep -c '^Trusted=1' "$S/events")" -eq 1
check "pair: connection requested" event "connect $a"
"$pair" --list >"$S/out" 2>&1
check "list: shows the phone and its state" grep -q "$a  My iPhone  \[Paired yes,Trusted yes,Connected yes\]" "$S/out"
check "list: shows the other device" grep -q "$b  Old  \[Paired yes,Trusted no,Connected no\]" "$S/out"
"$pair" --remove >/dev/null 2>&1
check "remove: bond removed, config emptied" test "$(event "removed $a" && configured_is "" && echo yes)" = yes
"$pair" --select <<<1 >/dev/null 2>&1
check "select: configures the remaining device" configured_is "$b"

start "$b|Old|1|0"
open_window 4
# The agent prompt must not stop the window from closing (it swallowed piped commands before).
echo "auth $b" >"$S/cmd"
wait "$pid"
check "prompt during the window: window still closes" closed
check "prompt during the window: no service authorized" no_event "auth ok"

for sig in INT HUP TERM; do
    start
    open_window 60
    kill -"$sig" "$pid"; wait "$pid"
    check "SIG$sig: window closed" closed
    check "SIG$sig: agent gone" wait_for event "agent gone"
done
start
open_window 60
kill -KILL "$pid"; wait "$pid" 2>/dev/null
check "SIGKILL: agent gone, so nothing can pair" wait_for event "agent gone"
echo "pair $a My iPhone" >"$S/cmd"
check "SIGKILL: later pairing refused" wait_for event "pair $a refused"

start "$a|My iPhone|1|1" "$b|Old|1|1"
"$reconnect" </dev/null >"$S/out"
check "reconnect: old install gets the hint only" test "$(grep -q -- --select "$S/out" && no_event "^connect" && echo yes)" = yes
mkdir -p "$JC_TEST_ROOT/etc/jaguarconnect"; echo "$a" >"$JC_TEST_ROOT/etc/jaguarconnect/phones"
"$reconnect" </dev/null >"$S/out"
check "reconnect: connects the configured phone only" test "$(event "connect $a" && no_event "connect $b" && echo yes)" = yes
"$reconnect" </dev/null
check "reconnect: leaves a connected phone alone" test "$(grep -c '^connect' "$S/events")" -eq 1

state() { bluetoothctl info "$1" | sed -nE 's/^[[:space:]]*(Trusted|Connected): /\1 /p' | paste -sd, -; }
old_playing() { # the old phone b is configured and connected, and so is a keyboard
    start "$a|New|1|0" "$b|Old|1|1|1" "$k|Keyboard|1|0|1|input"
    mkdir -p "$JC_TEST_ROOT/etc/jaguarconnect"; echo "$b" >"$JC_TEST_ROOT/etc/jaguarconnect/phones"
}
old_playing
"$pair" --select <<<1 >"$S/out" 2>&1
check "switch: succeeds, and the new phone is connected and trusted" test $? -eq 0 -a "$(state $a)" = "Trusted yes,Connected yes"
check "switch: the old phone is neither" test "$(state $b)" = "Trusted no,Connected no"
check "switch: the keyboard stays connected" test "$(state $k)" = "Trusted no,Connected yes"
old_playing
echo "keep $b" >"$S/cmd"; wait_for event "keep $b"
"$pair" --select <<<1 >"$S/out" 2>&1
check "switch: the old phone stays connected: fails and names it" test $? -ne 0 -a "$(grep -c "$b is still connected" "$S/out")" = 1
start "$b|Old|1|1|1"
mkdir -p "$JC_TEST_ROOT/etc/jaguarconnect"; echo "$b" >"$JC_TEST_ROOT/etc/jaguarconnect/phones"
open_window 60
echo "pair $a New" >"$S/cmd"
wait "$pid"
check "pair a new phone while the old one is connected: switched" \
    test $? -eq 0 -a "$(state $a) $(state $b)" = "Trusted yes,Connected yes Trusted no,Connected no"

[ "$fail" -eq 0 ] && echo "all passed"
