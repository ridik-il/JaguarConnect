#!/bin/bash
# Shell tests for jaguarconnect-pair, jaguarconnect-reconnect and install.sh dry-runs.
# Uses a stub bluetoothctl on PATH; no Bluetooth hardware needed. Usage: deploy/test/run.sh
set -u
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
bin="$here/../bin"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir "$work/path"
cp "$here/stub-bluetoothctl" "$work/path/bluetoothctl"
chmod +x "$work/path/bluetoothctl"
export PATH="$work/path:$PATH" STUB_DIR="$work"
fail=0 count=0

check() { # check DESCRIPTION CONDITION-COMMAND...
    local desc="$1"; shift
    count=$((count + 1))
    if "$@"; then echo "ok   $desc"; else echo "FAIL $desc"; fail=$((fail + 1)); fi
}
reset() { : >"$work/log"; printf '%s\n' "$@" >"$work/devices"; unset STUB_NO_CONTROLLER; }
logged() { grep -qx -- "$1" "$work/log"; }
not_logged() { ! grep -qx -- "$1" "$work/log"; }
line_of() { grep -n -x -- "$1" "$work/log" | head -n1 | cut -d: -f1; }

# MAC|name|paired|trusted|connected
reset "AA:AA:AA:AA:AA:01|Phone|1|1|0"
"$bin/jaguarconnect-reconnect"
check "reconnect: paired+trusted phone gets connect" logged "connect AA:AA:AA:AA:AA:01"

reset "AA:AA:AA:AA:AA:01|Phone|1|1|1"
"$bin/jaguarconnect-reconnect"
check "reconnect: already connected phone is left alone" not_logged "connect AA:AA:AA:AA:AA:01"

reset "AA:AA:AA:AA:AA:02|Stranger|1|0|0"
"$bin/jaguarconnect-reconnect"
check "reconnect: untrusted device is ignored" not_logged "connect AA:AA:AA:AA:AA:02"

reset "AA:AA:AA:AA:AA:01|Phone|1|1|0"
STUB_NO_CONTROLLER=1 "$bin/jaguarconnect-reconnect"
check "reconnect: no controller yet exits 0" test $? -eq 0
check "reconnect: no controller yet sends no connect" not_logged "connect default"

reset "AA:AA:AA:AA:AA:03|New phone|1|0|0"
start=$SECONDS
"$bin/jaguarconnect-pair" 2 >/dev/null
check "pair: window lasts the requested time" test $((SECONDS - start)) -ge 2
check "pair: agent registered with NoInputNoOutput" logged "--agent NoInputNoOutput"
open=$(line_of "stdin: discoverable on"); close=$(line_of "stdin: discoverable off")
check "pair: discoverable on, then off" test -n "$open" -a -n "$close" -a "$open" -lt "$close"
open=$(line_of "stdin: pairable on"); close=$(line_of "stdin: pairable off")
check "pair: pairable on, then off" test -n "$open" -a -n "$close" -a "$open" -lt "$close"
check "pair: newly paired device is trusted after the window" logged "trust AA:AA:AA:AA:AA:03"

reset "AA:AA:AA:AA:AA:03|New phone|1|0|0"
STUB_NO_CONTROLLER=1 "$bin/jaguarconnect-pair" 1 >/dev/null 2>&1
check "pair: no controller fails" test $? -ne 0
check "pair: no controller trusts nothing" not_logged "trust AA:AA:AA:AA:AA:03"

# install.sh dry-runs: print steps, change nothing.
for opt in "" --rollback --uninstall; do
    out="$("$here/../install.sh" --dry-run $opt 2>/dev/null)"
    check "install.sh --dry-run $opt prints steps" test -n "$out"
done
out="$("$here/../install.sh" --dry-run 2>/dev/null)"
check "install.sh sets PairableTimeout 180" grep -q "PairableTimeout)\[\[:space:\]\]\*=.*= 180" <<<"$out"
check "install.sh sets DiscoverableTimeout 180" grep -q "DiscoverableTimeout)\[\[:space:\]\]\*=.*= 180" <<<"$out"

echo "$((count - fail))/$count passed"
[ "$fail" -eq 0 ]
