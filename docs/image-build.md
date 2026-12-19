# Image build

`deploy/image/build-image.sh` turns the pinned Raspberry Pi OS Lite image into the JaguarConnect image. It does not rebuild the OS: it installs the offline bundle into the stock image in an arm64 chroot with `install.sh --image`, so the image, the bundle and a manual install run the same steps.

## Inputs (all pinned)

| Input | Pin | Where |
|---|---|---|
| Base image | `2025-05-13-raspios-bookworm-arm64-lite.img.xz`, SHA-256 `62d025b9...ed45` | `deploy/image/common.sh` |
| Kernel | `1:6.12.119-1+rpt1` (`6.12.119+rpt-rpi-v8`) | `deploy/pins.sh`, held in the image |
| Packages | `bluez-alsa-utils=4.0.0-2`, `libasound2-plugins=1.2.7.1-1`; dependencies resolved against the base image's own dpkg status | `common.sh` |
| Modules | ipod-gadget `ece6b7b0b29dacb7be0cf9f6436fc390892969e8`, with `deploy/kernel/patches/*.patch`, built for the kernel above by `deploy/kernel/build-modules.sh` into `dist/modules/6.12.119+rpt-rpi-v8/` | `deploy/pins.sh`, `BUILDINFO` |
| App | `dist/jaguarconnect-linux-arm64` and its `.sha256` | `make build-arm64` |
| Container | `debian:bookworm@sha256:1d04200c2ece1d4d75a2a6f8e11ebce7d86a2ae28b34bb2c9cbb3ee9f4953e75`; build tools from `snapshot.debian.org` at `20261217T000000Z` | `deploy/image/build-in-docker.sh` |
| binfmt | `tonistiigi/binfmt:qemu-v10.2.3@sha256:400a4873b838d1b89194d982c45e5fb3cda4593fbfd7e08a02e76b03b21166f0` | same |

Package archives move. The bundle freezes the `.deb` files it downloaded; rebuilding the bundle later can pick up newer dependency versions (the pins above stay fixed). Its `MANIFEST` and the image `.manifest` record what went in.

## Stale inputs are refused

`build-bundle.sh` and `release.sh` stop unless:

- `BUILDINFO` names the pinned kernel and ipod-gadget commit and exactly the current patches with their checksums, the `.ko` files match its checksums, and their vermagic is the pinned kernel on aarch64. Otherwise rebuild with `deploy/kernel/build-modules.sh`.
- The app was built from the current commit, and from a clean tree unless the build is a `-dev` one.

`build-image.sh` also compares the bundle's scripts, patches, modules and app with the tree. The installer repeats the module checks on the Pi.

## Steps

1. Bundle (rootless): `deploy/bundle/build-bundle.sh [--allow-dirty] [--work DIR]` writes `dist/jaguarconnect-install.tar.gz` and `.sha256`. It reads the base image's `/var/lib/dpkg/status`, apt sources and keys with `debugfs` (no mount) and runs `apt-get --download-only` for arm64 against them, so the bundle holds exactly what the base image lacks.
2. Image (root): `build-image.sh` checks the bundle's checksum and that it was built from this commit and these files, then:
   - copies the base image, grows it by 1.5 GiB, loop-mounts both partitions and binds `/dev`, `/proc`, `/sys`;
   - runs `install.sh --image --kernel 6.12.119+rpt-rpi-v8` in the chroot: local `.deb` files with apt sources switched off, holds on the kernel packages, prebuilt modules plus `depmod`, units enabled, nothing started (`policy-rc.d` blocks service starts);
   - sets the hostname to `jaguarconnect`, adds `/etc/ssh/sshd_config.d/10-jaguarconnect.conf` (keys only) and copies `deploy/` to `/opt/jaguarconnect`;
   - fails unless `kernel8.img` and `initramfs8` on the boot partition are the `6.12.119+rpt-rpi-v8` files;
   - removes apt caches and lists, SSH host keys (stock `regenerate_ssh_host_keys` recreates them on first boot) and empties `machine-id`, as in the base image;
   - shrinks the root file system to its used size plus 64 MiB (the stock first boot grows it to the card), then writes `dist/jaguarconnect-<label>-arm64.img.xz`, `.sha256` and `.manifest`.

   It does not touch `cmdline.txt`, the `firstboot` hooks, `userconfig`, `sshswitch` or avahi, which Imager customisation and `custom.toml` rely on.
3. Check (rootless): `deploy/image/inspect-image.sh dist/jaguarconnect-<label>-arm64.img.xz` reads the partitions with `sfdisk`, `debugfs` and `mtools` (fetched with `apt-get download mtools` if missing) and checks the stock hooks, the JaguarConnect files, enabled units, modules against `BUILDINFO` and the patches, kernel and holds. It fails if it finds passwords, SSH keys, Wi-Fi networks, Bluetooth bonds or a phone list.

`<label>` is `v0.1.0-rc1`. With `--allow-dirty` on an uncommitted tree it is `v0.1.0-rc1-dev`, and both manifests record `dirty=1`. Without `--allow-dirty`, both scripts refuse a dirty tree.

## Running the image build

Rootless parts, on any Linux host:

```
deploy/image/build-image.sh --dry-run            # prints the plan
deploy/image/build-image.sh --fetch-only         # downloads and verifies the base image
```

The rest needs root for loop devices, mounts and `chroot`, and an aarch64 binfmt handler with the `F` (fix-binary) flag. Two ways:

**Privileged container** (any host with Docker; a privileged container is root-equivalent):

```
docker run --privileged --rm tonistiigi/binfmt:qemu-v10.2.3@sha256:400a4873b838d1b89194d982c45e5fb3cda4593fbfd7e08a02e76b03b21166f0 --install arm64
deploy/image/build-in-docker.sh [--work DIR] [--allow-dirty]
```

The first command registers the handler until the next host reboot. The second runs `build-image.sh` as root in the pinned Debian container, with the repository at `/src` and the work directory at `/work`, and hands the outputs back to the calling user.

**sudo on a Debian or Ubuntu host**:

```
sudo apt install qemu-user-static binfmt-support xz-utils fdisk e2fsprogs
sudo deploy/image/build-image.sh [--work DIR] [--allow-dirty]
```

`build-image.sh` checks `/proc/sys/fs/binfmt_misc/qemu-aarch64` for the `F` flag and stops if it is missing [assumed: the distribution's `qemu-user-static` registers with `F`; not tried here].

## Release candidate (one command)

```
deploy/release.sh [--work DIR] [--allow-dirty] [--skip-image]
```

First it moves the files of the previous build (image, bundle, manifests) to `dist/old/`, so `dist/` holds one build only; delete `dist/old/` when you need the space. It refuses a dirty tree unless `--allow-dirty` (which labels the outputs `-dev`), then runs `make build-arm64`, `deploy/bundle/build-bundle.sh` and `deploy/image/build-in-docker.sh` (the privileged step above; `--skip-image` leaves it out). It writes `dist/SHA256SUMS` for the binary, bundle and image, and `dist/manifest.json` with the commit, dirty flag, build time, Go version, base image, kernel, held package versions, the module build facts from `BUILDINFO` (source commit, patches, compiler, vermagic, checksums), artifact sizes and checksums (for the image also of the uncompressed data), and the bluez, bluez-alsa and ipod-gadget pins. The manifest reuses the facts `build-image.sh` recorded (or, with `--skip-image`, the bundle's `MANIFEST`). Check with `cd dist && sha256sum -c SHA256SUMS`.

Disk: `release.sh` stops at the start unless 5000 MiB are free (3000 MiB with `--skip-image`). The peak is the working copy of the image, up to 4.1 GiB, plus the bundle (0.1 GiB) and the build container. The cached base image takes another 0.4 GiB if it is not downloaded yet. The working copy is deleted after compression.

## Flashing and Imager

See [INSTALLATION.md](../INSTALLATION.md) section 1. Imager 2.x needs a local manifest for customisation: `python3 deploy/image/imager-manifest.py <image.img.xz>`.

## pi-gen (not used)

`deploy/pi-gen/` holds an untested stage skeleton for [RPi-Distro/pi-gen](https://github.com/RPi-Distro/pi-gen) (`bookworm-arm64` branch, `ed270be6b116314973d34ba01715c8e7a700a24e`). It rebuilds the whole OS from Debian packages, needs `debootstrap` or Docker and much more time and disk, and builds the modules with DKMS in the chroot. `build-image.sh` starts from the verified official image instead, so the base is byte-identical to what Raspberry Pi publishes. The skeleton stays for reference.
