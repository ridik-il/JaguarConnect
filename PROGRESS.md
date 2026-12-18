# Progress

## Current status (2026-12-18)

v0.1.0-rc1 is a release candidate for the first hardware test on 2026-12-22/23. Every automated test passes; nothing has run on a Pi or in the car. Summary, artifacts, risks and open decisions: [RELEASE_READINESS.md](RELEASE_READINESS.md).

Before hardware day:

1. Commit the staged tree, then run `deploy/release.sh` from the clean commit. It builds the binary, bundle and image (`dist/jaguarconnect-v0.1.0-rc1-arm64.img.xz`) and writes `dist/SHA256SUMS` and `dist/manifest.json`. `jaguarconnect --version` must show `vcs.modified=false`.
2. Decide the open questions in RELEASE_READINESS.md (GPL source, libasound2-plugins, base image).

Also done on 2026-12-18: virtual USB test with `dummy_hcd` (module build, load order and enumeration validated; audio not testable there; upstream failed-audio-bind issue found, see [test/results/usb-virtual.md](test/results/usb-virtual.md)); `--version` flag and startup line from the Go build info; arm64 test suite and simulator under qemu; reproducible ipod-gadget modules for `6.12.119+rpt-rpi-v8`; real-time audio loopback tests and the 20 ms period fix for 48 kHz; image build, offline bundle and installer (56/56 shell tests).

## 2026-12-18

- iPod-authentication requests (0x1A, 0x1D) now get ACK 0x02 (failed). Before, the upstream handler failed to encode a 0x1B and copied the head unit's challenge back as a 0x1E "signature". No 0x1B or 0x1E is sent on any path now.
- Authentication steps are logged with stage and direction, per docs/research/authentication.md. Host rejections, disconnects after an authentication step, the iAP2 detect and unknown lingoes each have their own log line.
- Extended Remote commands we cannot carry out get ACK 0x02 instead of a false success or no reply. PlayCurrentSelection maps to Play.
- The simulator sends Simple Remote buttons as well as Extended Remote PlayControl.
- Traces are capped at 64 MiB (newest 4 files of 16 MiB).

## 2026-12-17

Done, on the VM only:

- Go application: BlueZ client, iAP session on oandrew/ipod v0.2.0, `/dev/iap0` reopen loop, USB link stages, trace files, web UI, `--sim`.
- Acceptance criteria A–E from [PLAN.md](PLAN.md): all automated items pass. `dummy_hcd` skipped (kernel option unset, no passwordless sudo).
- CI workflow (`.github/workflows/ci.yml`): lint, test with fuzz, govulncheck, arm64 build. Actions pinned by commit. Not yet run on GitHub.
- Results with commands and output: [TEST_RESULTS.md](TEST_RESULTS.md).

Not done:

- Anything on hardware. Every hardware test is pending.
- The binary has not run on arm64 (no qemu on the VM).

## Next: hardware day (2026-12-22/23)

1. Start with `--trace-dir`; keep every trace from the car.
2. Check the link stages in the UI (`ssh -L 8080:127.0.0.1:8080`) in order: device exists, open, host connected, configured, iAP active, audio streaming. Stop at the first one that stays false.
3. From the trace, record which lingoes and commands the head unit sends. Add the trace to `internal/iap/testdata/` and a replay test.
4. Record each result in TEST_RESULTS.md under "Pending — hardware" and in COMPATIBILITY.md.

## Open risks

- The head unit may require iPod authentication. We answer it with ACK 0x02 and will not forge it. That would end the iAP path; record it as a compatibility limit.
- The head unit may use Display Remote (not implemented, refused with ACK `0x04`) or Extended Remote database browsing (upstream placeholders).
- Unverified constants: 127-byte strings, software version 7.1.2, lingo options 0 (upstream advertises `0x63DEF73FF`).
- Notifications go out only in extended UI mode, as Rockbox does. A head unit that polls in standard mode still gets answers but no pushes.
- Some head units are reported to need a specific USB product ID (bt2iap notes). That is a gadget module parameter in the deployment stream.
