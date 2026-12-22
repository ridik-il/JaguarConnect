# The lifecycle test guest: Debian bookworm with the target's package versions, the real
# ipod-gadget modules on Debian's 6.12 kernel, and QEMU to boot this same filesystem.
# The build context is made by ../run_lifecycle.sh.
FROM debian@sha256:3cda3ca472ce45507a5109c6a3907093e24d9ae67d55954c9a07a45665dafba2 AS kernel
SHELL ["/bin/bash", "-euo", "pipefail", "-c"]
ARG KV=6.12.122+deb13-amd64
COPY lifecycle/snapshot-sources /
RUN /snapshot-sources trixie && apt-get update && apt-get install -y --no-install-recommends \
        linux-headers-$KV gcc make patch git curl ca-certificates xz-utils kmod cpio busybox-static \
    && cd /tmp && apt-get download linux-image-$KV && dpkg -x linux-image-*.deb /image && rm ./*.deb
COPY deploy/pins.sh /src/pins.sh
COPY deploy/kernel/patches /src/kernel/patches
COPY lifecycle/dummy_hcd-iso.patch lifecycle/initramfs-init /src/
RUN . /src/pins.sh \
    && git init -q /ipod && cd /ipod && git fetch -q --depth 1 $IPOD_GADGET_URL $IPOD_GADGET_SHA \
    && git checkout -q FETCH_HEAD \
    && for p in "$PATCH_DIR"/*.patch; do patch -p1 --fuzz=0 <"$p"; done \
    && make -C /lib/modules/$KV/build M=/ipod/gadget modules
RUN mkdir /dummy && cd /dummy \
    && curl -fsSL -o dummy_hcd.c https://raw.githubusercontent.com/gregkh/linux/v6.12.122/drivers/usb/gadget/udc/dummy_hcd.c \
    && echo "4cce84dd76fbcfbbb8e9e839e34f2b012ac0e6c166021055aea5790e041c853a  dummy_hcd.c" | sha256sum -c - \
    && patch -p1 --fuzz=0 </src/dummy_hcd-iso.patch && echo 'obj-m := dummy_hcd.o' >Makefile \
    && make -C /lib/modules/$KV/build M=/dummy modules
# Keep only the modules the guest needs, and an initramfs that mounts the container's
# filesystem over 9p with a tmpfs overlay.
RUN m=/image/usr/lib/modules/$KV; mkdir -p $m/updates; cp /ipod/gadget/*.ko /dummy/dummy_hcd.ko $m/updates/; \
    mkdir -p /image/lib; [ -e /image/lib/modules ] || ln -s ../usr/lib/modules /image/lib/modules; depmod -b /image $KV; \
    pick() { to=$1; shift; mkdir -p $to/lib/modules/$KV; cp $m/modules.builtin $m/modules.order $m/modules.builtin.modinfo $to/lib/modules/$KV/; \
        for x in "$@"; do modprobe -d /image -S $KV --show-depends $x | awk '$1=="insmod"{print $2}'; done | sort -u | while read -r f; do \
            cp $f $to/lib/modules/$KV/; done; \
        unxz $to/lib/modules/$KV/*.xz 2>/dev/null || true; depmod -b $to $KV; }; \
    pick /guest dummy_hcd g_ipod_audio g_ipod_hid g_ipod_gadget usb_f_mass_storage bluetooth usbhid hid-generic; \
    pick /initramfs virtio_pci 9p 9pnet_virtio overlay; \
    mkdir -p /initramfs/bin /initramfs/proc /initramfs/sys /initramfs/dev /initramfs/lower /initramfs/rw /initramfs/new; \
    cp /bin/busybox /initramfs/bin/; install -m 755 /src/initramfs-init /initramfs/init; \
    mkdir -p /guest/boot; cp /image/boot/vmlinuz-$KV /guest/boot/vmlinuz; \
    cd /initramfs && find . | cpio -o -H newc --quiet | gzip >/guest/boot/initrd

FROM debian@sha256:1d04200c2ece1d4d75a2a6f8e11ebce7d86a2ae28b34bb2c9cbb3ee9f4953e75
COPY lifecycle/snapshot-sources /
RUN /snapshot-sources bookworm && apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        systemd-sysv udev dbus kmod procps bluez=5.66-* bluez-alsa-utils=4.0.0-2 alsa-utils libasound2-plugins \
        python3-dbus python3-gi qemu-system-x86 \
    && rm -rf /var/lib/apt/lists/*
COPY --from=kernel /guest/lib/modules /lib/modules
COPY --from=kernel /guest/boot /boot
# JaguarConnect's files, installed and enabled as install.sh does.
COPY deploy/systemd/*.service /etc/systemd/system/
COPY deploy/systemd /opt/deploy
RUN cp -r /opt/deploy/*.d /etc/systemd/system/
COPY deploy/etc/asound.conf /etc/asound.conf
COPY deploy/etc/70-jaguarconnect.rules /etc/udev/rules.d/
COPY deploy/etc/tmpfiles-jaguarconnect.conf /etc/tmpfiles.d/jaguarconnect.conf
COPY jaguarconnect /usr/local/bin/
COPY lifecycle/guest /
RUN chmod 755 /opt/test/* && adduser --system --group --no-create-home jaguarconnect \
    && systemctl disable bluealsa-aplay.service \
    && systemctl enable bluetooth.service bluealsa.service jaguarconnect-gadget.service \
        bluealsa-aplay-ipod.service jaguarconnect.service lifecycle-test.service fake-bluez.service \
        journal-to-console.service \
    && systemctl mask getty@tty1.service console-getty.service serial-getty@ttyS1.service systemd-timesyncd.service e2scrub_reap.service
