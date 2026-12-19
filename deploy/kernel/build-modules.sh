#!/usr/bin/env bash
# Build the ipod-gadget kernel modules (g_ipod_audio, g_ipod_hid, g_ipod_gadget)
# for the pinned Raspberry Pi OS Bookworm rpi-v8 kernel, and validate them.
#
# Run as root inside arm64 Debian/Raspberry Pi OS Bookworm: the Pi itself, a
# pi-gen chroot, or a rootless proot rootfs (see test/results/arm64.md).
# It installs the pinned compiler with apt. The pinned header packages are only
# unpacked into a temporary directory, so dpkg state and the running kernel are
# untouched (installing them would require the kernel image package).
#
# Output: dist/modules/<kver>/*.ko and dist/modules/<kver>/BUILDINFO
set -euo pipefail

# KVER, KPKG, MODULES and the ipod-gadget pin come from the shared pin file.
# shellcheck source=../image/common.sh
. "$(dirname "$0")/../image/common.sh"
GCC=gcc-12
GCC_PKGVER=12.2.0-14+deb12u1
RPI_KEY_URL=https://archive.raspberrypi.com/debian/raspberrypi.gpg.key
RPI_KEY_FPR=CF8A1AF502A2AA2D763BAE7E82B129927FA3303E

here=$(cd "$(dirname "$0")" && pwd)
out="$here/../../dist/modules/$KVER"
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT

[ "$(dpkg --print-architecture)" = arm64 ] || { echo "run inside arm64 Bookworm" >&2; exit 1; }
export DEBIAN_FRONTEND=noninteractive

# Raspberry Pi archive. Pi OS already has it; elsewhere add it with a checked key.
if ! grep -rqs archive.raspberrypi.com /etc/apt/sources.list /etc/apt/sources.list.d; then
    apt-get update -q
    apt-get install -y -q --no-install-recommends ca-certificates curl gnupg
    curl -fsS "$RPI_KEY_URL" -o "$work/rpi.key"
    fpr=$(gpg --show-keys --with-colons "$work/rpi.key" | awk -F: '/^fpr/ {print $10; exit}')
    [ "$fpr" = "$RPI_KEY_FPR" ] || { echo "Raspberry Pi key fingerprint $fpr != $RPI_KEY_FPR" >&2; exit 1; }
    install -d /etc/apt/keyrings
    gpg --dearmor <"$work/rpi.key" >/etc/apt/keyrings/raspberrypi-archive.gpg
    printf 'Types: deb\nURIs: http://archive.raspberrypi.com/debian\nSuites: bookworm\nComponents: main\nSigned-By: /etc/apt/keyrings/raspberrypi-archive.gpg\n' \
        >/etc/apt/sources.list.d/raspi.sources
fi
apt-get update -q
apt-get install -y -q --no-install-recommends "$GCC=$GCC_PKGVER" make bc libc6-dev \
    libelf1 libssl3 kmod file binutils git patch ca-certificates

# Exact header, kbuild and image packages, checked by apt against the signed index.
(cd "$work" && apt-get download -q "linux-headers-rpi-v8=$KPKG" "linux-headers-$KVER=$KPKG" \
    "linux-headers-${KVER%-rpi-v8}-common-rpi=$KPKG" "linux-kbuild-${KVER%-rpi-v8}=$KPKG" \
    "linux-image-$KVER=$KPKG")
for deb in "$work"/linux-kbuild-*.deb "$work"/linux-headers-*.deb; do dpkg-deb -x "$deb" "$work/root"; done
kdir="$work/root/usr/src/linux-headers-$KVER"
# The only absolute path in the headers: point it at the unpacked copy.
sed -i "s|^include /usr/src/|include $work/root/usr/src/|" "$kdir/Makefile"

# Use the compiler the kernel was built with.
kcc=$(sed -n 's/^CONFIG_CC_VERSION_TEXT="\(.*\)"$/\1/p' "$kdir/.config")
case "$kcc" in *"(Debian $GCC_PKGVER)"*) ;; *) echo "kernel built with '$kcc', not $GCC $GCC_PKGVER" >&2; exit 1 ;; esac

# Reference vermagic from a module of the image package (unpacked, not installed).
dpkg-deb -x "$work"/linux-image-*.deb "$work/image"
ref_vermagic=$(modinfo -F vermagic "$(find "$work/image/lib/modules/$KVER" -name 'libcomposite.ko*')")

src="$work/ipod-gadget"
git init -q "$src"
git -C "$src" fetch -q --depth 1 "$IPOD_GADGET_URL" "$IPOD_GADGET_SHA"
git -C "$src" checkout -q FETCH_HEAD
for p in "$here"/patches/*.patch; do
    patch -d "$src" -p1 --fuzz=0 <"$p" || { echo "patch does not apply: $p" >&2; exit 1; }
done
# Strip the random work path from __FILE__ so rebuilds are byte-identical.
make -C "$kdir" M="$src/gadget" KCFLAGS="-ffile-prefix-map=$src/=" modules

# Validate: aarch64 ELF, kernel vermagic, every undefined symbol exported by
# vmlinux or by a module listed in depends.
cat "$kdir/Module.symvers" "$src/gadget/Module.symvers" >"$work/symvers"
for m in "${MODULES[@]}"; do
    ko="$src/gadget/$m.ko"
    file -b "$ko" | grep -q 'ARM aarch64' || { echo "$m: not aarch64" >&2; exit 1; }
    vm=$(modinfo -F vermagic "$ko")
    [ "$vm" = "$ref_vermagic" ] || { echo "$m: vermagic '$vm' != '$ref_vermagic'" >&2; exit 1; }
    deps=$(modinfo -F depends "$ko")
    nm -u "$ko" | awk -v deps=",$deps," '
        BEGIN { gsub(/-/, "_", deps) }
        NR == FNR { owner[$2] = $3; next }
        !($NF in owner) { print "unexported: " $NF; bad = 1; next }
        owner[$NF] != "vmlinux" {
            n = split(owner[$NF], p, "/"); mod = p[n]; gsub(/-/, "_", mod)
            if (index(deps, "," mod ",") == 0) { print $NF " from " mod " not in depends"; bad = 1 }
        }
        END { exit bad }' "$work/symvers" - || { echo "$m: symbol check failed" >&2; exit 1; }
    echo "$m: vermagic ok, depends=$deps, symbols ok"
done

mkdir -p "$out"
for m in "${MODULES[@]}"; do cp "$src/gadget/$m.ko" "$out/"; done
cd "$out"
{
    echo "kernel: $KVER"
    echo "vermagic: $ref_vermagic"
    echo "headers package: linux-headers-$KVER $KPKG (linux-headers-rpi-v8 $KPKG)"
    echo "kernel compiler: $kcc"
    echo "gcc: $("$GCC" --version | head -1) (package $GCC_PKGVER)"
    echo "ipod-gadget: $IPOD_GADGET_URL $IPOD_GADGET_SHA"
    (cd "$here/patches" && sha256sum -- *.patch | awk '{ print "patch: " $2 " " $1 }')
    echo "sha256:"
    sha256sum "${MODULES[@]/%/.ko}" | sed 's/^/  /'
    cat <<'EOF'
notes:
  These modules load only into the kernel whose vermagic is above. The image
  or installer must keep the two aligned:
  - install exactly linux-image-6.12.119+rpt-rpi-v8 1:6.12.119-1+rpt1 and boot
    it (these prebuilt modules need no headers or DKMS on the Pi);
  - apt-mark hold linux-image-rpi-v8 linux-headers-rpi-v8
    linux-image-6.12.119+rpt-rpi-v8 linux-headers-6.12.119+rpt-rpi-v8,
    so apt upgrade cannot replace the kernel under the modules;
  - copy the .ko files to /lib/modules/6.12.119+rpt-rpi-v8/updates/ and run
    depmod 6.12.119+rpt-rpi-v8;
  - libcomposite and usb_f_mass_storage come from the same image package.
  A kernel upgrade means changing the pins here and rebuilding.
EOF
} >BUILDINFO
cat BUILDINFO
