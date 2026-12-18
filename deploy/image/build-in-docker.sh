#!/bin/bash
# Run build-image.sh as root inside a pinned, privileged Debian bookworm container.
# Privileged containers are root-equivalent on the host. Build tools come from a pinned
# snapshot.debian.org date. Outputs are handed back to the calling user.
# Usage: deploy/image/build-in-docker.sh [--work DIR] [build-image.sh options...]
set -euo pipefail
# shellcheck source=common.sh
. "$(dirname "${BASH_SOURCE[0]}")/common.sh"

DEBIAN_IMAGE=debian:bookworm@sha256:1d04200c2ece1d4d75a2a6f8e11ebce7d86a2ae28b34bb2c9cbb3ee9f4953e75
BINFMT_IMAGE=tonistiigi/binfmt:qemu-v10.2.3@sha256:400a4873b838d1b89194d982c45e5fb3cda4593fbfd7e08a02e76b03b21166f0
SNAPSHOT=20261217T000000Z

work="$repo/build" args=()
while [ $# -gt 0 ]; do
    case "$1" in
        --work) work="${2:?--work needs a directory}"; shift ;;
        *) args+=("$1") ;;
    esac
    shift
done

if ! grep -q '^flags:.*F' /proc/sys/fs/binfmt_misc/qemu-aarch64 2>/dev/null; then
    die "no aarch64 binfmt handler; register it once per host boot with:
    docker run --privileged --rm $BINFMT_IMAGE --install arm64"
fi
mkdir -p "$work"
docker run --rm --privileged -e JC_BUILDER="$DEBIAN_IMAGE" \
    -e SNAPSHOT="$SNAPSHOT" -e OWNER="$(id -u):$(id -g)" \
    -v "$repo:/src" -v "$work:/work" "$DEBIAN_IMAGE" bash -euc '
s="[check-valid-until=no] http://snapshot.debian.org/archive"
rm -f /etc/apt/sources.list.d/debian.sources
printf "deb %s/debian/%s bookworm main\ndeb %s/debian/%s bookworm-updates main\ndeb %s/debian-security/%s bookworm-security main\n" \
    "$s" "$SNAPSHOT" "$s" "$SNAPSHOT" "$s" "$SNAPSHOT" >/etc/apt/sources.list.d/snapshot.list
# A container /proc has no binfmt_misc mount; mounting it shows the host handlers.
mountpoint -q /proc/sys/fs/binfmt_misc || mount -t binfmt_misc binfmt_misc /proc/sys/fs/binfmt_misc
apt-get -q update
apt-get -q install -y --no-install-recommends xz-utils fdisk e2fsprogs mount git ca-certificates curl
rc=0
/src/deploy/image/build-image.sh --work /work "$@" || rc=$?
chown -R "$OWNER" /work /src/dist
exit "$rc"' build "${args[@]}"
