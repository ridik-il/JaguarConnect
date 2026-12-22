# Progress

## Current status (2026-12-20)

This tree holds the changes made after cf0c738, tested before they were committed. v0.1.0-rc1 is not built from it yet. First hardware test: 2026-12-22/23. Departure: 2026-12-24 03:00. Nothing has run on a Pi, with an iPhone or in the car. Images and bundles built before this work must not be used.

- What was fixed, the module and patch hashes, known limitations, and the commands that need you: [RELEASE_READINESS.md](RELEASE_READINESS.md).
- What passed, what is BLOCKED, OPEN and NOT TESTED: [TEST_RESULTS.md](TEST_RESULTS.md).

### Done

- Regression run of 2026-12-20: lint, vet, staticcheck, govulncheck, race tests, fuzz, arm64 suite under qemu (172/172), deployment scripts, kernel patches, audio, virtual USB, service lifecycle with the real app. All PASS except the soak (OPEN, below). The first lifecycle run ended in a guest kernel panic at boot, the second passed ([TEST_RESULTS.md](TEST_RESULTS.md)).
- Eight ipod-gadget patches ([deploy/kernel/patches/README.md](deploy/kernel/patches/README.md)): failed binds no longer panic the kernel (0001 to 0003); missed packets no longer end the stream (0004); a failed start and a stop during a completion are safe (0005 to 0007); packet counters (0008).
- Digital audio negotiation after accessory authentication, repeated for each new track; USB suspend keeps the session; the facts of the session are in `.player.headUnit` of `/api/state`; choosing a phone disconnects the others; diagnostics stages 10 to 12 use current facts only.
- The installer refuses the backup layout of commit cf0c738.
- Audio service fixes, proved in a QEMU guest with the real app, player and gadget driver ([test/results/audio-realtime.md](test/results/audio-realtime.md)).
- CI fix for the `audio-lifecycle` job after run 50521874895 (a false alarm from an AMD notice in the guest log).
- Offline bundle built from a dirty tree: PASS. It is not a release.

### Not done

- Soak: OPEN. A 35 minute race-build run gave 18,709 presses without failures, but the app's RSS rose from 31 to 123 MB. Under investigation.
- Commit, then the release build with `deploy/release.sh`. Installing the real bundle and building and inspecting the image: NOT TESTED.
- Independent review of the installer, pairing scripts, diagnostics and CI changes: none yet.
- The CI fix has not run on GitHub.
- All hardware: dwc2, Pi, iPhone, Jaguar, macOS, Raspberry Pi Imager.

## Next

Before hardware day:

1. Settle the soak finding, commit, then run `deploy/release.sh` from the clean commit. `jaguarconnect --version` must show `vcs.modified=false`. Commands: [RELEASE_READINESS.md](RELEASE_READINESS.md).
2. Decide the open questions in RELEASE_READINESS.md: redistribution, notices in CI artifacts, `libasound2-plugins`, base image.

Hardware day (2026-12-22/23), details in [HARDWARE_DAY.md](HARDWARE_DAY.md):

1. Start with `--trace-dir`; keep every trace from the car.
2. Check first whether the log reaches `iap: digital audio: head unit acknowledged 44100 Hz`, then skip several tracks.
3. Check the link stages in the UI (`ssh -L 8080:127.0.0.1:8080`) in order: device exists, open, host connected, configured, iAP active, audio streaming. Stop at the first one that stays false.
4. From the trace, record which lingoes and commands the head unit sends. Add the trace to `internal/iap/testdata/` and a replay test.
5. Record each result in [TEST_RESULTS.md](TEST_RESULTS.md), section 3, and in [COMPATIBILITY.md](COMPATIBILITY.md).
6. Decide on the evening of 12-23 what travels ([HARDWARE_DAY.md](HARDWARE_DAY.md), decision point).

## Open risks

- Head-unit acceptance and authentication are unknown. Authentication requests get ACK 0x02 and are never forged; the stop rules are in [HARDWARE_DAY.md](HARDWARE_DAY.md). An iAP2-only head unit is out of reach.
- Upstream race in the audio driver's stop path is fixed by patch 0005 in virtual USB tests only (injected faults); on dwc2 it is NOT TESTED. Pause and change source before restarting services anyway.
- Never unload the modules by hand while the app runs.
- The car may leave a short gap at track changes, because the sample rate is announced for each track. If the phone sends title and artist separately, that counts as two tracks.
- Sound after a USB suspend may need a source change.
- Display Remote 1.5 is answered from the player state, as Rockbox does (since 2026-12-22; the Jaguar asked for it). Database browsing answers one placeholder record.
- Unverified constants: 127-byte strings, software version 7.1.2, lingo options 0 (upstream advertises `0x63DEF73FF`).
- Extended Remote notifications go out only in extended UI mode, Display Remote events in any mode, as Rockbox does.
- Some head units are reported to need a specific USB product ID (bt2iap notes); that is a gadget module parameter.
- Sound lags the phone by about 0.6 to 1 s plus Bluetooth buffering. A power cut can lose the last seconds of a trace. USB power from the car is unknown.
- The image and the bundle stay private until [THIRD_PARTY.md](THIRD_PARTY.md) is resolved.

## History

- 2026-12-20: regression run on the tree before it was committed; patches 0005 to 0008, digital audio negotiation per track, session facts in `/api/state`, lifecycle test with the real app.
- 2026-12-18, with the script and Go checks repeated on 2026-12-19: regression run on the tree before it was committed; patch 0004 and the audio-service fixes added to the tested set.
- 2026-12-18: iPod-authentication requests refused with ACK 0x02 and logged by stage and direction; unsupported Extended Remote commands refused; traces capped at 64 MiB in total and 16 MiB per file; virtual USB test with `dummy_hcd`; reproducible modules for `6.12.119+rpt-rpi-v8`; real-time audio loopback tests and the 20 ms period fix for 48 kHz; image build, offline bundle and installer.
- 2026-12-17: Go application (BlueZ client, iAP session on oandrew/ipod v0.2.0, `/dev/iap0` reopen loop, USB link stages, traces, web UI, `--sim`); acceptance criteria A to E of [PLAN.md](PLAN.md); `ci.yml`.
