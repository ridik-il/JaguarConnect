#!/bin/bash
# Run the gadget and app units on systemd 252 (Bookworm) in an unprivileged container with its
# own cgroup tree. modprobe, the app and /sys/class/udc are stand-ins, so this tests ordering,
# retry and stop behaviour only, plus the uptime recorder. Needs Docker 28+ and network. Usage: deploy/test/systemd.sh
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
debian="$(sed -n 's/^DEBIAN_IMAGE=//p' "$here/../image/build-in-docker.sh")"
ctx="$(mktemp -d)" c=""
trap 'rm -rf "$ctx"; [ -z "$c" ] || docker rm -f "$c" >/dev/null' EXIT
fail=0

cp "$here/../systemd/jaguarconnect-gadget.service" "$here/../systemd/jaguarconnect.service" \
    "$here/../systemd/jaguarconnect-uptime.service" "$here/../bin/jaguarconnect-uptime" "$ctx/"
# /sys is read-only in a container; retry sooner than on the Pi.
sed -i -e 's|/sys/class/udc|/run/udc|g' -e 's/^RestartSec=30/RestartSec=3/' "$ctx/jaguarconnect-gadget.service"
# The stand-in modprobe binds the gadget when /run/udc-works exists, and logs what is open.
cat >"$ctx/modprobe" <<'SH'
#!/bin/sh
app=$(systemctl show -P MainPID jaguarconnect.service)
echo "modprobe $1 app=$app" >>/run/calls
mkdir -p /run/udc/dwc2
if [ "$1" = -r ]; then : >/run/udc/dwc2/function
elif [ -e /run/udc-works ]; then echo g_ipod >/run/udc/dwc2/function; fi
SH
printf '#!/bin/sh\necho "app start" >>/run/calls\nexec sleep infinity\n' >"$ctx/jaguarconnect"
chmod +x "$ctx/modprobe" "$ctx/jaguarconnect"
cat >"$ctx/Dockerfile" <<DOCKER
FROM $debian
RUN apt-get update -q && apt-get install -y -q --no-install-recommends systemd dbus >/dev/null \
    && useradd --system jaguarconnect && groupadd -f bluetooth && mkdir -p /var/lib/jaguarconnect
COPY modprobe /usr/sbin/modprobe
COPY jaguarconnect /usr/local/bin/jaguarconnect
COPY jaguarconnect-uptime /usr/local/sbin/jaguarconnect-uptime
COPY *.service /etc/systemd/system/
RUN systemctl enable jaguarconnect-gadget.service jaguarconnect.service jaguarconnect-uptime.service
# 55 files of earlier boots, dated after this one: the Pi has no clock battery.
RUN for i in \$(seq 55); do touch -d @\$((4000000000 + i)) /var/lib/jaguarconnect/uptime-old\$i; done
DOCKER
docker build -q -t jaguarconnect-systemd-test "$ctx" >/dev/null

in_c() { docker exec "$c" "$@"; }
check() { local d="$1"; shift; if "$@"; then echo "ok   $d"; else echo "FAIL $d"; fail=1; fi; }
until_true() { # until_true SECONDS COMMAND...: poll inside the container
    local s="$1"; shift
    in_c timeout "$s" sh -c "until $*; do sleep 0.2; done"
}
# shellcheck disable=SC2329 # called through check
in_c_is() { [ "$(in_c systemctl is-active "$1")" = "$2" ]; }

c="$(docker run -d --cgroupns=private --security-opt writable-cgroups=true --tmpfs /run --tmpfs /run/lock --tmpfs /tmp \
    jaguarconnect-systemd-test /lib/systemd/systemd)"
until_true 20 test -S /run/systemd/private
in_c systemctl --version | head -n1
in_c systemd-analyze verify jaguarconnect-gadget.service jaguarconnect.service jaguarconnect-uptime.service
# shellcheck disable=SC2016 # expanded in the container
u='/var/lib/jaguarconnect/uptime-$(cat /proc/sys/kernel/random/boot_id)'
check "uptime: this boot gets one line per second" until_true 10 "[ \$(wc -l <$u) -ge 3 ]"
check "  each line is the uptime in seconds" in_c sh -c "! grep -qvxE '[0-9]+\.[0-9]{2}' $u"
check "  the newest 50 files are kept, this boot's included" in_c sh -c \
    "[ \$(ls /var/lib/jaguarconnect/uptime-* | wc -l) = 50 ] && [ ! -e /var/lib/jaguarconnect/uptime-old6 ] && [ -e /var/lib/jaguarconnect/uptime-old7 ]"
check "  it stops after the given seconds" in_c sh -c \
    "/usr/local/sbin/jaguarconnect-uptime /tmp/u 2 && [ \$(cat /tmp/u/uptime-* | wc -l) = 2 ]"
check "gadget that loads but does not bind: start fails" until_true 30 'systemctl is-failed -q jaguarconnect-gadget.service || journalctl -u jaguarconnect-gadget | grep -q "did not bind"'
check "  the app does not run" sh -c "! docker exec $c grep -q 'app start' /run/calls"
check "  the modules are unloaded before the retry" until_true 20 'grep -q "modprobe -r" /run/calls'
in_c touch /run/udc-works
check "gadget that binds on a later retry: the app starts by itself" until_true 40 'systemctl is-active -q jaguarconnect.service'
check "  and the gadget is active" in_c_is jaguarconnect-gadget.service active
in_c systemctl stop jaguarconnect.service
check "stopping the app alone leaves the gadget up" in_c_is jaguarconnect-gadget.service active
check "  and the app stays stopped" in_c_is jaguarconnect.service inactive
in_c systemctl start jaguarconnect.service
in_c sh -c ': >/run/calls'
in_c systemctl restart jaguarconnect-gadget.service
check "gadget restart: the app is gone before the modules are unloaded" in_c grep -qx "modprobe -r app=0" /run/calls
check "  and it runs again" until_true 10 'systemctl is-active -q jaguarconnect.service'
in_c sh -c ': >/run/calls'
in_c systemctl stop jaguarconnect-gadget.service
check "gadget stop: the app is stopped first" in_c grep -qx "modprobe -r app=0" /run/calls
check "  and both stay stopped" sh -c "docker exec $c systemctl is-active jaguarconnect.service jaguarconnect-gadget.service | sort -u | grep -qx inactive"
in_c journalctl --no-pager -o cat -u jaguarconnect-gadget | head -n 12
exit "$fail"
