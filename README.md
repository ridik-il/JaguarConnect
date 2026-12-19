# JaguarConnect

Open-source Bluetooth-to-iPod USB bridge.

A Raspberry Pi Zero 2 W plugs into a car's iPod/USB port and appears as an iPod. It takes audio and track information from a phone over Bluetooth and passes the head unit's play, pause, next and previous commands back to the phone. The target car is a 2014 Jaguar XF; nothing has been tested in it yet.

## Status

Release candidate v0.1.0-rc1, not yet built. The automated checks pass on an Ubuntu VM (regression run of 2026-12-18, with the script and Go checks repeated on 2026-12-19). The image build, the GitHub workflows and everything on hardware are NOT TESTED; the first hardware test is planned for 2026-12-22/23. See [TEST_RESULTS.md](TEST_RESULTS.md), [RELEASE_READINESS.md](RELEASE_READINESS.md) and [COMPATIBILITY.md](COMPATIBILITY.md).

## How it works

- BlueALSA plays the phone's A2DP audio into the `iPodUSB` ALSA card of [ipod-gadget](https://github.com/oandrew/ipod-gadget). `bluealsa-aplay` runs with `--single-audio --pcm-period-time=20000 --pcm-buffer-time=320000`. ALSA's plug converter resamples at the ratio of the period sizes, not the sample rates; a 20 ms period is a whole number of frames at both 44.1 and 48 kHz, so 48 kHz streams convert at the right rate ([test/results/audio-realtime.md](test/results/audio-realtime.md), F1).
- `jaguarconnect` (the Go program in this repo) reads track, status and position from BlueZ (`org.bluez.MediaPlayer1`) and answers the head unit's iAP requests on `/dev/iap0`, using [oandrew/ipod](https://github.com/oandrew/ipod).
- The kernel modules carry four patches ([deploy/kernel/patches/README.md](deploy/kernel/patches/README.md)): a failed USB bind no longer panics the kernel, and the audio stream survives missed packets.
- It does not bypass iPod authentication. A head unit that requires a real iPod will not work.

Limits: whether the Jaguar accepts the device is unknown. Database browsing answers one placeholder record. Sound lags the phone by about 0.6 to 1 s plus Bluetooth buffering.

Details: [ARCHITECTURE.md](ARCHITECTURE.md).

## Run

```sh
jaguarconnect [--iap-device /dev/iap0] [--http 127.0.0.1:8080] [--sim] [--trace-dir DIR]
jaguarconnect --version
```

- `--version` prints the module version and the VCS revision, time and modified flag stamped by the go command, and exits. The same line is logged at startup. A release build shows `vcs.modified=false`.

- `--sim` runs everything on a development machine: a fake BlueZ on a private D-Bus and a generic iAP host simulator in place of the car. It needs `dbus-daemon`. Open http://127.0.0.1:8080.
- `--trace-dir` records each iAP session into an existing directory. The file is created at the first HID report from the host. Each file stops at 16 MiB; the oldest files are deleted only when the total would exceed 64 MiB.

## Install

Two routes, both offline on the Pi ([INSTALLATION.md](INSTALLATION.md)):

1. **Image**: flash `dist/jaguarconnect-v0.1.0-rc1-arm64.img.xz` with Raspberry Pi Imager. Everything is installed.
2. **Offline bundle**: flash the pinned stock Raspberry Pi OS Lite image, copy `dist/jaguarconnect-install.tar.gz` to the Pi and run `deploy/install.sh --offline`.

Check `dist/SHA256SUMS` first. The image and the bundle are private: see [THIRD_PARTY.md](THIRD_PARTY.md). The kernel is pinned to `6.12.119+rpt-rpi-v8` and held, because the prebuilt ipod-gadget modules load only into that kernel. Release status: [RELEASE_READINESS.md](RELEASE_READINESS.md). First hardware test: [HARDWARE_DAY.md](HARDWARE_DAY.md). Problems: [TROUBLESHOOTING.md](TROUBLESHOOTING.md).

## Build and test

Needs Go 1.25 or later (go.mod pins toolchain go1.26.12) and `dbus-daemon` for the D-Bus tests.

```sh
make check         # gofmt, vet, golangci-lint, staticcheck, go test -race, govulncheck
make fuzz          # bounded fuzzing, 30 s per target (FUZZTIME=10s to shorten)
make build-arm64   # dist/jaguarconnect-linux-arm64 for the Pi (keeps the VCS stamp)
```

## Documents

[RELEASE_READINESS.md](RELEASE_READINESS.md), [HARDWARE_DAY.md](HARDWARE_DAY.md), [PLAN.md](PLAN.md) (acceptance criteria), [PROGRESS.md](PROGRESS.md), [ARCHITECTURE.md](ARCHITECTURE.md), [TEST_RESULTS.md](TEST_RESULTS.md), [THIRD_PARTY.md](THIRD_PARTY.md).

## License

MIT. See [LICENSE](LICENSE).
