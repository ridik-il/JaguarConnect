# Builds the test kernel and the modules, runs QEMU, and serves as the guest's root filesystem.
FROM debian@sha256:1d04200c2ece1d4d75a2a6f8e11ebce7d86a2ae28b34bb2c9cbb3ee9f4953e75
RUN apt-get update && apt-get install -y --no-install-recommends \
        gcc make bc bison flex libelf-dev libssl-dev patch xz-utils perl python3 ca-certificates \
        qemu-system-x86 kmod usbutils alsa-utils \
    && rm -rf /var/lib/apt/lists/* && mkdir -p /usr/lib/modules
