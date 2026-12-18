# Release readiness: v0.1.0-rc1

Status on 2026-12-18. This is a candidate for the first hardware test on 2026-12-22/23, not a tested product. No part of it has run on a Raspberry Pi or in the car.

## Release-ready

- The Go application: BlueZ media player to iAP bridge, USB link stages, traces, diagnostic UI, `--sim`, `--version`. All automated checks pass ([TEST_RESULTS.md](TEST_RESULTS.md), section 1).
- iPod authentication policy: requests are refused with ACK 0x02; no certificate or signature is ever sent; every step is logged with stage and direction ([docs/research/authentication.md](docs/research/authentication.md)).
- ipod-gadget kernel modules, prebuilt and reproducible for the pinned kernel.
- The image build, the offline bundle and the installer, with dry-run, rollback and uninstall ([INSTALLATION.md](INSTALLATION.md), [docs/image-build.md](docs/image-build.md)).
- The audio configuration, validated on a loopback card for 44.1 and 48 kHz sources.
- The hardware-day runbook ([HARDWARE_DAY.md](HARDWARE_DAY.md)).

## Artifacts

| File | SHA-256 |
|---|---|
| `dist/jaguarconnect-v0.1.0-rc1-arm64.img.xz` | filled at final build |
| `dist/jaguarconnect-linux-arm64` | filled at final build |
| `dist/jaguarconnect-install.tar.gz` | filled at final build |
| `dist/SHA256SUMS` | written by `deploy/release.sh` |
| `dist/manifest.json` | filled at final build |

The final build step is `deploy/release.sh`, run from a clean commit. It builds the binary, the bundle and the image, then writes `dist/SHA256SUMS` (binary, bundle, image) and `dist/manifest.json` (from the image `.manifest`); see docs/image-build.md. `jaguarconnect --version` must then show `vcs.modified=false`, and the image `.manifest` must show `dirty=0`. Today `dist/` holds only a `-rc1-dev` image and bundle, built from an uncommitted tree.

## Kernel and modules

From `dist/modules/6.12.119+rpt-rpi-v8/BUILDINFO`:

| Item | Value |
|---|---|
| Kernel | `6.12.119+rpt-rpi-v8` (`linux-image-6.12.119+rpt-rpi-v8` 1:6.12.119-1+rpt1), held with `apt-mark hold` |
| vermagic | `6.12.119+rpt-rpi-v8 SMP preempt mod_unload modversions aarch64` |
| Compiler | gcc-12 12.2.0-14+deb12u1, the same as the kernel's |
| ipod-gadget | `ece6b7b0b29dacb7be0cf9f6436fc390892969e8`, no patches |
| `g_ipod_audio.ko` | `7ce3e5ade4de3b4454447605a64a05a15db762fc3379109a34370f1637fe8b4e` |
| `g_ipod_hid.ko` | `5f9eedb4be530ca078cfc3b82b9f1bda799f5ee4b2ef7e9813157387c77b6196` |
| `g_ipod_gadget.ko` | `6b1cf1db1652b772a8bba9c1f8a791620437a8fb6f3c8cf5c5f2923402919941` |

The modules load only into this kernel. A kernel upgrade means new pins and a rebuild.

## Test status

| Category | Status |
|---|---|
| Go unit, integration, end to end, race, golden bytes, fuzz | passed |
| Lint, staticcheck, govulncheck | passed |
| arm64 test suite and `--sim` under qemu | passed (no `-race`) |
| Kernel modules: vermagic and symbol checks | passed |
| Audio: offline conversion and real-time loopback, 601 s sustained | passed |
| Deployment scripts (`deploy/test/run.sh`, 56/56) and image inspection | passed |
| Virtual USB (`dummy_hcd`, Debian 13 kernel 6.12.122): module build, load order, `05ac:1297` with 2 configurations | partly validated; audio and the configuration-2 HID path not testable |
| Hardware | pending |

Details and commands: [TEST_RESULTS.md](TEST_RESULTS.md).

## Blocked tests

- UAC1 audio and the configuration-2 HID path over `dummy_hcd`: `dummy_hcd` has no isochronous support, so the audio function cannot bind there ([test/results/usb-virtual.md](test/results/usb-virtual.md)). First real test is on the Pi.
- `go test -race` on arm64: needs an aarch64 C cross-compiler. Run `make race` on the Pi.
- Image boot: no emulator for the Pi Zero 2 W boot path. First boot happens on hardware day.

## Known risks

- **Head-unit authentication.** If the Jaguar requires iPod authentication, iAP stops after 0x1A or 0x1D. The project will not work around it. Nothing published says whether the XF X250 facelift requires it.
- **iAP2.** An iAP2-only head unit is out of reach. The handbook lists iPod Classic and nano, which suggests iAP1 support [assumed].
- **48 kHz drift fix unverified on the Pi.** The 20 ms period setting is validated on a loopback card only. The actual `hw_params` on iPodUSB and dropouts over a 30-minute drive must be checked.
- **ipod-gadget ignores a failed audio bind (upstream, not patched).** `ipod_config_bind()` ignores the return value of `usb_add_function()` for the audio function. A failed audio bind leaves a HID-only configuration 2, and selecting that configuration panicked `composite_setup` in the VM. A head unit that selects it could crash the Pi's gadget stack [assumed]. Bench check before the car: `aplay -l` must list `iPodUSB` ([HARDWARE_DAY.md](HARDWARE_DAY.md)).
- **Power and backfeed.** Power the Pi from one port only. With both ports powered, the higher supply feeds the lower one, including back into the car's USB port ([COMPATIBILITY.md](COMPATIBILITY.md), Power). The current the car port can supply is unknown.
- **mDNS on a phone hotspot.** Some hotspots block mDNS or isolate clients, so `jaguarconnect.local` may not resolve. Use the address from the hotspot's client list ([TROUBLESHOOTING.md](TROUBLESHOOTING.md)).

## Open decisions for you

1. **GPL source if the image is published.** The image redistributes Raspberry Pi OS and Debian packages, many under the GPL (the Linux kernel is GPL-2.0), and the ipod-gadget modules, which declare `MODULE_LICENSE("GPL")`. GPL-2.0 section 3 allows distributing the binaries only if you also do one of three things:
   - ship the complete corresponding source with them;
   - include a written offer, valid for at least three years, to give any third party the source for no more than the cost of copying it;
   - pass on the source offer you received yourself. This is allowed only for noncommercial distribution of binaries you got with such an offer.

   Section 3 also says that offering the source "from the same place" as the binaries counts as distributing it. Raspberry Pi OS also ships GPL-3.0 packages. GPL-3.0 section 6 allows conveying object code "provided that you also convey the machine-readable Corresponding Source under the terms of this License", in one of five listed ways; option 6d covers a download site: "offer equivalent access to the Corresponding Source in the same way through the same place at no further charge". THIRD_PARTY.md points to the upstream archives and marks that as an assumption. The bundle has the same question for its `.deb` files and modules. This is a summary of the licence text, not legal advice. Options: publish a source archive next to the image; keep the image private and publish only the repository; or get advice.
2. **libasound2-plugins.** It provides `speexrate_medium`, the better-quality resampler for 48 kHz streams, at the cost of extra packages in the image and bundle. Without it, `asound.conf` falls back to ALSA's built-in `linear` converter, which played 48 kHz correctly in the tests but has lower quality.
3. **Newer base image.** The release pins Raspberry Pi OS Lite 2025-05-13. A 2026-12-16 Bookworm image exists ("Legacy" in Imager) and has not been evaluated. Moving to it means a new kernel pin, a module rebuild and a re-run of every test.

## Commands that need your approval

These are run by you, not by an agent: flashing the SD card, every `sudo` command on the Pi, registering the binfmt handler and running the privileged image build (`docker run --privileged`), loading kernel modules on the VM, and `git commit`, `git tag` and `git push`. The steps are in [INSTALLATION.md](INSTALLATION.md), [docs/image-build.md](docs/image-build.md) and [HARDWARE_DAY.md](HARDWARE_DAY.md).
