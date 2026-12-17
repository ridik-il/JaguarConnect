# Test results

Date: 2026-12-17. Machine: Ubuntu VM, linux/amd64, no Raspberry Pi, no head unit.
Toolchain: `go version go1.26.12 linux/amd64` (`go.mod`: `go 1.25.0`, `toolchain go1.26.12`).
Tools: golangci-lint 2.12.2, staticcheck 2026.1 (v0.7.0), govulncheck 1.6.0, dbus-daemon 1.14.10.

Nothing below was run on hardware. Hardware tests are listed at the end as pending.

## Automated

### Lint and vulnerabilities

```
$ gofmt -l .
(no output)
$ go vet ./...
(no output)
$ golangci-lint run ./...
0 issues.
$ staticcheck ./...
(no output)
$ govulncheck ./...
No vulnerabilities found.
```

`go fix -diff ./...` printed nothing.

With the earlier local Go 1.25.1, govulncheck reported 31 reachable standard-library vulnerabilities. Pinning `toolchain go1.26.12` and moving the indirect `logrus` to v1.10.2 and `x/sys` to v0.47.0 cleared them. `x/sys` v0.47.0 is the newest release that still declares `go 1.25.0`.

### Unit, integration, end-to-end (race detector)

```
$ go test -race -cover -count=1 ./...
	github.com/ridik-il/JaguarConnect/cmd/jaguarconnect		coverage: 0.0% of statements
ok  	github.com/ridik-il/JaguarConnect/internal/bluez	3.518s	coverage: 93.5% of statements
	github.com/ridik-il/JaguarConnect/internal/fakebluez		coverage: 0.0% of statements
	github.com/ridik-il/JaguarConnect/internal/headunit		coverage: 0.0% of statements
ok  	github.com/ridik-il/JaguarConnect/internal/iap	3.088s	coverage: 85.7% of statements
ok  	github.com/ridik-il/JaguarConnect/internal/player	1.016s	coverage: 93.6% of statements
ok  	github.com/ridik-il/JaguarConnect/internal/sim	6.034s	coverage: 77.8% of statements
ok  	github.com/ridik-il/JaguarConnect/internal/usblink	1.097s	coverage: 97.9% of statements
ok  	github.com/ridik-il/JaguarConnect/internal/web	1.017s	coverage: 100.0% of statements
```

`fakebluez` and `headunit` are test infrastructure; the `bluez`, `iap` and `sim` tests exercise them. `go test -race -count=5 ./...` also passed (flakiness check). 44 top-level tests pass (42 tests plus the seed corpora of 2 fuzz targets), 0 fail, 0 skip.

| Area | Tests |
|---|---|
| State | `TestPositionFollowsPlayback` (synctest), `TestNewTrackResetsPositionAndBumpsIndex`, `TestPlayerDisconnectClearsPlayback`, `TestEventLogKeepsNewestEvents`, `TestSameMetadataWithNewTrackNumberIsNewTrack` |
| BlueZ, on a private dbus-daemon with a fake `MediaPlayer1` | `TestClientSyncsExistingPlayerOnStart`, `TestClientFollowsPropertyChanges` (emoji, CJK, Hangul, position, seek), `TestClientSkipsMalformedValues`, `TestClientFollowsPlayerLifecycle` (InterfacesRemoved, bluetoothd restart), `TestClientCommandsReachPhone`, `TestClientRestartRestoresState` (app restart), `TestClientFollowsActiveA2DPSource`, `TestStalePlayerCannotOverwriteState`, `TestInvalidatedTrackIsReRead`, `TestRepeatedSongWithNewTrackNumberIsNewTrack`, `TestMediaControlFallbackWithoutPlayer` |
| BlueZ bus reconnect (separate from phone reconnect) | `TestClientRedialsAfterBusLoss` |
| Phone reconnect | `TestPhoneReconnect` |
| iAP golden bytes (expected bytes built from Rockbox's documented layouts, not oandrew/ipod) | `TestGoldenPlayStatus`, `TestGoldenResponses` (15 cases), `TestNotificationsGolden` (synctest) |
| iAP behaviour | `TestQueueIsEmptyWithoutPlayer`, `TestIndexAndCountFollowTrackChanges`, `TestLongUnicodeTitleIsCutOnRuneBoundary`, `TestPlayControlsReachPhone`, `TestFailedCommandIsNacked`, `TestSteeringWheelButtonsActOnPress`, `TestNoNotificationsOutsideExtendedMode` |
| iAP malformed input | `TestFragmentedReportsAndSeveralPacketsPerFrame`, `TestMalformedInputIsDropped` (bad checksum, lengths past end, zero length, unknown report ID, short report, unknown lingo, payload that panics upstream, short payload), `TestDisconnectMidPacketEndsSession`, `TestPartialWriteIsReported` |
| iAP single writer | `TestWritesDoNotInterleave` (1 ms notifications + 200 requests, every report checked, `-race`) |
| Device lifecycle | `TestRunDeviceReopensAfterCloseAndTraces` (close, reopen, two trace files, no goroutine leak), `TestCancelInterruptsBlockedRead` (FIFO, no leak), `TestRunDeviceRetriesMissingDevice` |
| Trace replay | `TestReplayRecordedSession` |
| USB link stages | `TestLinkStagesAreSeparate` (fixture sysfs/procfs files) |
| Web | `TestStateAPI`, `TestControlsAreSeparate`, `TestWithoutSimulatorThereIsNoHeadUnit` |
| End to end | `TestEndToEnd`: head-unit simulator → iAP bytes → real session → real BlueZ client → private D-Bus → fake player, and back to the display decoded from bytes |

Trace replay: oandrew/ipod ships no trace fixtures. `internal/iap/testdata/sim-session.trace` was recorded with `jaguarconnect --sim --trace-dir` (65 head-unit packets). It is a recording of the generic simulator, not of a car.

### Bounded fuzzing

```
$ make fuzz FUZZTIME=30s
go test -run='^$' -fuzz=FuzzSplitPackets -fuzztime=30s ./internal/iap
fuzz: elapsed: 30s, execs: 5537113 (278174/sec), new interesting: 6 (total: 75)
ok  	github.com/ridik-il/JaguarConnect/internal/iap	30.104s
go test -run='^$' -fuzz=FuzzHandleFrame -fuzztime=30s ./internal/iap
fuzz: elapsed: 30s, execs: 3718312 (126074/sec), new interesting: 34 (total: 185)
ok  	github.com/ridik-il/JaguarConnect/internal/iap	30.132s
```

An earlier run on Go 1.25.1 gave FuzzSplitPackets 30 s, about 4.0 M execs, and FuzzHandleFrame 60 s, about 8.06 M execs; both passed. A scratch fuzz of upstream `CommandSerde.UnmarshalCmd` found the panic on `00 64 30` (General `RequestApplicationLaunch` with a short payload). The session now recovers from it, and `TestMalformedInputIsDropped` covers it.

### Build

```
$ make build-arm64
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w -X main.version=721626d-dirty" -o dist/jaguarconnect-linux-arm64 ./cmd/jaguarconnect
$ file dist/jaguarconnect-linux-arm64
ELF 64-bit LSB executable, ARM aarch64, version 1 (SYSV), statically linked, ..., stripped
$ ls -l dist/jaguarconnect-linux-arm64
8061090 bytes (7.7 MiB)
```

Not run on arm64: no qemu-aarch64 on the VM.

### `--sim` checked with curl

```
$ jaguarconnect --sim --http 127.0.0.1:18080 --trace-dir ./traces2
$ curl -s -o /dev/null -w "%{http_code}" http://127.0.0.1:18080/          → 200
$ curl -s http://127.0.0.1:18080/api/state
  player:   Bohemian Rhapsody paused
  headUnit: Bohemian Rhapsody paused, index 0 of 1
$ curl -X POST http://127.0.0.1:18080/api/headunit/next                   → 204
$ curl -X POST http://127.0.0.1:18080/api/headunit/play                   → 204
(2.5 s later)
  player:   夜に駆ける playing 2507 ms
  headUnit: 夜に駆ける YOASOBI playing 2474 ms, index 1, 7 notifications
  link:     deviceOpen true, iapActive true, other stages false (no USB in sim)
$ curl -X POST http://127.0.0.1:18080/api/debug/pause                     → 204
$ curl -X POST http://127.0.0.1:18080/api/debug/bogus                     → 404
RSS of jaguarconnect --sim after the run: 10992 KiB (VmRSS via ps; the private dbus-daemon is a separate process)
SIGTERM → exit 0, no dbus-daemon left, one trace file of 138 lines written.
```

Without `--sim` and without hardware (`--iap-device ./no-such-iap0`): the UI serves, `headUnit` is `null`, `/api/headunit/play` → 404, `/api/debug/play` → 502 "no Bluetooth media player", the log says `iap: open device: ... retrying every 1s`. A second instance on the same port exits 1 with `fatal: listen tcp ...: bind: address already in use`.

### Synthetic audio (deployment stream, `test/audio/`)

`gen_pcm.py`, `analyze_pcm.py` (Python standard library) and `run_offline.sh`.

| Tier | Result |
|---|---|
| 1. Offline ALSA plug conversion, 44.1 kHz and 48 kHz sources → 44100/S16_LE/2ch | PASSED |
| 2. `snd-aloop` real-time loopback | SKIPPED: no passwordless sudo to load the module |
| 3. `dummy_hcd` USB gadget loopback | SKIPPED: VM kernel has `CONFIG_USB_DUMMY_HCD` unset |

The Go tests could not use `dummy_hcd` for the same reason, so `/dev/iap0` itself was never opened. FIFO and `net.Pipe` stand in for it.

## Pending — hardware (2026-12-22/23)

None of these has run. None is passing.

| Test | Status |
|---|---|
| arm64 binary starts on the Pi Zero 2 W; RSS under load | pending — hardware |
| `/dev/iap0` opens; UDC state reaches `configured` when plugged into the car | pending — hardware |
| Head unit identifies; which lingoes it requests (capture with `--trace-dir`) | pending — hardware |
| Head unit accepts the device without iPod authentication | pending — hardware |
| Title, artist, album shown; Unicode rendering and string length limit | pending — hardware |
| Position and duration shown and advancing | pending — hardware |
| Steering-wheel play/pause, next, previous reach the iPhone | pending — hardware |
| `audioStreaming` true while playing (`hw_ptr` advancing) and audible output | pending — hardware |
| iPhone disconnect/reconnect, BlueZ restart, unplug/replug USB, ignition cycle | pending — hardware |
| Spotify AVRCP metadata reaches `MediaPlayer1` | pending — hardware |
