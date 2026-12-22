# Plan

Goal: a Raspberry Pi Zero 2 W in a 2014 Jaguar XF appears to the head unit as an iPod on USB. It shows the iPhone's Bluetooth track metadata and playback time, plays its audio, and passes steering-wheel controls back to the phone. Hardware testing is on 2026-12-22/23.

Detailed plan and design for the Go application: [docs/plans/bridge-prototype.md](docs/plans/bridge-prototype.md), [docs/design/bridge-prototype.md](docs/design/bridge-prototype.md). Deployment (image, installer, systemd, audio routing) is a separate stream: [INSTALLATION.md](INSTALLATION.md).

Priority: Bluetooth→USB audio, metadata, playback time, steering-wheel controls, protocol correctness, deployment readiness. The simulator UI comes last and stays plain.

## Acceptance criteria

Status: done means the check exists and passes on the VM (regression run of 2026-12-18, with the script and Go checks repeated on 2026-12-19, [TEST_RESULTS.md](TEST_RESULTS.md)). Nothing here is verified on hardware.

### Base

| Criterion | Status |
|---|---|
| `go test -race ./...`: metadata sync, Unicode (emoji, CJK, UTF-8-safe truncation), position/duration, play/pause, next/previous, player disappear/reappear, `/dev/iap0` close/reopen, app restart, malformed iAP packets and D-Bus values | done (automated) |
| D-Bus tests use a fake `MediaPlayer1` on a private dbus-daemon | done |
| Trace replay with oandrew fixtures where they exist | none exist upstream; replay uses a trace recorded from `--sim` |
| golangci-lint, staticcheck, govulncheck clean | done |
| arm64 build | done; the arm64 test suite passes under qemu, 136/136 (no real arm64 host) |
| `jaguarconnect --sim` serves the UI, checked with curl | done |
| TEST_RESULTS.md separates automated from hardware (NOT TESTED) | done |

### A. USB lifecycle

| Criterion | Status |
|---|---|
| Separate stages: device exists, opened, host connected, configured, iAP established, audio streaming | done (`player.Link`, `TestLinkStagesAreSeparate`) |
| UDC state from `/sys/class/udc/*/state` | done |
| Audio streaming from `/proc/asound/iPodUSB/pcm0p/sub0/status` (`RUNNING` and `hw_ptr` advancing), not from `audio.Start` | done |
| Blocking `/dev/iap0` I/O interruptible by cancellation (ipod-gadget implements `.poll`) | done (`TestCancelInterruptsBlockedRead`, FIFO stand-in) |
| Clean shutdown, close, reopen, goroutine cleanup | done (`TestRunDeviceReopensAfterCloseAndTraces`, leak check; SIGTERM exit 0 checked by hand) |

### B. Protocol

| Criterion | Status |
|---|---|
| One writer, race test | done (`TestWritesDoNotInterleave`) |
| Fragmented reports, several packets per report, partial writes, malformed lengths, bad checksums, unknown lingo/commands, disconnect mid-packet | done |
| Golden bytes for every response and notification written here, with evidence (Rockbox `apps/iap`) | done (`TestGoldenPlayStatus`, `TestGoldenResponses`, `TestNotificationsGolden`) |
| Bounded fuzz, results recorded | done (`make fuzz`, TEST_RESULTS.md) |
| Index, count and metadata consistent | done (`TestIndexAndCountFollowTrackChanges`, `TestQueueIsEmptyWithoutPlayer`) |
| No unimplemented lingoes or capabilities advertised | done (Display Remote implemented and advertised since 2026-12-22, lingo options 0) |
| ARCHITECTURE.md lists implemented responses apart from upstream placeholders | done |
| No forged authentication data: 0x1A/0x1D get ACK 0x02, 0x1B/0x1E never sent | done (`TestIPodAuthenticationIsRefused`, `TestNoPathSendsIPodAuthenticationData`) |
| Authentication stages logged with direction; rejection told apart from disconnect; iAP2 detect and unknown lingoes logged | done (docs/research/authentication.md tests 1-3) |
| No ACK success for commands we do not carry out | done (`TestUnsupportedExtendedCommandsAreRefused`) |

### C. BlueZ

| Criterion | Status |
|---|---|
| Player of the active connected A2DP source, prefer `Status=playing` | done (`TestClientFollowsActiveA2DPSource`) |
| InterfacesRemoved, invalidated properties, stale signals from a replaced player | done |
| Repeated metadata: use `TrackNumber`; limit documented | done (ARCHITECTURE.md) |
| Bus-reconnect tests separate from phone-reconnect tests | done |
| Pairing and trust tests | deployment stream (`deploy/test/run.sh`) |
| `MediaControl1` fallback only without `MediaPlayer1`, doc cited | done (BlueZ 5.66 media-api.txt) |

### D. End-to-end simulator

| Criterion | Status |
|---|---|
| Path through iAP bytes, real handler, real BlueZ client, private D-Bus, fake player, display decoded from bytes | done (`TestEndToEnd`) |
| Labelled generic iAP host simulator, not Jaguar | done |
| Simulator sends both Extended Remote PlayControl and Simple Remote buttons (the car's lingo is unknown) | done |
| Sim controls through iAP; direct controls in a separate debug panel | done |
| UI shows head-unit view next to internal state | done |

### E. Build and validation

| Criterion | Status |
|---|---|
| Unit, integration, `-race`, golden, bounded fuzz, golangci-lint, staticcheck, govulncheck, arm64 build | done |
| Virtual USB (`dummy_hcd` in a QEMU guest with KASAN and kmemleak) | done: 88 PASS, 0 FAIL, including the HID path; isochronous audio BLOCKED there ([test/results/usb-virtual.md](test/results/usb-virtual.md)) |
| `go 1.25.0` directive (synctest stable since 1.25) and pinned toolchain | done (`toolchain go1.26.12`, needed for govulncheck to be clean) |
| arm64 binary size | done: 8061090 bytes. Memory use on the Pi: not measured. |
| Hardware tests marked NOT TESTED, never PASS | done |

### F. Deployment, kernel modules and audio

Details: [INSTALLATION.md](INSTALLATION.md), [docs/image-build.md](docs/image-build.md), [deploy/kernel/patches/README.md](deploy/kernel/patches/README.md), [test/results/audio-realtime.md](test/results/audio-realtime.md).

| Criterion | Status |
|---|---|
| ipod-gadget modules built for the pinned kernel, reproducible, recorded in `BUILDINFO` | done |
| Four kernel patches: failed binds fail cleanly (0001 to 0003), audio survives missed packets (0004) | done; apply with `--fuzz=0`; virtual USB PASS; dwc2 NOT TESTED |
| Installer, services, pairing and reconnect scripts, diagnostics, with shell tests | done: `deploy/test/` all PASS |
| Audio services survive a stall, a player crash, a bluealsa crash and a bluetoothd crash | done in a QEMU guest with the real player and gadget driver; Pi NOT TESTED |
| Bundle, image and `deploy/release.sh` | written; bundle build BLOCKED by disk space, image build NOT TESTED on the current tree |
| CI workflows `ci.yml` and `image.yml` | written; NOT TESTED on GitHub |
| Independent review of pairing scripts, installer, services, audio and CI | open |

## Remaining

1. You commit; run `deploy/release.sh`; check the artifacts ([RELEASE_READINESS.md](RELEASE_READINESS.md)).
2. Finish the open review (pairing scripts, installer, services, audio and CI) and fix its findings.
3. Hardware test 2026-12-22/23 ([HARDWARE_DAY.md](HARDWARE_DAY.md)): link stages, lingoes, metadata, controls, audio. Record in [TEST_RESULTS.md](TEST_RESULTS.md) section 3 and [COMPATIBILITY.md](COMPATIBILITY.md).
4. Decide the redistribution questions in [THIRD_PARTY.md](THIRD_PARTY.md) before the image or bundle leaves your hands.
