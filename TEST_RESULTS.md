# Test results

Regression run of 2026-12-18, with the script and Go checks repeated on 2026-12-19, on the changes made after cf0c738, tested before they were committed. Machine: Ubuntu 24.04 VM, x86_64, kernel 7.0.0-44-generic. No Raspberry Pi and no head unit were used.

Result words: PASS, FAIL, BLOCKED, NOT TESTED, each with its scope. Automated results (sections 1 and 2) say nothing about compatibility with the car (section 3).

Commands and details of the long runs are in [test/results/arm64.md](test/results/arm64.md), [test/results/audio-realtime.md](test/results/audio-realtime.md) and [test/results/usb-virtual.md](test/results/usb-virtual.md). They are not repeated here.

## 1. Automated, on the VM

Tool versions as of 2026-12-18: Go toolchain go1.26.12 (`go.mod`: `go 1.25.0`, `toolchain go1.26.12`), golangci-lint 2.12.2, staticcheck 2026.1, govulncheck 1.6.0, dbus-daemon 1.14.10.

### Go application

| Check | Result |
|---|---|
| `gofmt`, `go vet ./...`, `go vet -tags gadget ./...` | PASS |
| `golangci-lint run ./...` | PASS, `0 issues.` |
| `staticcheck ./...` | PASS |
| `govulncheck ./...` | PASS, `No vulnerabilities found.` |
| `go test -race -cover ./...`, 7 packages with tests | PASS. Coverage: bluez 94.3%, iap 92.5%, player 93.6%, sim 77.8%, usblink 97.9%, web 100.0%, cmd 8.6%. `fakebluez` and `headunit` are test infrastructure, exercised through the other packages. |
| `make fuzz`, 30 s per target | PASS. FuzzSplitPackets 4,603,760 executions, FuzzHandleFrame 3,403,251. `FuzzHandleFrame` also fails if any reply carries 0x1B or 0x1E. |
| `make build-arm64` | PASS: `dist/jaguarconnect-linux-arm64`, 8,061,090 bytes, static, stripped. |
| arm64 test suite under qemu-user (`go test -exec qemu-aarch64-static ./...`) | PASS, 136/136, without `-race`. |
| Simulator soak, 2 x 35 min | PASS: 20,710 presses in total, no leak. It ran before the trace-retention change, which had its own rotation soak. |
| `go test -race` on arm64 | BLOCKED: the race detector needs cgo and an aarch64 C cross-compiler, which the VM lacks. |

The replay fixture `internal/iap/testdata/sim-session.trace` was recorded from `--sim`, not from a car. oandrew/ipod ships no fixtures.

### Deployment scripts

| Check | Result |
|---|---|
| `.github/scripts/check-versions.sh` | PASS |
| `deploy/test/run.sh` | PASS, 140/140 |
| `deploy/test/systemd.sh` | PASS, 11 (unit ordering and retries on Bookworm's systemd, stand-in modprobe) |
| `deploy/test/bluetooth.sh` | PASS, 76/76 (pairing and reconnect scripts, stub `bluetoothctl`) |
| `deploy/test/bluetooth-real.sh` | PASS, 24 (the same scripts with Bookworm's `bluetoothctl` and a fake BlueZ) |
| `deploy/test/diag.sh` | PASS, 74/74 (diagnostics on fixture trees) |
| `actionlint` on the workflows | PASS |
| `shellcheck` 0.11.0 and `bash -n` on the 32 files CI selects, including the new scripts, after staging | PASS (2026-12-19) |
| `.github/scripts/check-versions.sh`, `deploy/test/{run,bluetooth,bluetooth-real,diag,systemd}.sh`, `test/audio/run_offline.sh`, `actionlint`, `go vet`, `go test -race ./...` after staging | PASS (2026-12-19) |
| BUILDINFO against the patches, the pins and the modules | PASS |
| The four kernel patches apply to the pinned ipod-gadget with `--fuzz=0` | PASS |
| Offline bundle through `deploy/release.sh` | BLOCKED: disk space. The run needs 3000 MiB; 1992 MiB were free. |
| Image build and `deploy/image/inspect-image.sh` on the current tree | NOT TESTED. The one earlier inspection was of an older `-rc1-dev` image. |
| GitHub workflows (`ci.yml`, `image.yml`) | NOT TESTED on GitHub. Only `actionlint` ran. |

### Audio

| Check | Result |
|---|---|
| `test/audio/run_offline.sh`, tier 1 | PASS; the analyzer rejects all 6 faulty inputs |
| `test/audio/run_loopback.sh`, tier 2, real-time loopback on `snd-aloop` | PASS, 53 checks |
| `test/audio/run_lifecycle.sh`: service lifecycle in a QEMU guest with the real player and the real gadget driver, all four patches | PASS, 0 failures |

Scope: a loopback card stands in for `iPodUSB`. No test sent isochronous USB audio, and none used a real phone or Bluetooth link.

### Virtual USB, `dummy_hcd`

Mainline Linux 6.12.119 in a QEMU guest with KASAN and kmemleak; ipod-gadget unpatched and with the four patches. Not the Pi kernel and not dwc2.

| Check | Result |
|---|---|
| Patched: failed binds leave nothing behind; HID path of configuration 2; descriptors identical to unpatched | PASS: 88 PASS, 0 FAIL, no KASAN, lockdep or kmemleak report |
| Unpatched: failed audio bind, then the host selects configuration 2 | FAIL: kernel panic. This is the upstream defect the patches fix. |
| Missed packets (patch 0004) | PASS. The misses were injected faults; dwc2's behaviour is not covered. |
| Real isochronous USB audio | BLOCKED: `dummy_hcd` has no isochronous transfers |

## 2. Independent reviews

- Go application: findings fixed.
- Kernel patches, diagnostics and runbook: review finished, all findings fixed.
- Pairing scripts, installer, services, audio and CI: not reviewed. The review stopped before it produced findings. Still open.

## 3. Hardware: NOT TESTED

Nothing below has run. Steps: [HARDWARE_DAY.md](HARDWARE_DAY.md). Record outcomes in [COMPATIBILITY.md](COMPATIBILITY.md).

| Item | Result |
|---|---|
| Image boots on the Pi Zero 2 W; Raspberry Pi Imager customisation; SSH | NOT TESTED |
| App and modules on the Pi; `/dev/iap0` appears; UDC reaches `configured` on dwc2 | NOT TESTED |
| Head unit identifies itself; which lingoes it sends; whether it accepts the device without iPod authentication | NOT TESTED |
| Title, artist, album, position and duration on the head unit; Unicode; string length limit | NOT TESTED |
| Steering-wheel and head-unit controls reach the iPhone | NOT TESTED |
| Audio audible; `hw_params` on iPodUSB; no dropouts over 30 min at 48 kHz | NOT TESTED |
| Real isochronous USB audio; missed frames on dwc2 | NOT TESTED |
| iPhone reconnect; bluetoothd and bluealsa crash recovery on the Pi; unplug and replug; ignition cycle | NOT TESTED |
| Pi power draw and USB power from the car | NOT TESTED |
| Spotify AVRCP metadata reaches `MediaPlayer1` | NOT TESTED |
| Flashing from macOS | NOT TESTED |
| `go test -race` and memory use of the app on arm64 | NOT TESTED |
