# Progress

## Current status (2026-12-19)

This commit holds the changes made after cf0c738, tested before they were committed. v0.1.0-rc1 is built from it. First hardware test: 2026-12-22/23. Departure: 2026-12-24 03:00. Nothing has run on a Pi, with an iPhone or in the car.

- What was fixed, the module and patch hashes, known limitations, and the commands that need you: [RELEASE_READINESS.md](RELEASE_READINESS.md).
- What passed, what is BLOCKED and what is NOT TESTED: [TEST_RESULTS.md](TEST_RESULTS.md).

### Done

- Regression run of 2026-12-18, with the script and Go checks repeated on 2026-12-19, on the tree before it was committed: lint, vet, staticcheck, govulncheck, race tests, fuzz, arm64 suite under qemu, deployment scripts, BUILDINFO against patches and pins, audio, virtual USB. All PASS ([TEST_RESULTS.md](TEST_RESULTS.md)).
- Four ipod-gadget patches ([deploy/kernel/patches/README.md](deploy/kernel/patches/README.md)): failed binds no longer panic the kernel (0001 to 0003); missed USB audio packets no longer end the stream (0004).
- Audio service fixes (user, silence after a stall, restarts after bluealsa or bluetoothd crashes), proved in a QEMU guest with the real player and gadget driver ([test/results/audio-realtime.md](test/results/audio-realtime.md)).
- iAP and BlueZ fixes in the Go application, reviewed; findings fixed.
- Installer, image and bundle checks: stale or mismatched inputs are refused; modules are patched everywhere, DKMS included.
- Workflows `ci.yml` and `image.yml`, checked with `actionlint` only.

### Not done

- Commit, then the release build with `deploy/release.sh`. The offline bundle step was BLOCKED by disk space (needs 3000 MiB, 1992 MiB free; the full build with the image needs 5000 MiB).
- Image build and inspection on the current tree: NOT TESTED.
- Independent review of the pairing scripts, installer, services, audio and CI: not completed; still open. The review of the kernel patches, diagnostics and runbook is finished and all its findings are fixed.
- The workflows have not run on GitHub.
- All hardware: dwc2, Pi, iPhone, Jaguar, macOS, Raspberry Pi Imager.

## Next

Before hardware day:

1. Commit, then run `deploy/release.sh` from the clean commit. `jaguarconnect --version` must show `vcs.modified=false`. Commands: [RELEASE_READINESS.md](RELEASE_READINESS.md).
2. Decide the open questions in RELEASE_READINESS.md: redistribution, notices in CI artifacts, `libasound2-plugins`, base image.

Hardware day (2026-12-22/23), details in [HARDWARE_DAY.md](HARDWARE_DAY.md):

1. Start with `--trace-dir`; keep every trace from the car.
2. Check the link stages in the UI (`ssh -L 8080:127.0.0.1:8080`) in order: device exists, open, host connected, configured, iAP active, audio streaming. Stop at the first one that stays false.
3. From the trace, record which lingoes and commands the head unit sends. Add the trace to `internal/iap/testdata/` and a replay test.
4. Record each result in [TEST_RESULTS.md](TEST_RESULTS.md), section 3, and in [COMPATIBILITY.md](COMPATIBILITY.md).
5. Decide on the evening of 12-23 what travels ([HARDWARE_DAY.md](HARDWARE_DAY.md), decision point).

## Open risks

- Head-unit acceptance and authentication are unknown. Authentication requests get ACK 0x02 and are never forged; the stop rules are in [HARDWARE_DAY.md](HARDWARE_DAY.md). An iAP2-only head unit is out of reach.
- Upstream race in the audio driver's stop path: pause and change source before restarting services.
- Display Remote is not implemented (ACK `0x04`). Database browsing answers one placeholder record.
- Unverified constants: 127-byte strings, software version 7.1.2, lingo options 0 (upstream advertises `0x63DEF73FF`).
- Notifications go out only in extended UI mode, as Rockbox does.
- Some head units are reported to need a specific USB product ID (bt2iap notes); that is a gadget module parameter.
- Sound lags the phone by about 0.6 to 1 s plus Bluetooth buffering. A power cut can lose the last seconds of a trace. USB power from the car is unknown.
- The image and the bundle stay private until [THIRD_PARTY.md](THIRD_PARTY.md) is resolved.

## History

- 2026-12-18, with the script and Go checks repeated on 2026-12-19: regression run on the tree before it was committed; patch 0004 and the audio-service fixes added to the tested set.
- 2026-12-18: iPod-authentication requests refused with ACK 0x02 and logged by stage and direction; unsupported Extended Remote commands refused; traces capped at 64 MiB in total and 16 MiB per file; virtual USB test with `dummy_hcd`; reproducible modules for `6.12.119+rpt-rpi-v8`; real-time audio loopback tests and the 20 ms period fix for 48 kHz; image build, offline bundle and installer.
- 2026-12-17: Go application (BlueZ client, iAP session on oandrew/ipod v0.2.0, `/dev/iap0` reopen loop, USB link stages, traces, web UI, `--sim`); acceptance criteria A to E of [PLAN.md](PLAN.md); `ci.yml`.
