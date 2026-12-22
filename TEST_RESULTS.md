# Test results

Regression run of 2026-12-20 on the tree after cf0c738, tested before it was committed. Machine: Ubuntu 24.04 VM, x86_64, kernel 7.0.0-44-generic. No Raspberry Pi and no head unit were used.

Result words: PASS, FAIL, BLOCKED, NOT TESTED, OPEN, each with its scope. Automated results (sections 1 and 2) say nothing about compatibility with the car (section 3).

Commands and details of the long runs are in [test/results/arm64.md](test/results/arm64.md), [test/results/audio-realtime.md](test/results/audio-realtime.md) and [test/results/usb-virtual.md](test/results/usb-virtual.md). They are not repeated here.

## 1. Automated, on the VM

Tools: Go toolchain go1.26.12 (`go.mod`: `go 1.25.0`, `toolchain go1.26.12`), golangci-lint 2.12.2, staticcheck 2026.1, govulncheck 1.6.0, shellcheck 0.11.0, dbus-daemon 1.14.10.

### Go application

| Check | Result |
|---|---|
| `gofmt`, `go vet ./...`, `go vet -tags gadget ./...` | PASS |
| `golangci-lint run ./...` | PASS, `0 issues.` |
| `staticcheck ./...` | PASS |
| `govulncheck ./...` | PASS, `No vulnerabilities found.` |
| `go test -race -cover ./...`, 7 packages with tests | PASS. Coverage: bluez 94.3%, iap 93.8%, player 84.6%, sim 77.8%, usblink 97.9%, web 100.0%, cmd 8.6%. `fakebluez` and `headunit` are test infrastructure, exercised through the other packages. |
| `go test -race -count=10 ./internal/iap` | PASS |
| `make fuzz`, 60 s per target | PASS. 8,573,978 and 7,441,534 executions, one per target (`FuzzSplitPackets`, `FuzzHandleFrame`; which log belongs to which is inferred from the corpus sizes). `FuzzHandleFrame` also fails if any reply carries 0x1B or 0x1E. |
| `make build-arm64` | PASS: `dist/jaguarconnect-linux-arm64`, 8,061,090 bytes, static, stripped. |
| arm64 test suite under qemu-user (`go test -exec qemu-aarch64-static ./...`) | PASS, 172/172, without `-race` |
| Simulator soak, 35 min, race build | OPEN. 18,709 presses, no failures, but the resident memory (RSS) of the app rose from 31 to 123 MB. The cause is being investigated. |
| `go test -race` on arm64 | BLOCKED: the race detector needs cgo and an aarch64 C cross-compiler, which the VM lacks. |

The replay fixture `internal/iap/testdata/sim-session.trace` was recorded from `--sim`, not from a car. oandrew/ipod ships no fixtures.

### Deployment scripts

| Check | Result |
|---|---|
| `.github/scripts/check-versions.sh` | PASS |
| `deploy/test/run.sh` | PASS, 164/164 |
| `deploy/test/systemd.sh` | PASS, 11 (unit ordering and retries on Bookworm's systemd, stand-in modprobe) |
| `deploy/test/bluetooth.sh` | PASS, 88/88 (pairing and reconnect scripts, stub `bluetoothctl`) |
| `deploy/test/bluetooth-real.sh` | PASS (the same scripts with Bookworm's `bluetoothctl` and a fake BlueZ; the script prints `all passed`, not a count) |
| `deploy/test/diag.sh` | PASS, 92/92 (diagnostics on fixture trees, stages 10 to 12 with current facts only) |
| `actionlint` on the workflows | PASS |
| `shellcheck` and `bash -n` on the 32 files CI selects | PASS |
| The eight kernel patches apply to the pinned ipod-gadget with `--fuzz=0`; BUILDINFO against the patches, the pins and the modules (`check_modules`) | PASS |
| Offline bundle through `deploy/release.sh`, from a dirty tree | PASS. The bundle in `dist/` is not a release and must not be used. |
| Installing the real bundle on a system, and the image build with `deploy/image/inspect-image.sh` on the current tree | NOT TESTED |
| GitHub workflows (`ci.yml`, `image.yml`) | NOT TESTED on GitHub. Only `actionlint` ran. Run 50521874895 failed in `audio-lifecycle`, a false alarm from an AMD speculation notice in the guest's log. The fix (see audio-realtime.md) has not run on GitHub. |

### Audio

| Check | Result |
|---|---|
| `test/audio/run_offline.sh`, tier 1 | PASS; the analyzer rejects all 6 faulty inputs |
| `test/audio/run_loopback.sh`, tier 2, real-time loopback on `snd-aloop` | PASS, 53 checks |
| `test/audio/run_lifecycle.sh`: service lifecycle in a QEMU guest with the real app, the real player and the real gadget driver, all eight patches | First run FAIL: kernel panic in the guest at boot, before any test. Second run PASS, 70 PASS, 0 FAIL. |

Both lifecycle runs are recorded. In the first run the guest (Debian kernel 6.12.122, QEMU without KVM) stopped with an unexpected `int3` on both CPUs in `ttwu_do_activate`, in the scheduler, while modules were loading. The likely cause is the emulator's handling of live code patching on two CPUs; that is not proven. The second run on the same inputs passed.

Scope: a loopback card stands in for `iPodUSB`. No test sent isochronous USB audio, and none used a real phone or Bluetooth link. The stand-in car follows our reading of the protocol; it does not show what the Jaguar does.

### Virtual USB, `dummy_hcd`

Mainline Linux 6.12.119 in a QEMU guest with KASAN and kmemleak; ipod-gadget unpatched and with the eight patches. Not the Pi kernel and not dwc2.

| Check | Result |
|---|---|
| Patched guest: failed binds leave nothing behind; HID path of configuration 2; descriptors identical to unpatched; missed packets, failed start, stop while a completion runs, counters | PASS: 142 PASS, 0 FAIL, no KASAN, lockdep or kmemleak report. The faults were injected; dwc2's behaviour is not covered. |
| Eight regress guests, each with patches 0005 and later removed | The old defects show, as expected: NULL pointer dereference, use after free, wrong counters. This confirms that the tests detect them. |
| Unpatched: failed audio bind, then the host selects configuration 2 | FAIL: kernel panic. This is the upstream defect the patches fix. |
| Real isochronous USB audio | BLOCKED: `dummy_hcd` has no isochronous transfers |

## 2. Independent reviews

- Kernel patches 0005 to 0008: PASS-WITH-FIXES, findings handled.
- Go application: PASS-WITH-FIXES, findings handled. The stale session facts after a quick replug are left as they are.
- Installer, pairing scripts, diagnostics and CI changes: no independent review yet. OPEN.

## 3. Hardware: NOT TESTED

Nothing below has run. Steps: [HARDWARE_DAY.md](HARDWARE_DAY.md). Record outcomes in [COMPATIBILITY.md](COMPATIBILITY.md).

| Item | Result |
|---|---|
| Image boots on the Pi Zero 2 W; Raspberry Pi Imager customisation; SSH | NOT TESTED |
| App and modules on the Pi; `/dev/iap0` appears; UDC reaches `configured` on dwc2 | NOT TESTED |
| Head unit identifies itself; which lingoes it sends; whether it accepts the device without iPod authentication | NOT TESTED |
| Title, artist, album, position and duration on the head unit; Unicode; string length limit | NOT TESTED |
| Steering-wheel and head-unit controls reach the iPhone | NOT TESTED |
| Log reaches `iap: digital audio: head unit acknowledged 44100 Hz`; the car sets the stream up again after each new track | NOT TESTED |
| Skipping several tracks: short gaps at track changes, no lasting silence | NOT TESTED |
| Audio audible; `hw_params` on iPodUSB; no dropouts over 30 min at 48 kHz | NOT TESTED |
| Real isochronous USB audio; missed frames on dwc2 | NOT TESTED |
| iPhone reconnect; bluetoothd and bluealsa crash recovery on the Pi; unplug and replug; ignition cycle | NOT TESTED |
| Pi power draw and USB power from the car | NOT TESTED |
| Spotify AVRCP metadata reaches `MediaPlayer1` | NOT TESTED |
| Flashing from macOS | NOT TESTED |
| Sound after a USB suspend, and the session kept across it | NOT TESTED |
| `go test -race` and memory use of the app on arm64 | NOT TESTED |
