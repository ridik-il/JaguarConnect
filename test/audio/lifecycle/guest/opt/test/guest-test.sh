#!/bin/bash
# Runs in the guest, as root, after boot. Each scenario interrupts the audio path and then
# asks one question: does the car receive non-silent audio again without help?
set -u
say() { echo "$*"; }
fail=0
player=bluealsa-aplay-ipod.service
P=/sys/module/dummy_hcd/parameters
car() { /opt/test/car.py "$@"; }
phone() { busctl --quiet call org.bluealsa /test test.Phone "$@"; }
connect() { phone Connect su "$1" "$2"; }

# heard: at least half of the audio due in 0.5 s reached the USB endpoint and is not silence.
heard() {
    local a b
    a=$(<$P/iso_signal); sleep 0.5; b=$(<$P/iso_signal)
    [ $((b - a)) -ge 44100 ]
}
silent() { ! heard; }
# within SECONDS CMD...: CMD succeeds before the deadline. Sets took (ms).
within() {
    local limit=$1 t0; shift
    t0=$(date +%s%3N)
    until "$@"; do
        took=$(($(date +%s%3N) - t0))
        [ "$took" -lt $((limit * 1000)) ] || return 1
        sleep 0.1
    done
    took=$(($(date +%s%3N) - t0))
}
result() { # result PASS|FAIL NAME [DETAIL]
    [ "$1" = PASS ] || { fail=1; journalctl -b --no-pager -o short-monotonic -n 25 -u $player -u bluealsa -u jaguarconnect-gadget -u jaguarconnect | sed 's/^/    | /'; }
    say "$1 $2${3:+: $3}"
}
check() { local n=$1; shift; if "$@"; then result PASS "$n"; else result FAIL "$n"; fi; }
recovers() { # recovers NAME [SECONDS]: audio is back within the limit
    if within "${2:-10}" heard; then result PASS "$1" "audio after $took ms"
    else result FAIL "$1" "still silent after ${2:-10} s, player $(systemctl is-active $player)"; player_threads; reset; fi
}
# player_threads: where each player thread waits (a deadlock shows futex waits only).
player_threads() {
    local t; for t in "/proc/$(pgrep -xo bluealsa-aplay)"/task/*; do say "    | player thread $(<"$t/comm"): $(<"$t/wchan") $(awk '{print $3}' "$t/stat")"; done
}
# reset: put a failed scenario's leftovers right, so that the next one starts clean.
reset() {
    car plug; systemctl start bluealsa jaguarconnect-gadget jaguarconnect; systemctl restart $player
    phone Disconnect s a; connect a "$rate"; car stream
    within 15 heard || say "    | reset did not restore audio"
}
inactive() { ! systemctl -q is-active "$1"; }
one_player() { [ "$(pgrep -xc bluealsa-aplay)" = 1 ]; }
logged() { [ "$(journalctl -b -o cat -u $player | grep -c "$1")" -gt "$2" ]; }
count() { journalctl -b -o cat -u $player | grep -c "$1"; }
main_is_player() { [ "$(cat "/proc/$(systemctl show -P MainPID $player)/comm")" = bluealsa-aplay ]; }
nothing_left() { ! pgrep -x bluealsa-aplay >/dev/null && [ ! -s "/sys/fs/cgroup/system.slice/$player/cgroup.procs" ]; }
# underrun: stop the player until its 320 ms buffer has drained, then let it go on.
underrun() { local p; p=$(pgrep -xo bluealsa-aplay); kill -STOP "$p"; sleep 0.6; kill -CONT "$p"; }
# first_sound: ms until the car has received 100 ms of audio that is not silence.
first_sound() {
    local t0 a; t0=$(date +%s%3N); a=$(<$P/iso_signal)
    until [ $(($(<$P/iso_signal) - a)) -ge 17640 ]; do
        [ $(($(date +%s%3N) - t0)) -lt 15000 ] || { echo 15000; return; }; sleep 0.02
    done
    echo $(($(date +%s%3N) - t0))
}
# buffered: ms of audio still coming out after the phone pauses, i.e. how late the sound is.
buffered() {
    local t0 a b; t0=$(date +%s%3N); phone Play sb a false; a=$(<$P/iso_signal)
    while sleep 0.1; b=$(<$P/iso_signal); [ "$b" != "$a" ]; do a=$b; done
    echo $(($(date +%s%3N) - t0 - 100)); phone Play sb a true
}
card_gone() { [ ! -e /proc/asound/iPodUSB ]; }
stall_rss() { awk '/VmRSS/ {print $2}' "/proc/$(pgrep -xo bluealsa-aplay)/status" 2>/dev/null; }

say "guest: $(uname -r), systemd $(systemctl --version | awk 'NR==1{print $2}'), $(dpkg-query -W -f='${Package} ${Version}, ' bluez bluez-alsa-utils libasound2 libasound2-plugins)"

check "boot: player active" within 120 systemctl -q is-active $player
check "boot: card is iPodUSB" test -e /proc/asound/iPodUSB
check "boot: one player process" one_player
check "boot: stock bluealsa-aplay.service not running" inactive bluealsa-aplay.service
# The unit restarts the player on one log line of bluealsa-aplay. Take the text from the unit,
# so that this fails if either side changes. The control at the end shows what that would mean.
marker=$(sed -n 's|^ExecStart=.*"/\([^/]*\)/Q".*|\1|p' /etc/systemd/system/$player)
marker_known() { [ -n "$marker" ] && grep -qF "$marker" /usr/bin/bluealsa-aplay; }
check "the log text that the unit waits for is in the player: '$marker'" marker_known
check "one jaguarconnect user, no DynamicUser (no libnss-systemd on the Pi)" test "$(systemctl show -P DynamicUser $player)" = no

car_takes_audio() { local a; a=$(<$P/iso_bytes); sleep 0.5; [ $(($(<$P/iso_bytes) - a)) -ge 44100 ]; }
rate=44100; car stream
check "stand-in car takes audio packets" within 5 car_takes_audio
car idle; check "stand-in car can stop taking them" within 5 eval '! car_takes_audio'
car stream; connect a $rate
if ! within 20 heard; then
    result FAIL "plain playback" "no audio at all, skipping the rest"; say "END fail=1"; exit 1
fi
result PASS "plain playback" "audio after $took ms"
phone Disconnect s a

say "== the real app and a car that negotiates before it selects the stream"
app=jaguarconnect.service
unplug_car() { car idle; systemctl stop 'car-*' 2>/dev/null; car unplug; within 10 eval '! grep -qsx 1297 /sys/bus/usb/devices/*/idProduct'; }
# drive NAME [OPTION...]: plug in a car that runs until unplug_car.
drive() { car_unit=car-$1; shift; systemd-run --quiet --unit="$car_unit" /opt/test/car.py drive "$@"; car plug; }
car_says() { [ "$(journalctl -b -o cat -u "$car_unit" | grep -c "$1")" -ge "${2:-1}" ]; }
car_log() { journalctl -b -o cat -u "$car_unit" | sed 's/^/    | /'; }
real_app() { [ "$(readlink "/proc/$(systemctl show -P MainPID $app)/exe")" = /usr/local/bin/jaguarconnect ]; }
# refuses NAME REASON: the car gives up for that reason, and no sound has reached it.
refuses() {
    local before; before=$(<$P/iso_bytes)
    check "$1: the car does not select the stream ($2)" within 40 car_says "NOT selecting the stream, never got: .*$2"
    check "$1: the car never selected it and got no audio packet" eval "! car_says SELECTED && [ $before = \$(<$P/iso_bytes) ]"
    car_log
}
check "the installed app runs under its own unit" within 10 real_app
presented() { [ "$(journalctl -b -o cat -u $app | grep -c 'iap: device open')" -ge "$1" ]; }
check "the app presents the iPod at start" presented 1
unplug_car; connect a $rate; drive full
check "the car selects the stream after authentication and sample rate" within 40 car_says SELECTED
recovers "negotiated stream"
car_log
n=$(systemctl show -P NRestarts $app); systemctl kill -s SEGV $app
check "app crashed: the car loses the iPod" within 10 car_says "iPod disconnected"
check "app crashed: no sound without the app" within 5 silent
check "app crashed: the car negotiates again and selects the stream" within 40 car_says SELECTED 2
recovers "app crashed"
check "app crashed: systemd restarted it once" test "$(systemctl show -P NRestarts $app)" = $((n + 1))
check "app crashed: the new app presents the iPod at once" presented 2
unplug_car; drive no-auth --no-auth
check "a car without authentication selects the stream" within 40 car_says SELECTED
recovers "car without authentication"
car_log
unplug_car; drive withhold --withhold-rates
refuses "control: the car withholds its sample rates" "sample rate agreed"
unplug_car
mkdir -p /run/systemd/system/$app.d
printf '[Service]\nExecStart=\nExecStart=/bin/sh -c "exec 3<>/dev/iap0; sleep infinity"\n' >/run/systemd/system/$app.d/mute.conf
systemctl daemon-reload; systemctl restart $app
drive mute
refuses "control: an app that never answers" "identification accepted"
rm -r /run/systemd/system/$app.d; systemctl daemon-reload; systemctl restart $app
check "control: the real app is back, the same car selects the stream" within 40 car_says SELECTED
recovers "control: the real app is back"
unplug_car; car plug; phone Disconnect s a

for rate in 44100 48000; do
    say "== $rate Hz phone stream"
    # The first plug-in: the phone plays before the car selects the streaming interface.
    car idle; connect a $rate; sleep 5; car stream
    recovers "$rate: phone plays 5 s before the car streams"
    grep -q 'period_size: 882' /proc/asound/iPodUSB/pcm0p/sub0/hw_params && p=PASS || p=FAIL
    result "$p" "$rate: card period is 882 frames" "$(grep -E 'rate|period_size|buffer_size' /proc/asound/iPodUSB/pcm0p/sub0/hw_params | paste -sd' ')"

    car idle; sleep 10; car stream
    recovers "$rate: car stops streaming for 10 s"
    t='' d=''
    for s in 1.0 1.4 1.9 2.3 2.8 3.2 3.7 4.1 4.6 5.0; do # different points of the restart cycle
        car idle; sleep $s; car stream; t="$t $(first_sound)"; sleep 1.5; d="$d $(buffered)"; within 10 heard
    done
    say "MEASURED $rate: ms from the car taking audio to sound, 10 stalls:$t"
    say "MEASURED $rate: ms of buffered audio 1.5 s after each:$d"
    car unplug; sleep 10; car plug; car stream
    recovers "$rate: USB unplugged for 10 s"
    phone Play sb a false; sleep 3; phone Play sb a true
    recovers "$rate: phone pauses for 3 s"
    phone Disconnect s a; sleep 1; connect a $rate
    recovers "$rate: Bluetooth drops and reconnects"
    car idle; sleep 5; phone Disconnect s a; sleep 1; connect a $rate; sleep 1; car stream
    recovers "$rate: Bluetooth drops and reconnects while the car is not streaming"
    # A write can still be blocked when the phone goes; stopping the player must not hang.
    car idle; sleep 5; phone Disconnect s a
    check "$rate: player stops while the card is stalled" within 8 systemctl stop $player
    check "$rate: nothing left behind" nothing_left
    systemctl start $player; car stream
done

rate=44100; connect a $rate; within 15 heard
say "== service lifecycle"
check "player is the main process" main_is_player
n=$(count "underrun has occurred"); underrun
check "underrun is in the journal within 2 s" within 2 logged "underrun has occurred" "$n"
recovers "underrun"
n=$(count "underrun has occurred") b0=$(journalctl -b -o export -u $player | wc -c)
for _ in $(seq 20); do underrun; sleep 0.5; done
n=$(($(count "underrun has occurred") - n)) b0=$(($(journalctl -b -o export -u $player | wc -c) - b0))
say "20 forced underruns: $n logged, $b0 bytes of journal export"
n=$(count "status=11/SEGV"); old=$(cat "/sys/fs/cgroup/system.slice/$player/cgroup.procs")
kill -SEGV "$(pgrep -xo bluealsa-aplay)"
check "player's exit status is in the journal" within 5 logged "status=11/SEGV" "$n"
old_gone() { local p; for p in $old; do [ ! -d "/proc/$p" ] || return 1; done; }
check "player crashed: none of its $(wc -w <<<"$old") processes left" within 5 old_gone
recovers "player crashed"
systemctl kill -s KILL bluealsa
within 20 connect a $rate 2>/dev/null
recovers "bluealsa crashes, phone reconnects" 15
systemctl restart bluealsa; within 20 connect a $rate 2>/dev/null
recovers "systemctl restart bluealsa, phone reconnects" 15
t0=$(date +%s%3N); systemctl stop $player; t0=$(($(date +%s%3N) - t0))
check "player stopped with SIGTERM while playing: nothing left behind" nothing_left
say "MEASURED stop took $t0 ms, result $(systemctl show -P Result,ExecMainStatus $player | paste -sd/)"
systemctl start $player; within 10 heard
systemctl stop bluealsa
check "bluealsa stopped: player stops too" within 10 inactive $player
check "bluealsa stopped: no player or sed left behind" nothing_left
systemctl start bluealsa; within 20 connect a $rate 2>/dev/null
recovers "bluealsa started again, phone reconnects" 15
systemctl stop jaguarconnect-gadget
check "gadget stopped: card is gone" within 10 card_gone
check "gadget stopped: player stops too" within 10 inactive $player
systemctl start jaguarconnect-gadget jaguarconnect; car stream
recovers "gadget started again" 15
systemctl restart jaguarconnect-gadget; systemctl start jaguarconnect; car stream
recovers "systemctl restart jaguarconnect-gadget" 15
for _ in 1 2 3 4 5 6 7 8; do # more than systemd's default start limit of 5 in 10 s
    within 10 systemctl -q is-active bluealsa; systemctl kill -s KILL bluealsa; sleep 0.2
done
within 30 connect a $rate 2>/dev/null
recovers "bluealsa crashes 8 times in a row" 15
check "one player process at the end" one_player

say "== second phone after the first one stalled"
car idle; sleep 5; connect b $rate; phone Disconnect s a; car stream
recovers "other phone plays after a stall"
phone Disconnect s b

say "== bluetoothd"
# fake_bluez.py has bluetoothd's bus name. Afterwards it gets the name back, and bluetoothd is
# masked: the app's Wants= would start it again, and it would fail to get the name.
systemctl stop fake-bluez; modprobe bluetooth; systemctl start bluetooth
check "bluetoothd runs" within 10 systemctl -q is-active bluetooth
systemctl kill -s KILL bluetooth; within 10 inactive bluetooth
timeout 20 bluetoothctl devices >/dev/null 2>&1 </dev/null
check "bluetoothd killed: the next bluetoothctl call starts it" within 10 systemctl -q is-active bluetooth
systemctl stop bluetooth; systemctl mask --runtime --quiet bluetooth; systemctl start fake-bluez

say "== card absent"
systemctl stop jaguarconnect-gadget; within 10 card_gone
aplay -q -D plughw:CARD=iPodUSB,DEV=0 -f S16_LE -r 44100 -c 2 -d 1 /dev/zero; rc=$?
check "plughw:CARD=iPodUSB without the card is an error, not a fallback" test $rc -ne 0
systemctl start jaguarconnect-gadget jaguarconnect

say "== ${STALL:=60} s stall: log volume and resources"
within 30 systemctl -q is-active $player
car idle; connect a 44100; sleep 5
n0=$(journalctl -b -o cat -u $player | wc -l) b0=$(journalctl -b -o export -u $player | wc -c)
c0=$(awk '{print $14+$15+$16+$17}' /proc/1/stat) r0=$(systemctl show -P NRestarts $player)
sleep "$STALL"
say "MEASURED stall: journal: $(($(journalctl -b -o cat -u $player | wc -l) - n0)) entries, $(($(journalctl -b -o export -u $player | wc -c) - b0)) bytes; restarts: $(($(systemctl show -P NRestarts $player) - r0)); systemd and reaped children: $(($(awk '{print $14+$15+$16+$17}' /proc/1/stat) - c0)) ticks; player RSS: $(stall_rss) kB"
journalctl -b -o cat -u $player -n 8 | sed 's/^/    | /'
car stream
recovers "audio after the ${STALL} s stall"

say "== control: the player no longer logs '$marker'"
# Same length, so the binary still runs. Audio must stay away after a stall, or this whole
# test could not see the fault that the unit works around.
sed "s/$marker/${marker//[a-z]/x}/" /usr/bin/bluealsa-aplay >/run/changed-player; chmod 755 /run/changed-player
mount --bind /run/changed-player /usr/bin/bluealsa-aplay; systemctl restart $player
check "control: the text check notices" eval '! marker_known'
car stream; within 15 heard; car idle; sleep 5; car stream
if within 10 heard; then result FAIL "control: silent after a stall"
else result PASS "control: silent after a stall" "player $(systemctl is-active $player), $(count "Couldn't write to PCM") write errors logged"; fi

# A WARN starts its line with "WARNING:". The advice about the CPU's own flaws has it in the
# middle and depends on the machine (AMD hosts with KVM print it), so print it everywhere and
# check that it does not count, and that a warning does.
kernel_clean() { ! dmesg -t | grep -E '^WARNING:|BUG:|Oops|cut here|Call Trace|blocked for more'; }
echo "<4>Speculative Return Stack Overflow: WARNING: See https://kernel.org/ (written by guest-test.sh)" >/dev/kmsg
check "kernel log has no warning or oops" kernel_clean
echo "<4>WARNING: CPU: 0 PID: 1 at nowhere.c:1 (written by guest-test.sh)" >/dev/kmsg
check "control: a kernel warning is noticed" eval '! kernel_clean'
say "END fail=$fail"
