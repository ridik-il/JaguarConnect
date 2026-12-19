#!/bin/bash
# Test the ipod-gadget modules against dummy_hcd in a QEMU guest (TCG, no /dev/kvm).
# Everything runs in an unprivileged container; nothing is loaded on the host.
# Usage: run.sh WORKDIR [unpatched|patched]...   (default: both)
# Needs about 4 GB in WORKDIR. The kernel build is kept there and reused.
set -euo pipefail
T=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=../../deploy/image/common.sh
. "$T/../../deploy/image/common.sh"
W=$(realpath "${1:?workdir}"); shift
[ $# -gt 0 ] || set -- unpatched patched
KV=6.12.119
K=linux-$KV
K_SHA256=143b287965acb9e270095b95894e59e2eba306d7e1f6b260d4ba74fca70c0333

step "Build the container image"
docker build -q -t jc-usbvm "$T"
in_container() { docker run --rm -u "$(id -u):$(id -g)" -v "$W:/w" -v "$T:/t:ro" "$@"; }

mkdir -p "$W/dl" "$W/src" "$W/logs"
if [ ! -d "$W/src/$K" ]; then
    step "Fetch and unpack $K"
    [ -f "$W/dl/$K.tar.xz" ] || curl -fL -o "$W/dl/$K.tar.xz" "https://cdn.kernel.org/pub/linux/kernel/v6.x/$K.tar.xz"
    echo "$K_SHA256  $W/dl/$K.tar.xz" | sha256sum -c -
    mkdir "$W/src/unpack"
    tar -xJf "$W/dl/$K.tar.xz" -C "$W/src/unpack"
    for p in "$T"/*.patch; do patch -d "$W/src/unpack/$K" -p1 --fuzz=0 <"$p"; done
    mv "$W/src/unpack/$K" "$W/src/"
fi
step "Build the test kernel"
# shellcheck disable=SC2016  # expanded in the container
in_container -w "/w/src/$K" jc-usbvm sh -ec '
    make -s allnoconfig KCONFIG_ALLCONFIG=/t/kernel.config
    grep "^CONFIG" /t/kernel.config | while read -r l; do
        grep -qxF "$l" .config || { echo "not set: $l" >&2; exit 1; }
    done
    make -s -j"$(nproc)" bzImage modules
    make -s INSTALL_MOD_PATH=/w/modroot modules_install'

src="$W/src/ipod-gadget"
if [ ! -d "$src" ]; then
    git init -q "$src"
    git -C "$src" fetch -q --depth 1 "$IPOD_GADGET_URL" "$IPOD_GADGET_SHA"
fi
rc=0
for v in "$@"; do
    step "Build the $v modules"
    tree="$W/src/$v"; log="$W/logs/$v.log"
    mkdir -p "$tree"
    git -C "$src" archive "$IPOD_GADGET_SHA" | tar -xm -C "$tree"   # -m: new times, so make rebuilds
    echo "ipod-gadget $IPOD_GADGET_SHA" >"$log"
    if [ "$v" = patched ]; then
        for p in "$repo"/deploy/kernel/patches/*.patch; do patch -d "$tree" -p1 --fuzz=0 <"$p"; done
        patch_lines >>"$log"
    fi
    cp -rT "$W/modroot" "$W/modroot-$v"
    in_container -w "/w/src/$K" jc-usbvm sh -ec "
        make -s M=/w/src/$v/gadget modules
        make -s M=/w/src/$v/gadget INSTALL_MOD_PATH=/w/modroot-$v modules_install
        depmod -b /w/modroot-$v $KV"

    step "Boot the $v guest"
    # -no-reboot with panic=-1: a panic ends QEMU, like the normal end of the test.
    in_container --name "jc-usbvm-$v" jc-usbvm timeout 3600 \
        qemu-system-x86_64 -machine q35 -cpu max -m 2048 -smp 2 -accel tcg,thread=multi -nodefaults \
        -display none -no-reboot -serial stdio \
        -kernel "/w/src/$K/arch/x86/boot/bzImage" \
        -virtfs local,path=/,mount_tag=root,security_model=none,readonly=on,multidevs=remap \
        -append "console=ttyS0 loglevel=5 panic=-1 root=root rootfstype=9p ro rootflags=trans=virtio,version=9p2000.L,msize=262144,cache=loose init=/t/guest-init.sh jc.variant=$v" \
        </dev/null | tr -d '\r' | tee -a "$log" || rc=1
done

step "Results (logs in $W/logs)"
for v in "$@"; do
    echo "-- $v"; grep -E '^(PASS|FAIL) |Kernel panic|^END' "$W/logs/$v.log" || true
    case $v in
        unpatched) grep -q 'Kernel panic' "$W/logs/$v.log" || { echo "FAIL the upstream panic was not reproduced"; rc=1; } ;;
        patched) if grep -q '^FAIL ' "$W/logs/$v.log" || ! grep -q '^END' "$W/logs/$v.log"; then rc=1; fi ;;
    esac
done
if [ -f "$W/logs/unpatched.log" ] && [ -f "$W/logs/patched.log" ]; then
    if diff <(grep '^DESC' "$W/logs/unpatched.log") <(grep '^DESC' "$W/logs/patched.log"); then
        echo "PASS descriptors are identical with and without the patches"
    else
        echo "FAIL descriptors differ"; rc=1
    fi
fi
exit "$rc"
