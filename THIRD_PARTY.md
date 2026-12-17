# Third-party software

Licence files were read at the pinned ref on 2026-12-17. "Fetched" means the installer downloads it onto the Pi; nothing is copied into this repository or shipped in a release artifact. `deploy/pi-gen/` images would redistribute the Debian and Raspberry Pi packages under their own licences.

| Upstream | Use | Licence | Pinned ref | Redistributed? |
|---|---|---|---|---|
| [oandrew/ipod-gadget](https://github.com/oandrew/ipod-gadget) | Kernel modules `g_ipod_audio`, `g_ipod_hid`, `g_ipod_gadget` | MIT for the repository (`LICENSE`, 2017 Andrew Onyshchuk); the module sources declare `MODULE_LICENSE("GPL")`, so the built `.ko` files are GPL | `ece6b7b0b29dacb7be0cf9f6436fc390892969e8` | Fetched at install and built locally. Not in this repo. An image would carry the built modules, which needs the GPL source offer: the pinned SHA is that source. |
| [oandrew/ipod](https://github.com/oandrew/ipod) | iAP protocol library (Go) | MIT (`LICENSE`, 2021 Andrew Onyshchuk) | Not in `go.mod` at the time of writing. Default branch head seen: `3762132cc9ad94c5301dddb9365a923350e0020f`. The Go stream must pin the exact ref it uses. | If code is vendored or ported into this repo, keep its copyright and MIT notice. |
| [arkq/bluez-alsa](https://github.com/arkq/bluez-alsa) | A2DP sink daemon and `bluealsa-aplay` | MIT (`LICENSE` at `v4.3.1`, 2016-2023 Arkadiusz Bokowy). Debian package `bluez-alsa-utils` 4.0.0-2 is what is installed; [assumed: same licence, check `/usr/share/doc/bluez-alsa-utils/copyright` on the Pi] | Debian bookworm package 4.0.0-2. Source-build fallback: tag `v4.3.1`, commit `f11569451b98a765adf9abc081632bb013f89f57` | Fetched with apt. |
| [bluez/bluez](https://github.com/bluez/bluez) | Bluetooth stack (`bluetoothd`, `bluetoothctl`), accessed over D-Bus | GPL-2.0 (`COPYING` at `5.66`); libraries LGPL-2.1 (`COPYING.LIB`) | Debian bookworm package 5.66-1+deb12u2 | Fetched with apt. This project only talks to it over D-Bus and does not link it. |
| [RPi-Distro/pi-gen](https://github.com/RPi-Distro/pi-gen) | Optional image builder (`docs/image-build.md`) | BSD 3-clause (`LICENSE`, 2015 Raspberry Pi (Trading) Ltd.) | branch `bookworm-arm64`, `ed270be6b116314973d34ba01715c8e7a700a24e` | Fetched by the person building the image. Not in this repo. |

Go module dependencies (for example `github.com/godbus/dbus/v5`) are listed in `go.mod`; their licences are the Go stream's to review and are not covered here.

The head unit sees the Pi as an Apple iPod (USB vendor and product IDs set by ipod-gadget). The "Apple" and "iPod" names belong to their owners.
