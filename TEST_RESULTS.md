# Test results

Updated 2026-12-18. Machine: Ubuntu 24.04 VM, x86_64, kernel 7.0.0-44-generic. No Raspberry Pi and no head unit were used.
Go toolchain go1.26.12 (`go.mod`: `go 1.25.0`, `toolchain go1.26.12`). golangci-lint 2.12.2, staticcheck 2026.1, govulncheck 1.6.0, dbus-daemon 1.14.10.

Three sections: passed, skipped or blocked, pending on hardware. Details of the arm64 and audio runs are in [test/results/arm64.md](test/results/arm64.md) and [test/results/audio-realtime.md](test/results/audio-realtime.md).

## 1. Automated, passed

### Go: lint and vulnerabilities

| Command | Result |
|---|---|
| `gofmt -l .` | no output |
| `go vet ./...` | no output |
| `golangci-lint run ./...` | `0 issues.` |
| `staticcheck ./...` | no output |
| `govulncheck ./...` | `No vulnerabilities found.` |

Under the earlier local Go 1.25.1, govulncheck reported 31 reachable standard-library vulnerabilities. Pinning `toolchain go1.26.12`, moving `logrus` (direct) to v1.10.2 and the indirect `x/sys` to v0.47.0 cleared them. `x/sys` v0.47.0 is the newest release that still declares `go 1.25.0`.

### Go: tests with the race detector

```
$ go test -race -cover -count=1 ./...
ok  	github.com/ridik-il/JaguarConnect/cmd/jaguarconnect	1.018s	coverage: 8.6% of statements
ok  	github.com/ridik-il/JaguarConnect/internal/bluez	3.527s	coverage: 93.6% of statements
	github.com/ridik-il/JaguarConnect/internal/fakebluez		coverage: 0.0% of statements
	github.com/ridik-il/JaguarConnect/internal/headunit		coverage: 0.0% of statements
ok  	github.com/ridik-il/JaguarConnect/internal/iap	3.297s	coverage: 93.7% of statements
ok  	github.com/ridik-il/JaguarConnect/internal/player	1.015s	coverage: 93.6% of statements
ok  	github.com/ridik-il/JaguarConnect/internal/sim	10.049s	coverage: 77.8% of statements
ok  	github.com/ridik-il/JaguarConnect/internal/usblink	1.111s	coverage: 97.9% of statements
ok  	github.com/ridik-il/JaguarConnect/internal/web	1.016s	coverage: 100.0% of statements
```

58 top-level tests (56 tests plus the seed corpora of 2 fuzz targets) and 63 subtests pass; 0 fail, 0 skip. `fakebluez` and `headunit` are test infrastructure, exercised by the `bluez`, `iap` and `sim` tests. `go test -race -count=5 ./...` passed on 2026-12-17.

| Area | Tests |
|---|---|
| State | `TestPositionFollowsPlayback` (synctest), `TestNewTrackResetsPositionAndBumpsIndex`, `TestPlayerDisconnectClearsPlayback`, `TestEventLogKeepsNewestEvents`, `TestSameMetadataWithNewTrackNumberIsNewTrack` |
| BlueZ on a private dbus-daemon with a fake `MediaPlayer1` | `TestClientSyncsExistingPlayerOnStart`, `TestClientFollowsPropertyChanges` (emoji, CJK, Hangul, position, seek), `TestClientSkipsMalformedValues`, `TestClientFollowsPlayerLifecycle`, `TestClientCommandsReachPhone`, `TestClientRestartRestoresState`, `TestClientFollowsActiveA2DPSource`, `TestStalePlayerCannotOverwriteState`, `TestInvalidatedTrackIsReRead`, `TestRepeatedSongWithNewTrackNumberIsNewTrack`, `TestMediaControlFallbackWithoutPlayer` |
| Bus reconnect / phone reconnect (separate) | `TestClientRedialsAfterBusLoss` / `TestPhoneReconnect` |
| iAP golden bytes (expected bytes from Rockbox's documented layouts) | `TestGoldenPlayStatus`, `TestGoldenResponses` (15 cases), `TestNotificationsGolden` |
| iAP behaviour | `TestQueueIsEmptyWithoutPlayer`, `TestIndexAndCountFollowTrackChanges`, `TestLongUnicodeTitleIsCutOnRuneBoundary`, `TestPlayControlsReachPhone`, `TestFailedCommandIsNacked`, `TestSteeringWheelButtonsActOnPress`, `TestNoNotificationsOutsideExtendedMode`, `TestUnsupportedExtendedCommandsAreRefused` (13 commands), `TestPlayCurrentSelectionPlays` |
| iAP malformed input | `TestFragmentedReportsAndSeveralPacketsPerFrame`, `TestMalformedInputIsDropped` (10 cases), `TestDisconnectMidPacketEndsSession`, `TestPartialWriteIsReported` |
| Authentication ([docs/research/authentication.md](docs/research/authentication.md) tests 1–3) | `TestIPodAuthenticationIsRefused`, `TestIPodAuthenticationIsRefusedWithTransactionIDs`, `TestNoPathSendsIPodAuthenticationData` (no 0x1B or 0x1E for any General command), `TestAuthenticationRejectedByHost`, `TestDisconnectAfterAuthenticationIsNotARejection`, `TestAccessoryAuthenticationIsLogged`, `TestStallAfterAuthenticationIsLoggedOnce`, `TestNoStallPastAuthentication`, `TestUnsupportedProtocolIsLogged` (iAP2 detect, lingo 0x06) |
| Single writer | `TestWritesDoNotInterleave` (`-race`) |
| Device lifecycle and traces | `TestRunDeviceReopensAfterCloseAndTraces`, `TestCancelInterruptsBlockedRead`, `TestRunDeviceRetriesMissingDevice`, `TestTraceDirectoryKeepsNewestFour`, `TestTraceFileStopsAtCap`, `TestReplayRecordedSession` |
| USB link stages | `TestLinkStagesAreSeparate` (fixture sysfs and procfs files) |
| Web | `TestStateAPI`, `TestControlsAreSeparate`, `TestWithoutSimulatorThereIsNoHeadUnit` |
| End to end | `TestEndToEnd`: simulator → iAP bytes → session → BlueZ client → private D-Bus → fake player → display decoded from bytes, through Extended Remote `PlayControl` and Simple Remote buttons |
| Build identity | `TestVersionLine` |

The replay fixture `internal/iap/testdata/sim-session.trace` was recorded from `--sim`, not from a car; oandrew/ipod ships no fixtures.

### Go: bounded fuzzing

| Command | Result |
|---|---|
| `make fuzz FUZZTIME=10s` (2026-12-18) | FuzzSplitPackets 1,380,453 execs, FuzzHandleFrame 1,129,299 execs; both `ok` |
| `make fuzz FUZZTIME=30s` (2026-12-17) | 5,537,113 and 3,718,312 execs; both `ok` |

`FuzzHandleFrame` also fails if any reply carries 0x1B or 0x1E. An early scratch fuzz of upstream `UnmarshalCmd` found a panic on `00 64 30`; the session recovers from it and `TestMalformedInputIsDropped` covers it.

### Go: build and simulator

| Command | Result |
|---|---|
| `make build-arm64` | `dist/jaguarconnect-linux-arm64`, ELF aarch64, static, stripped, 8,061,090 bytes. VCS stamp kept (no `-buildvcs=false`). |
| `dist/jaguarconnect --version` | `jaguarconnect v0.0.0-20261217182932-0af4061f34eb+dirty vcs.revision=0af4061f34eb67f62bf1db9ecfc5a031301e9d98 vcs.time=2026-12-17T18:29:32Z vcs.modified=true` (exit 0). The tree was uncommitted; a release build must show `vcs.modified=false`. |
| `jaguarconnect --sim` + curl | `GET /` 200; `POST /api/headunit/{next,play}` 204; `POST /api/headunit/button/next` 204; `.../button/eject` 404; `POST /api/debug/pause` 204; `/api/debug/bogus` 404. Head-unit display matched player state. RSS 12,012 KiB. SIGTERM → exit 0. 4 trace files kept out of 7. |
| without `--sim`, `--iap-device ./no-such-iap0` | UI serves, `headUnit: null`, `/api/debug/play` 502, device reopen retried every 1 s |
| second instance on the same port | exit 1, `fatal: listen tcp ...: bind: address already in use` |

### arm64 under emulation ([test/results/arm64.md](test/results/arm64.md))

| Command | Result |
|---|---|
| `GOARCH=arm64 CGO_ENABLED=0 go test -count=1 -v -exec qemu-aarch64-static ./...` (current tree, re-run by the release review on 2026-12-18) | 121 PASS, 0 FAIL, 0 SKIP |
| `qemu-aarch64-static dist/jaguarconnect-linux-arm64 --sim` | `GET /` 200, controls 204, VmHWM about 30 MB (includes qemu) |
| `--sim` in a Debian 12 arm64 rootfs (proot + qemu), Bookworm dbus-daemon 1.14.10-1~deb12u2 | all requests as expected, exit 0 |
| `deploy/kernel/build-modules.sh` (proot + qemu, gcc-12 12.2.0-14+deb12u1) | 3 modules, vermagic `6.12.119+rpt-rpi-v8 SMP preempt mod_unload modversions aarch64` = reference; every undefined symbol resolved; two runs give identical hashes |

### Audio ([test/results/audio-realtime.md](test/results/audio-realtime.md), `test/audio/`)

| Command | Result |
|---|---|
| `test/audio/run_offline.sh` (tier 1, linear and speexrate) | PASS for 44.1 and 48 kHz sources; the analyzer rejects all 6 faulty inputs |
| `test/audio/run_loopback.sh` (tier 2, `snd-aloop`, 3 repeats) | `TIER 2 PASS`: clean run, frame integrity, channel order, underrun and overrun recovery, restart after `kill -9` |
| sustained 601 s, 48 kHz source, `--period-time=20000 --buffer-time=320000` | PASS: span within 48 frames, L/R ±1 ppm, 0 xruns, flat RSS |
| period comparison, 60 s, 48 kHz | explicit `--period-size=1115` (1115/1025 frames): -576 ppm; at this sign the buffer does not drain. 20 ms periods: +1/+6 ppm |
| derived Pi case, default 100 ms period | card clamped to 1024 frames, 1115 on the 48 kHz side: -396 ppm, which drains a full buffer in about 15 min, so a dropout roughly every 15 minutes [assumed: derived from `ipod_audio.c` limits and the measured rate behaviour; not measured on the Pi] |

### Deployment

| Command | Result |
|---|---|
| `deploy/test/run.sh` | `56/56 passed` (pair, reconnect, diag masking, install dry-runs, offline bundle install) |
| `deploy/image/inspect-image.sh dist/jaguarconnect-v0.1.0-rc1-dev-arm64.img.xz` | `RESULT: all checks passed` (run by the deployment stream on the rc1-dev image: stock first-boot hooks, no credentials, files, units, modules, kernel, holds) |
| `shellcheck deploy/kernel/build-modules.sh`, `shellcheck test/audio/*.sh`, `ruff check test/audio` | no findings |

### Virtual USB, partly validated ([test/results/usb-virtual.md](test/results/usb-virtual.md))

`dummy_hcd` in a Debian 13 guest (QEMU TCG, kernel `6.12.122+deb13-amd64`), ipod-gadget `ece6b7b` unpatched. Not the Pi kernel (6.12.119) and not dwc2.

| Check | Result |
|---|---|
| Build of `g_ipod_audio`, `g_ipod_hid`, `g_ipod_gadget` | passed, no errors |
| Load order (`snd-pcm`, `libcomposite`, then audio, hid, gadget), as in `jaguarconnect-gadget.service` | passed with `modprobe` |
| Enumeration with `/dev/iap0` held open | passed: `05ac:1297`, full speed, 2 configurations |

## 2. Skipped or blocked


| Test | Status and reason |
|---|---|
| UAC1 audio (`iPodUSB` card, PCM) over `dummy_hcd` | not testable: `dummy_hcd` has no isochronous support (v6.12 `dummy_hcd.c` header and `ep_info[]` comment), so `g_ipod_audio` never binds |
| Configuration-2 HID path (report descriptor, hidraw, `hid_test.py`), jaguarconnect against a real `/dev/iap0` | not testable with `dummy_hcd`: HID shares configuration 2 with the audio function, which cannot bind. FIFO and `net.Pipe` stand in for `/dev/iap0` in the Go tests. |
| `go test -race` as arm64 | blocked: the race detector needs cgo and an aarch64 C cross-compiler, which the VM lacks. Run `make race` on the Pi. |
| Pi RSS of the app | not measurable under qemu (figures include the emulator) |
| Image boot test | not run: no emulator for the Pi Zero 2 W boot path |
| Underrun with a 5 ms writer buffer (audio case 4c) | variable: 0–2 underruns per run; every gap matched a reported underrun. Not a deployed configuration. |

## 3. Pending: hardware (2026-12-22/23)

None of these has run. None is passing. Steps are in [HARDWARE_DAY.md](HARDWARE_DAY.md).

| Test | Status |
|---|---|
| Image boots on the Pi Zero 2 W; Imager customisation applied; SSH reachable | pending — hardware |
| App starts on the Pi; RSS; `make race` on arm64 | pending — hardware |
| Modules load; `/dev/iap0` appears; UDC reaches `configured` in the car | pending — hardware |
| Head unit identifies; lingoes requested (`--trace-dir`) | pending — hardware |
| Head unit accepts the device without iPod authentication; no iAP2-only behaviour | pending — hardware |
| Title, artist, album shown; Unicode and string length limit | pending — hardware |
| Position and duration shown and advancing | pending — hardware |
| Steering-wheel play/pause, next, previous reach the iPhone; which lingo the buttons use | pending — hardware |
| `audioStreaming` true while playing; audible output; actual `hw_params` | pending — hardware |
| 48 kHz stream: no dropouts over 30 min with the 20 ms period fix | pending — hardware |
| iPhone reconnect, BlueZ restart, USB unplug and replug, ignition cycle, power draw | pending — hardware |
| Spotify AVRCP metadata reaches `MediaPlayer1` | pending — hardware |
