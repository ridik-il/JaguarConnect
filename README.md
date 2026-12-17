# JaguarConnect

Open-source Bluetooth-to-iPod USB bridge.

A Raspberry Pi Zero 2 W plugs into a car's iPod/USB port and appears as an iPod. It takes audio and track information from a phone over Bluetooth and passes the head unit's play, pause, next and previous commands back to the phone. The target car is a 2014 Jaguar XF; nothing has been tested in it yet.

## Status

Prototype. All automated tests pass on an Ubuntu VM. No hardware test has run; the first is planned for 2026-12-22. See [TEST_RESULTS.md](TEST_RESULTS.md) and [COMPATIBILITY.md](COMPATIBILITY.md).

## How it works

- BlueALSA plays the phone's A2DP audio into the `iPodUSB` ALSA card of [ipod-gadget](https://github.com/oandrew/ipod-gadget).
- `jaguarconnect` (the Go program in this repo) reads track, status and position from BlueZ (`org.bluez.MediaPlayer1`) and answers the head unit's iAP requests on `/dev/iap0`, using [oandrew/ipod](https://github.com/oandrew/ipod).
- It does not bypass iPod authentication. A head unit that requires a real iPod will not work.

Details: [ARCHITECTURE.md](ARCHITECTURE.md).

## Run

```sh
jaguarconnect [--iap-device /dev/iap0] [--http 127.0.0.1:8080] [--sim] [--trace-dir DIR]
```

- `--sim` runs everything on a development machine: a fake BlueZ on a private D-Bus and a generic iAP host simulator in place of the car. It needs `dbus-daemon`. Open http://127.0.0.1:8080.
- `--trace-dir` records each iAP session into an existing directory.

Install on the Pi: [INSTALLATION.md](INSTALLATION.md). Problems: [TROUBLESHOOTING.md](TROUBLESHOOTING.md).

## Build and test

Needs Go 1.25 or later (go.mod pins toolchain go1.26.12) and `dbus-daemon` for the D-Bus tests.

```sh
make check         # gofmt, vet, golangci-lint, staticcheck, go test -race, govulncheck
make fuzz          # bounded fuzzing, 30 s per target
make build-arm64   # dist/jaguarconnect-linux-arm64 for the Pi
```

## Documents

[PLAN.md](PLAN.md) (acceptance criteria), [PROGRESS.md](PROGRESS.md), [ARCHITECTURE.md](ARCHITECTURE.md), [TEST_RESULTS.md](TEST_RESULTS.md), [THIRD_PARTY.md](THIRD_PARTY.md).

## License

MIT. See [LICENSE](LICENSE).
