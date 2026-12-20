#!/bin/bash
# Lifecycle tests: does audio come back by itself after every interruption?
# Boots a Debian bookworm guest (systemd 252, udev, bluealsa-aplay 4.0.0, the deployed units,
# rules and asound.conf, the patched ipod-gadget modules, the app built from this tree) in
# QEMU inside an unprivileged container. Stand-ins: fake_bluealsa.py for the phone, car.py
# and a patched dummy_hcd for the car.
# Nothing is loaded or changed on the host. See README.md.
#   test/audio/run_lifecycle.sh [OUTDIR]        (default test/audio/out)
#   DEPLOY=DIR    test the deploy/ tree in DIR instead of the repository's
# Exit: 0 passed, 1 failed, 77 blocked (no Docker or Go, or the image is missing and cannot be built).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
out="$(mkdir -p "${1:-$here/out}" && cd "${1:-$here/out}" && pwd)"
deploy="${DEPLOY:-$here/../../deploy}"
log="$out/lifecycle.log"

docker info >/dev/null 2>&1 || { echo "BLOCKED: no usable Docker daemon"; exit 77; }
command -v go >/dev/null || { echo "BLOCKED: no Go toolchain to build the app"; exit 77; }
app="$(mktemp -d)"
trap 'rm -r "$app"' EXIT
(cd "$here/../.." && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -buildvcs=false -o "$app/jaguarconnect" ./cmd/jaguarconnect) \
    || { echo "LIFECYCLE FAIL: the app does not build"; exit 1; }
# Built layers are cached, so only the first build needs the network.
if ! tar -c -C "$deploy/.." \
        deploy/pins.sh deploy/kernel/patches deploy/systemd deploy/etc -C "$here" lifecycle -C "$app" jaguarconnect \
    | docker build -q -t jc-audio-lifecycle -f lifecycle/Dockerfile - >"$out/lifecycle-image" 2>"$out/lifecycle-build.log"; then
    tail -n 20 "$out/lifecycle-build.log"
    echo "BLOCKED: cannot build the guest image (the first build needs the network)"
    exit 77
fi

accel=tcg,thread=multi dev=()
if [ -w /dev/kvm ]; then accel=kvm dev=(--device /dev/kvm); fi
# The guest's kernel log and journal go to the console log as they happen, so that they are
# there even when the guest hangs.
docker run --rm "${dev[@]}" "$(cat "$out/lifecycle-image")" timeout 3000 \
    qemu-system-x86_64 -machine q35 -accel "$accel" -cpu max -smp 2 -m 1024 -nodefaults -display none \
    -no-reboot -serial stdio -serial file:/dev/stderr -kernel /boot/vmlinuz -initrd /boot/initrd \
    -append "console=ttyS1 loglevel=4 panic=-1 systemd.show_status=0 systemd.unit=graphical.target systemd.journald.forward_to_console=1 systemd.journald.tty_path=/dev/ttyS1" \
    -virtfs local,path=/,mount_tag=root,security_model=none,readonly=on,multidevs=remap \
    </dev/null 2>"$out/lifecycle-console.log" | stdbuf -oL tr -d '\r' | tee "$log"

if grep -q '^END fail=0' "$log"; then
    echo "LIFECYCLE PASS"
else
    echo "== last 150 lines of the guest's kernel log and journal"
    tail -n 150 "$out/lifecycle-console.log" | tr -d '\r'
    echo "== failed checks"
    grep -a '^FAIL' "$log" || echo "none: the guest did not finish"
    echo "LIFECYCLE FAIL (logs: $log, $out/lifecycle-console.log)"
    exit 1
fi
