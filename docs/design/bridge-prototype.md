# Design: bridge-prototype
Status: approved; updated 2026-12-18 to match the built code and acceptance criteria A–E · Slug: bridge-prototype · Plan: docs/plans/bridge-prototype.md

## Summary
`jaguarconnect` is one process. Its long-running parts share a `player.State`: the BlueZ client (D-Bus → state, commands → D-Bus), the iAP device loop (state → head unit, head-unit commands → BlueZ client), the USB link watcher, and the web UI. In `--sim` the fake BlueZ and the generic iAP host simulator replace the phone and the car. Every reconnect loop lives inside its part and stops only when the context ends. [ARCHITECTURE.md](../../ARCHITECTURE.md) lists the protocol details and evidence.

## Interfaces / contracts

CLI (contract with the deployment stream):
`jaguarconnect [--iap-device /dev/iap0] [--http 127.0.0.1:8080] [--sim] [--trace-dir DIR]`.
Logs go to stderr without timestamps (journald adds them). Exit 0 on SIGINT/SIGTERM. Exit 1 on a fatal error (HTTP listen failure, simulator start failure). `--trace-dir` must name an existing directory; the app never creates it.

Packages (all under `internal/`):

- `player`
  - `New() *State`
  - `SetTrack(Track)`, `SetStatus(Status)`, `SetPosition(time.Duration)`, `SetPlayerConnected(bool)`, `UpdateLink(func(*Link))`, `Logf(source, format, args...)`
  - `Snapshot() Snapshot`, `Events() []Event`
- `bluez`
  - `NewClient(dial func() (*dbus.Conn, error), st) *Client`
  - `(*Client) Run(ctx)`: returns when ctx ends; redials every 2 s.
  - `Play/Pause/Next/Previous() error`: `ErrNoPlayer` without a player or control.
- `iap`
  - `type Controller interface { Play() error; Pause() error; Next() error; Previous() error }`
  - `Serve(ctx, rw io.ReadWriter, st, ctl) error`: one session; returns the read error that ends it. Write errors are logged.
  - `RunDevice(ctx, open func() (io.ReadWriteCloser, error), traceDir string, st, ctl)`: open, serve, close, retry every second, until ctx ends.
  - `OpenFile(path) func() (io.ReadWriteCloser, error)`
- `usblink`
  - `Paths{Device, UDCState, PCMStatus}`, `DefaultPaths`
  - `Watch(ctx, st, Paths, interval)`
- `fakebluez` (tests and `--sim`)
  - `StartBus(ctx) (*Bus, error)`, `Bus.Addr`, `(*Bus) Close() error`: private `dbus-daemon`.
  - `Start(conn) (*Fake, error)`, `Close()` (releases `org.bluez`, like bluetoothd exiting), `AddDevice`, `SetDeviceConnected`, `AddTransport`, `AddPlayer`, `Remove`, `Set`, `SetProperty`, `Invalidate`, `SetPlaylist`, `Calls()`.
- `headunit` (generic iAP host simulator, accessory side)
  - `New(rw, st) *HeadUnit`, `Run(ctx) error` (reads only, never writes), `Start() error`, `Poll() error`, `Display() Display`, `Play/Pause/Next/Previous() error` (Extended Remote `PlayControl`).
- `sim`
  - `Start(ctx, st, traceDir) (*Sim, error)`, `(*Sim) Wait()`; fields `Bus`, `Fake`, `Client`, `HeadUnit`.
- `web`
  - `Handler(st, debug Controller, hu HeadUnit) http.Handler`; `hu` is nil outside `--sim`.
  - `GET /`, `GET /api/state`, `POST /api/debug/{cmd}`, `POST /api/headunit/{cmd}`: 204, 404 unknown command or no simulator, 502 command error.

## Data model

```
Track    { Title, Artist, Album string; Duration time.Duration; Number uint32 }
Status   "stopped" | "playing" | "paused" | "error"  (BlueZ seek states map to "playing")
Link     { DeviceExists, DeviceOpen bool; UDCState string; HostConnected, Configured,
           HIDActive, IAPActive, AudioStreaming bool }
Snapshot { Track; Status; Position time.Duration; Index uint32; PlayerConnected bool; Link }
Event    { Time time.Time; Source, Message string }
Display  { Title, Artist, Album; Position, Duration; State; Index int32; Count uint32;
           ExtendedMode bool; Notifications int }
```
`Index` increments when title, artist, album or track number change. The event log keeps the last 100 events. Nothing is persisted.

## Behavior

State:
- Position is a base value plus elapsed time while playing, capped at Duration when Duration > 0. `SetStatus` and `SetPosition` rebase.
- A new track resets position to 0 and increments Index.
- `SetPlayerConnected(false)` clears track, status and position.

BlueZ client:
- On connect: match `PropertiesChanged` from `org.bluez`, ObjectManager signals and `NameOwnerChanged` for `org.bluez`; then `GetManagedObjects` and choose a player.
- Choice: score by the player's device: active/pending `MediaTransport1` +8, connected `Device1` +4, named by `MediaControl1.Player` +2, `Status=playing` +1; ties to the lowest path; players of a known disconnected device skipped. Properties are re-read only when the choice changes.
- Player `PropertiesChanged` applies only from the current path. Invalidated names trigger `GetAll`. Transport, device and control changes trigger a new choice.
- Wrong value types are logged and skipped; other fields still apply.
- Commands go to `MediaPlayer1`; to `MediaControl1` (deprecated in BlueZ 5.66) only when no player exists.
- Bus loss: clear the player, redial after 2 s.

iAP session (oandrew/ipod types and HID transport):
- Own packet splitter; decode inside `recover`. Malformed input is logged and dropped; the session continues. A read error ends the session; a write error is logged.
- One mutex serialises all handling and writes. A short write is logged.
- `HIDActive` is set on the first report, `IAPActive` on the first valid command. Both are cleared when the session ends or the host goes.
- Per-head-unit state is reset on IdentifyDeviceLingoes, on StartIDPS, and when the UDC is known, neither configured nor suspended, and no report came for 2 s.
- General: `HandleGeneral` with our `DeviceGeneral`; unadvertised lingoes refused. Simple Remote: press edges. Extended Remote: own handler for play status, track strings, track info caps, index, count, `PlayControl`, notifications; the rest falls through to upstream placeholders. Digital Audio: own handler; asks for the sample rates after accessory authentication, accepts only a list with 44100 Hz, announces the rate again for each new track (ARCHITECTURE.md, Digital audio negotiation). Display Remote: ACK `0x04`.
- Strings ≤127 bytes, cut on a rune boundary. [assumed limit]
- Notifications every 500 ms, only on change, only in extended UI mode, per Rockbox.
- Authentication: iPod-authentication requests (0x1A, 0x1D) get ACK 0x02; host status replies (0x1C, 0x1F) get no reply. Accessory authentication stays with the library. Every step is logged as `auth <stage> <direction>: <result>` (docs/research/authentication.md). No certificate or signature is ever sent.
- Commands the phone cannot carry out get ACK 0x02, never success. PlayCurrentSelection maps to Play. ResetDBSelection and SetDisplayImage have nothing to act on and succeed.

Device loop: open → `DeviceOpen` → Serve (ctx cancel closes the device) → close → wait 1 s → open again. Traces: one file per session, created at the first host report, 16 MiB cap; the oldest are deleted only when the total could pass 64 MiB.

USB link watcher: every second, `/dev/iap0` existence, UDC state text, and PCM status (`RUNNING` and `hw_ptr` changed).

## Components & responsibilities
`cmd/jaguarconnect/main.go`, `internal/player`, `internal/bluez`, `internal/iap`, `internal/usblink`, `internal/web` (+ embedded `index.html`), `internal/fakebluez`, `internal/headunit`, `internal/sim`.

## Alternatives considered
- Sim without D-Bus (state driven directly): rejected; the BlueZ client would be outside the sim.
- `ipod.PacketReader`: rejected; it panics on a bad length byte.
- Pub-sub on state: rejected; the UI polls `/api/state` and the notifier polls every 500 ms.
- All Extended Remote commands through the library handler: rejected; it returns hard-coded data.
- Head-unit simulator writing from its read loop on notifications: rejected after it deadlocked over `net.Pipe`; it polls once a second instead.
- Audio streaming from the iAP `audio.Start` exchange: rejected; it does not show that PCM flows.

## Trade-offs & risks
Polling costs a little CPU and removes subscription code. The simulator is our own code, so symmetric bugs are possible; golden byte tests built from Rockbox's documented layouts limit that. Head-unit behaviour stays unverified until hardware day.

## Testability
- State: synctest for time.
- BlueZ: private dbus-daemon + fake; assert through `Snapshot()` and `Fake.Calls()`.
- iAP: `net.Pipe`; golden bytes; trace replay; malformed and fragmented input; fuzz; FIFO for blocking reads; stack scan for goroutine leaks.
- USB link: fixture files in place of sysfs and procfs.
- Web: `httptest`.
- End to end: `sim.Start` with the real client and session.

## Open questions
Which lingoes, string lengths and authentication the Jaguar head unit uses. Answer with `--trace-dir` on hardware day.

## Readiness check (design-check-tdd, 2026-12-17)
Slugs match; contracts, data shapes and verification paths are stated; library APIs checked against oandrew/ipod v0.2.0 source (`cmd.go`, `hid/`, `trace/`, `lingo-*/handler.go`). Accepted gap: head-unit behaviour stays unverified until hardware day. Rechecked after A–E: this document matches the code.

## Test list (vertical slices, in order)
1. [x] Position advances while playing, freezes on pause, caps at duration.
2. [x] A new track resets position and bumps the index; a duration-only update does not.
3. [x] Losing the player clears track and status; events are logged and bounded.
4. [x] BlueZ client picks up an existing player on start (also: app restart).
5. [x] Track, status and position changes reach the state, including emoji and CJK.
6. [x] Malformed D-Bus values are dropped and logged; valid fields still apply.
7. [x] Player removed → disconnected; re-added → connected; bluetoothd restart → resync.
8. [x] Play/Pause/Next/Previous reach the BlueZ player.
9. [x] Bus connection lost → client redials and resyncs.
10. [x] iAP golden bytes for GetPlayStatus.
11. [x] Head unit reads title/artist/album/position/duration/status over iAP.
12. [x] Long Unicode strings cut on a rune boundary within the byte limit.
13. [x] PlayControl and Simple Remote buttons reach the controller; failures NACKed.
14. [x] Notifications: track change and position pushed when enabled, golden bytes.
15. [x] Malformed frames, packets and payloads dropped; session continues (+ fuzz).
16. [x] Trace replay of a recorded session.
17. [x] Device loop reopens after close; trace files written.
18. [x] Web API returns state and routes controls; UI served.
19. [x] A: link stages reported separately from fixture sysfs/procfs files.
20. [x] A: cancellation interrupts a blocked device read; no goroutine leak.
21. [x] B: one writer under concurrent notifications and requests (`-race`).
22. [x] B: fragmented reports, several packets per report, partial write, disconnect mid-packet.
23. [x] B: golden bytes for every response written here; Display Remote and unknown commands refused.
24. [x] B: index and count consistent with metadata; empty queue without a player.
25. [x] C: player of the active A2DP source chosen.
26. [x] C: stale signals from a replaced player ignored; invalidated track re-read.
27. [x] C: same song with a new TrackNumber is a new track.
28. [x] C: phone reconnect (separate from bus reconnect).
29. [x] C: MediaControl1 used only without MediaPlayer1.
30. [x] D: end to end from simulator bytes to fake player and back; debug and head-unit controls separate.
31. [x] iPod authentication requests refused with ACK 0x02, with and without transaction IDs; no 0x1B/0x1E ever sent.
32. [x] Host rejection (0x1C/0x1F non-zero) logged, no reply; disconnect after auth logged as a disconnect.
33. [x] iAP2 detect gets ACK 0x04 and is logged; unknown lingo gets no reply and is logged.
34. [x] Set-type Extended Remote commands refused; PlayCurrentSelection plays.
35. [x] Simple Remote button presses from the simulator reach the phone (e2e).
36. [x] Trace storage bounded to 64 MiB, the growing file included; small traces survive many sessions; no file without a host report; number of tiny files bounded; a clock that went back does not delete the new trace.
37. [x] Frames over 62 bytes use Input report IDs, checked against the gadget's descriptor.
38. [x] New identification and unplug reset the head unit's session; a stale UDC state does not.
39. [x] The phone's addressed player is followed; unknown duration and position ignored.
40. [x] Shutdown while bluetoothd does not answer.
41. [x] Behaviour seen in captures of real cars: SetUIMode, extended status notifications, empty track info, setup commands, long identification replies.
