# Release readiness: v0.1.0-rc1

Status on 2026-12-19. This is a candidate for the first hardware test on 2026-12-22/23, not a tested product. This commit holds the changes made after cf0c738, tested before they were committed. Nothing has run on a Raspberry Pi, with an iPhone or in the car.

Automated results: [TEST_RESULTS.md](TEST_RESULTS.md). History: [PROGRESS.md](PROGRESS.md).

## What was fixed since cf0c738

| Defect | Effect |
|---|---|
| Gadget bind errors ignored (patches 0001 to 0003) | kernel panic when the head unit selected an incomplete configuration |
| Missed USB audio packets ended the stream for good (patch 0004) | silence until the car reselected the stream |
| Player service ran as a dynamic user that D-Bus rejects | no audio at all in a test in a VM; not seen on a Pi |
| Car not taking audio at 44.1 kHz | in a test in a VM the player stayed silent for good after one stall; not seen on a Pi |
| No restart after a bluealsa or bluetoothd crash | no audio until a manual restart |
| HID replies stalled when a write overlapped a read | answers to the head unit delayed or lost |
| Long track titles sent with the wrong HID report | long titles not delivered correctly |
| Session state kept after unplug | stale state after replugging |
| `SetUIMode` ignored | the head unit's UI mode request had no effect |
| Wrong player followed after an app switch | track and controls from the wrong player |
| First trace evicted by restarts | the first session's trace lost |
| Every paired device trusted | any paired device could reconnect on its own |
| Installer succeeded without a binary or with mismatched modules | a broken install reported as good |
| DKMS built unpatched modules | an online install would have kept the panic and the silence |

## Artifacts

| File | SHA-256 |
|---|---|
| `dist/jaguarconnect-v0.1.0-rc1-arm64.img.xz` | filled by the release build |
| `dist/jaguarconnect-linux-arm64` | filled by the release build |
| `dist/jaguarconnect-install.tar.gz` | filled by the release build |
| `dist/SHA256SUMS` | written by `deploy/release.sh` |
| `dist/manifest.json` | written by `deploy/release.sh` |

`dist/` holds an `-rc1-dev` bundle, `manifest.json` and `SHA256SUMS` (commit cf0c738, `dirty: true`), the arm64 binary, `modules/` and an unused `jaguarconnect` binary. `dist/old/` holds an earlier `-rc1-dev` bundle and image, also dirty. `deploy/release.sh` moves the image, its `.sha256` and `.manifest`, the bundle and its `.sha256`, `SHA256SUMS` and `manifest.json` from `dist/` to `dist/old/`, replacing files of the same name there. It leaves `modules/` and the stray binary, and `make build-arm64` rebuilds the arm64 binary. After the release build, `jaguarconnect --version` must show `vcs.modified=false` and the image `.manifest` must show `dirty=0` ([docs/image-build.md](docs/image-build.md)).

## Kernel and modules

From `dist/modules/6.12.119+rpt-rpi-v8/BUILDINFO` (patched modules):

| Item | Value |
|---|---|
| Kernel | `6.12.119+rpt-rpi-v8`, `linux-image-6.12.119+rpt-rpi-v8` 1:6.12.119-1+rpt1, held with `apt-mark hold` |
| vermagic | `6.12.119+rpt-rpi-v8 SMP preempt mod_unload modversions aarch64` |
| Compiler | gcc-12 12.2.0-14+deb12u1, the kernel's own |
| ipod-gadget | `ece6b7b0b29dacb7be0cf9f6436fc390892969e8` |
| Patch 0001 | `369e9effd3f1540eb149e076daa613cbf3f5af823fc2f374075b296c636b8534` |
| Patch 0002 | `2156c03f0d4fd95fcca0cadec89cd2ac33c084d3821c31e1a1a6674b5f7563b6` |
| Patch 0003 | `17d8658e3ae07dc30b35c3b863b5a44a496ed819045f0f41d4bd0d7c6e55d6a4` |
| Patch 0004 | `52ca9c24369276e5a18719f2f25cee46bfea3ba274c0e5c5d2e76072705251f5` |
| `g_ipod_audio.ko` | `f53f1b96f5700778de8d5f2a6cd93a40f4b6a073cbee06e95cb63cd7bfd93074` |
| `g_ipod_hid.ko` | `02264cda31b9945589bd3e5d1617f19fc3ea74b840c78c57914d49052733a522` |
| `g_ipod_gadget.ko` | `f2898e1d3a785bfac67ae0b096add254319a902ed9567bb04422273b578c57a2` |

The patches are described in [deploy/kernel/patches/README.md](deploy/kernel/patches/README.md). The modules load only into this kernel; a kernel upgrade means new pins and a rebuild. Any module, bundle or image built before these hashes needs a rebuild.

## Test status

Scope: automated, on the VM. Details: [TEST_RESULTS.md](TEST_RESULTS.md).

| Area | Result |
|---|---|
| Go lint, tests with `-race`, fuzz, govulncheck, arm64 suite under qemu (136/136) | PASS |
| Deployment scripts (`deploy/test/`), version and BUILDINFO checks, `actionlint` | PASS |
| Kernel patches apply with `--fuzz=0`; virtual USB with KASAN and kmemleak (88 PASS, 0 FAIL) | PASS |
| Audio: offline, real-time loopback, service lifecycle in a QEMU guest | PASS |
| `shellcheck` and `bash -n` on the new scripts | PASS, run again after staging |
| Offline bundle through `deploy/release.sh` | BLOCKED: disk space (needs 3000 MiB, 1992 MiB free) |
| Image build and inspection on the current tree | NOT TESTED |
| GitHub workflows | NOT TESTED on GitHub |
| Real USB audio over dwc2, `go test -race` on arm64 | BLOCKED on the VM; NOT TESTED on hardware |

Hardware compatibility, kept apart from the above: Pi, dwc2, iPhone, Jaguar head unit, macOS and Raspberry Pi Imager are all NOT TESTED.

Reviews: Go application, findings fixed. Kernel patches, diagnostics and runbook: review finished, all findings fixed. Pairing scripts, installer, services, audio and CI: not reviewed; the review stopped before it produced findings and is still open.

## Known limitations and risks

- **Head unit acceptance and authentication are unknown.** If the Jaguar requires iPod authentication, iAP stops after request 0x1A or 0x1D. The project answers with ACK 0x02 and does not work around it. The stop rules are in [HARDWARE_DAY.md](HARDWARE_DAY.md). An iAP2-only head unit is out of reach.
- **Upstream race in the audio driver's stop path.** `ipod_audio_stop()` can free a request whose completion is running on another CPU ([test/results/usb-virtual.md](test/results/usb-virtual.md), "Known and not fixed"). Before restarting services, pause the phone and change the source (rule 7 in [HARDWARE_DAY.md](HARDWARE_DAY.md)).
- **Database browsing** answers one placeholder record ([ARCHITECTURE.md](ARCHITECTURE.md)).
- **Delay.** Sound lags the phone by about 0.6 to 1 s plus Bluetooth buffering.
- **Power cuts** can lose the last seconds of a trace.
- **Pi USB power from the car** is unknown. Power the Pi from one port only ([COMPATIBILITY.md](COMPATIBILITY.md)).
- **Other upstream issues** are not fixed; see the same section of the virtual USB results.
- **mDNS on a phone hotspot** may not resolve `jaguarconnect.local` ([TROUBLESHOOTING.md](TROUBLESHOOTING.md)).

## Open decisions for you

1. **Third-party redistribution.** The image and the bundle stay private until the obligations in [THIRD_PARTY.md](THIRD_PARTY.md) are met: GPL source for the kernel, the packages and the patched modules, and the notices of the Go modules. This is not legal advice.
2. **CI uploads the arm64 binary without those notices.** `ci.yml` uploads `jaguarconnect-linux-arm64` as an artifact. Add the notices, or accept it.
3. **libasound2-plugins.** It gives `speexrate_medium`, the better resampler for 48 kHz streams, at the cost of extra packages. Without it `asound.conf` falls back to `linear`.
4. **Newer base image.** The release pins Raspberry Pi OS Lite 2025-05-13. A newer image means a new kernel pin, a module rebuild and every test again.

## Commands for you

You run these. Free at least 5000 MiB of disk first (`deploy/release.sh` stops otherwise).

1. Commit with your own account.
2. Register the arm64 handler (privileged, lasts until reboot):
   `docker run --privileged --rm tonistiigi/binfmt:qemu-v10.2.3@sha256:400a4873b838d1b89194d982c45e5fb3cda4593fbfd7e08a02e76b03b21166f0 --install arm64`
3. Release build from the clean commit:
   `deploy/release.sh`
4. Check:
   `cd dist && sha256sum -c SHA256SUMS`, then `deploy/image/inspect-image.sh dist/jaguarconnect-v0.1.0-rc1-arm64.img.xz`. Copy the hashes into the artifact table above.
5. Flash the SD card with Raspberry Pi Imager ([INSTALLATION.md](INSTALLATION.md) section 1; for Imager 2.x run `python3 deploy/image/imager-manifest.py <image.img.xz>` first).
6. Push when you decide: `git push`. Workflows run only then; `image.yml` is started by hand.

Hardware-day steps: [HARDWARE_DAY.md](HARDWARE_DAY.md).
