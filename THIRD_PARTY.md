# Third-party software

**Keep the bundle and the image private.** They contain GPL software, and passing them on creates duties to provide source and notices that are not met yet (see "Before passing on" below). The online installer redistributes nothing.

Licence files were read at the pinned ref on 2026-12-17 and 2026-12-18. The online installer fetches upstream code onto the Pi. The offline bundle (`dist/jaguarconnect-install.tar.gz`) and the image (`dist/jaguarconnect-*-arm64.img.xz`) **redistribute** binaries: the app, the built ipod-gadget modules, Debian and Raspberry Pi `.deb` packages, and (image only) the Raspberry Pi OS base image.

| Upstream | Use | Licence | Pinned ref | Redistributed? |
|---|---|---|---|---|
| [oandrew/ipod-gadget](https://github.com/oandrew/ipod-gadget) | Kernel modules `g_ipod_audio`, `g_ipod_hid`, `g_ipod_gadget` | MIT for the repository (`LICENSE`, 2017 Andrew Onyshchuk); the module sources declare `MODULE_LICENSE("GPL")`, so the built `.ko` files are GPL | `ece6b7b0b29dacb7be0cf9f6436fc390892969e8` | Bundle and image carry the prebuilt `.ko` files (`dist/modules/6.12.119+rpt-rpi-v8/`, `BUILDINFO`). Their source is the pinned commit above plus the patches in `deploy/kernel/patches`, built by `deploy/kernel/build-modules.sh`; the patches are in the bundle (`deploy/kernel/patches`) and the image (`/opt/jaguarconnect/deploy/kernel/patches`). Online installs build locally. |
| ipod-gadget patches (this repository) | Error handling in the three modules | Same terms as the files they change: MIT repository, modules declared GPL | `deploy/kernel/patches/*.patch`; names and SHA-256 in `BUILDINFO` and `manifest.json` | Yes, as patches and compiled into the `.ko` files. Upstream author: Andrew Onyshchuk. |
| [oandrew/ipod](https://github.com/oandrew/ipod) | iAP protocol library (Go), compiled into the app | MIT (`LICENSE`, 2021 Andrew Onyshchuk) | `go.mod` `v0.2.0` = tag commit `3762132cc9ad94c5301dddb9365a923350e0020f` | In the app binary. Keep its copyright and MIT notice with binary releases. |
| [godbus/dbus](https://github.com/godbus/dbus) | D-Bus client (Go), compiled into the app | BSD 2-clause (`LICENSE`, 2013 Georg Reinke, Google) | `go.mod` `v5.2.4` | In the app binary; notice required with binary releases. |
| [sirupsen/logrus](https://github.com/sirupsen/logrus) | Logging (Go), compiled into the app | MIT (`LICENSE`, 2014 Simon Eskildsen) | `go.mod` `v1.10.2` | In the app binary; notice required. |
| [golang.org/x/sys](https://cs.opensource.google/go/x/sys) | Indirect Go dependency, compiled into the app | BSD 3-clause (`LICENSE`, The Go Authors) | `go.mod` `v0.47.0` | In the app binary; notice required. |
| [arkq/bluez-alsa](https://github.com/arkq/bluez-alsa) | A2DP sink daemon and `bluealsa-aplay` | MIT (`LICENSE` at `v4.3.1`, 2016-2023 Arkadiusz Bokowy). Debian package `bluez-alsa-utils` 4.0.0-2, which is what gets installed: Expat (MIT) for all files, per its `/usr/share/doc/bluez-alsa-utils/copyright` | Debian bookworm package 4.0.0-2. Source-build fallback: tag `v4.3.1`, commit `f11569451b98a765adf9abc081632bb013f89f57` | Fetched with apt (online); the `.deb` is in the bundle and installed in the image. |
| [bluez/bluez](https://github.com/bluez/bluez) | Bluetooth stack (`bluetoothd`, `bluetoothctl`), accessed over D-Bus | GPL-2.0 (`COPYING` at `5.66`); libraries LGPL-2.1 (`COPYING.LIB`) | Raspberry Pi bookworm package `5.66-1+rpt1+deb12u2`, as shipped in the base image | Part of the base image. This project only talks to it over D-Bus and does not link it. |
| [RPi-Distro/pi-gen](https://github.com/RPi-Distro/pi-gen) | Optional image builder (`docs/image-build.md`) | BSD 3-clause (`LICENSE`, 2015 Raspberry Pi (Trading) Ltd.) | branch `bookworm-arm64`, `ed270be6b116314973d34ba01715c8e7a700a24e` | Fetched by the person building the image. Not in this repo. |

Versions were checked in `go.sum` and the licence files in the Go module cache; the `v0.2.0` tag commit was checked with the GitHub API.

Debian and Raspberry Pi packages: the bundle's `dist/debs/` holds the pinned kernel (`1:6.12.119-1+rpt1`), `bluez-alsa-utils`, `libasound2-plugins` and the dependencies the base image lacks; the image contains the whole Raspberry Pi OS Lite base. Each package carries its licence in `/usr/share/doc/<package>/copyright`. Several are GPL (for example the Linux kernel, GPL-2.0), so their source must be available to recipients; it is on `deb.debian.org` / `snapshot.debian.org` and `archive.raspberrypi.com` for the exact versions in the bundle `MANIFEST` and image `.manifest`.

## Before passing on

Not done yet, and needed before the image, the bundle or the `.ko` files go to anyone else:

- Source for the GPL and LGPL packages in the exact versions shipped, including the Raspberry Pi kernel, provided with the download or by a written offer. A link to the upstream archives may not be enough [assumed: check with someone who knows GPL compliance].
- Source for the modules: a copy of ipod-gadget at the pinned commit with the patches, instead of a link to GitHub.
- The notices of the Go modules compiled into the app (`oandrew/ipod`, `godbus/dbus`, `logrus`, `golang.org/x/sys`) and of the Go standard library, as files next to the binary. The image and the bundle carry only this repository's `LICENSE` and this file.
- A check of the Raspberry Pi and firmware licences in the base image, and of the Raspberry Pi name and logos.

The head unit sees the Pi as an Apple iPod (USB vendor and product IDs set by ipod-gadget). The "Apple" and "iPod" names belong to their owners.
