# Reproducible image build with pi-gen

Status: investigation and a stage skeleton. No image has been built, and none will be until hardware is available to validate it. The installer in `deploy/install.sh` is the supported path ([INSTALLATION.md](../INSTALLATION.md)).

## Why pi-gen

[RPi-Distro/pi-gen](https://github.com/RPi-Distro/pi-gen) builds the official Raspberry Pi OS images. Its README describes stages run in order, custom stage directories via `STAGE_LIST`, a `SKIP` file, an `EXPORT_IMAGE` file marking the stage that produces an image, and `build-docker.sh` for non-Debian hosts. We use the `bookworm-arm64` branch, pinned at commit `ed270be6b116314973d34ba01715c8e7a700a24e` (checked 2026-12-17).

## Layout

`deploy/pi-gen/` holds:

- `config.example`: image name, release, SSH keys only, and the paths to this repo and the arm64 binary. Keys are supplied from a private file; none are in Git.
- `stage-jaguarconnect/`: appended after `stage2` (Lite). `00-install/00-run.sh` (host side) copies `deploy/` and the binary into the root filesystem; `01-run-chroot.sh` runs `install.sh --kernel <image kernel> --binary ...`. `EXPORT_IMAGE` marks it as the image stage.

The same `install.sh` produces the image and the fallback install, so there is one set of steps to maintain.

## Reproducibility

- Pin pi-gen to the commit above.
- The Raspberry Pi and Debian archives move. For a bit-for-bit rebuild, build from snapshots or a local mirror; pi-gen supports `APT_PROXY`. `ipod-gadget` is already pinned by SHA.
- The app binary must be a pinned build (Go: `-trimpath`, fixed version) supplied by CI.
- Write a checksum next to each image and publish it with the image: `sha256sum jaguarconnect-*.img.xz > jaguarconnect-<date>.img.xz.sha256` (run it in the pi-gen `deploy/` directory so the file name in the checksum is relative), and verify with `sha256sum -c`.
- Image output, keys and `config` stay out of Git (`build/`, `dist/` are ignored).

## Kernel modules

Inside the chroot `uname -r` is the build host's kernel, so DKMS must be told the image's kernel. `01-run-chroot.sh` selects the newest `*+rpt-rpi-v8` directory in `/lib/modules` and passes it as `--kernel`. DKMS also rebuilds on later kernel installs on the running device.

## Costs and risks

- Needs Docker with `--privileged` or a Debian host with debootstrap, tens of GB of disk, and about an hour per build [assumed].
- DKMS during a chroot build is unproven here; fall back to building the modules on the first boot if it fails.
- The result cannot be validated before the Pi arrives, which is why the image is deferred.

## Commands (untested)

```
git clone --branch bookworm-arm64 https://github.com/RPi-Distro/pi-gen
git -C pi-gen checkout ed270be6b116314973d34ba01715c8e7a700a24e
cp JaguarConnect/deploy/pi-gen/config.example pi-gen/config   # edit paths and keys
cd pi-gen && ./build-docker.sh
```
