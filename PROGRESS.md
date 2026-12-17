# Progress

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

- The head unit may require iPod authentication. The upstream handler cannot pass it, and the project will not forge it. That would end the iAP path; record it as a compatibility limit.
- The head unit may use Display Remote (not implemented, refused with ACK `0x04`) or Extended Remote database browsing (upstream placeholders).
- Unverified constants: 127-byte strings, software version 7.1.2, lingo options 0 (upstream advertises `0x63DEF73FF`).
- Notifications go out only in extended UI mode, as Rockbox does. A head unit that polls in standard mode still gets answers but no pushes.
- Some head units are reported to need a specific USB product ID (bt2iap notes). That is a gadget module parameter in the deployment stream.
