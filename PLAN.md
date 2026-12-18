# Plan

Goal: a Raspberry Pi Zero 2 W in a 2014 Jaguar XF appears to the head unit as an iPod on USB. It shows the iPhone's Bluetooth track metadata and playback time, plays its audio, and passes steering-wheel controls back to the phone. Hardware testing is on 2026-12-22/23.

Detailed plan and design for the Go application: [docs/plans/bridge-prototype.md](docs/plans/bridge-prototype.md), [docs/design/bridge-prototype.md](docs/design/bridge-prototype.md). Deployment (image, installer, systemd, audio routing) is a separate stream: [INSTALLATION.md](INSTALLATION.md).

Priority: Bluetooth→USB audio, metadata, playback time, steering-wheel controls, protocol correctness, deployment readiness. The simulator UI comes last and stays plain.

## Acceptance criteria

Status: done (automated) means the test exists and passes on the VM. Nothing here is verified on hardware; see [TEST_RESULTS.md](TEST_RESULTS.md).

### Base

| Criterion | Status |
|---|---|
| `go test -race ./...`: metadata sync, Unicode (emoji, CJK, UTF-8-safe truncation), position/duration, play/pause, next/previous, player disappear/reappear, `/dev/iap0` close/reopen, app restart, malformed iAP packets and D-Bus values | done (automated) |
| D-Bus tests use a fake `MediaPlayer1` on a private dbus-daemon | done |
| Trace replay with oandrew fixtures where they exist | none exist upstream; replay uses a trace recorded from `--sim` |
| golangci-lint, staticcheck, govulncheck clean | done |
| arm64 build | done (not run on arm64) |
| `jaguarconnect --sim` serves the UI, checked with curl | done |
| TEST_RESULTS.md separates automated from hardware-pending | done |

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
| No unimplemented lingoes or capabilities advertised | done (Display Remote not advertised, lingo options 0) |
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
| `dummy_hcd` | skipped: `CONFIG_USB_DUMMY_HCD` unset, no passwordless sudo |
| `go 1.25.0` directive (synctest stable since 1.25) and pinned toolchain | done (`toolchain go1.26.12`, needed for govulncheck to be clean) |
| RSS of `--sim`, arm64 binary size | done: 10992 KiB, 8061090 bytes |
| Hardware tests "pending — hardware", never marked passing | done |
