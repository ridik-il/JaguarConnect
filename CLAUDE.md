# JaguarConnect: notes for coding agents

Go module `github.com/ridik-il/JaguarConnect`. One binary, `cmd/jaguarconnect`. Read [ARCHITECTURE.md](ARCHITECTURE.md) first.

## Rules

- Do not commit or push. Stage at most.
- Never add AI-assistance or disclosure lines to any file.
- Do not bypass iPod authentication or device access controls. Use only what oandrew/ipod does. Anything more a head unit needs is a compatibility limit: record it in COMPATIBILITY.md.
- Do not copy code from Rockbox (GPL) or twinn1013/bt2iap (no license). Read them as evidence only.
- Facts about the Jaguar head unit are unverified until a hardware test shows them. Mark guesses `[assumed: ...]`.
- Hardware tests stay "pending — hardware" in TEST_RESULTS.md until they have run.
- Keep the CLI flags stable: `--iap-device`, `--http`, `--sim`, `--trace-dir`. The systemd unit in `deploy/` depends on them.
- `deploy/`, `test/audio/`, INSTALLATION.md, TROUBLESHOOTING.md and COMPATIBILITY.md belong to the deployment stream.

## Checks

Run what CI runs (`.github/workflows/ci.yml`) before calling work done:

```sh
make check                  # gofmt, vet, golangci-lint, staticcheck, go test -race -cover, govulncheck
make fuzz FUZZTIME=30s
make build-arm64
```

The D-Bus tests start a private `dbus-daemon`; install `dbus` if it is missing.

## Conventions

- Stdlib first. Dependencies are pinned in go.mod: godbus/dbus v5.2.4, oandrew/ipod v0.2.0.
- Golden iAP tests build expected bytes with the test's own `pkt`/`report` helpers from Rockbox's documented layouts, never from oandrew/ipod.
- oandrew/ipod panics on some malformed input; keep the session's own splitter and the `recover` around decoding.
- Every iAP write goes through the session mutex.
