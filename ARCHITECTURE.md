# Architecture

`jaguarconnect` is one Go process. It reads playback state from BlueZ over D-Bus and answers a USB head unit that expects an iPod. The head unit talks iAP over ipod-gadget's `/dev/iap0`. Audio does not pass through this process: BlueALSA plays it into the `iPodUSB` ALSA card (see [INSTALLATION.md](INSTALLATION.md)).

```
iPhone ──A2DP/AVRCP──> bluetoothd ──D-Bus──> internal/bluez ──> internal/player.State
                                                  ^                    │
                                     Play/Pause/  │                    v
                                     Next/Prev    └─── internal/iap ──/dev/iap0──> head unit
                                                                  ^
                     /sys/class/udc/*/state, /proc/asound/iPodUSB ┘ internal/usblink (link stages)
internal/web: GET /api/state, debug controls, embedded UI
```

## Packages

| Package | Role |
|---|---|
| `cmd/jaguarconnect` | Flags, signal handling, wiring. Exit 1 on a fatal error (HTTP listen, simulator start), 0 on SIGINT/SIGTERM. |
| `internal/player` | Shared state: track, status, extrapolated position, queue index, link stages, bounded event log (100). Mutex-guarded. |
| `internal/bluez` | BlueZ client. Picks a player, follows its properties, sends commands. Redials the bus every 2 s. |
| `internal/iap` | iAP session on an `io.ReadWriter`, using oandrew/ipod. Device open/reopen loop, trace files. |
| `internal/usblink` | Polls UDC state and ALSA PCM status once a second. |
| `internal/web` | JSON API and a plain embedded page. |
| `internal/fakebluez` | Fake `org.bluez` (ObjectManager, Device1, MediaTransport1, MediaControl1, MediaPlayer1) on a private `dbus-daemon`. Tests and `--sim` only. |
| `internal/headunit` | Generic iAP host simulator (accessory side). Not a model of the Jaguar head unit. Tests and `--sim` only. |
| `internal/sim` | Wires fakebluez, the real BlueZ client, the real iAP session and the head-unit simulator for `--sim`. |

Goroutines: in production `main` owns three (BlueZ client, iAP device loop, USB link watcher) and waits for them on shutdown. `iap.Serve` owns one notification goroutine per session. All of them stop when the context ends.

## Link stages (`player.Link`)

Each stage is observed separately; none is inferred from another.

| Field | Source |
|---|---|
| `deviceExists` | `/dev/iap0` exists (`usblink`) |
| `deviceOpen` | the iAP loop holds the device open (`iap.RunDevice`) |
| `udcState` | `/sys/class/udc/*/state` text (`usblink`) |
| `hostConnected` | UDC state is set and not `not attached` |
| `configured` | UDC state is `configured` |
| `iapActive` | the current session decoded at least one valid command |
| `audioStreaming` | `/proc/asound/iPodUSB/pcm0p/sub0/status` says `RUNNING` and `hw_ptr` changed since the last poll |

`audioStreaming` does not come from the iAP Digital Audio exchange. `ipod_audio.c` in ipod-gadget (`ece6b7b`) advances `hw_ptr` only when USB isochronous transfers complete, that is, when the head unit reads audio.

ipod-gadget's `/dev/iap0` implements `.poll`, so Go's netpoller handles it and closing the file unblocks a pending `Read`. That is how cancellation interrupts the session (`TestCancelInterruptsBlockedRead` uses a FIFO for the same behaviour). A USB disconnect does not produce EOF on `/dev/iap0`, so the UDC state is the disconnect signal. Closing the last file descriptor deactivates the USB function, so the loop waits 1 s before reopening.

## BlueZ client

Sources: BlueZ 5.66 `doc/media-api.txt` (Debian Bookworm version).

- Player choice (`sync`): score each `MediaPlayer1` by its device. A `MediaTransport1` of that device in state `active` or `pending` adds 4, `Device1.Connected` adds 2, `Status=playing` adds 1. Ties go to the lowest object path. Players of a known disconnected device are skipped.
- Signals: `PropertiesChanged` from `org.bluez`, `InterfacesAdded/Removed`, `NameOwnerChanged` for `org.bluez`. Player property changes apply only when they come from the current player path, so a replaced player cannot overwrite state. Invalidated properties are re-read with `GetAll`.
- Values: `Track` fields `Title`, `Artist`, `Album` (string), `Duration`, `TrackNumber` (uint32); `Status`, `Position` (uint32 ms). A wrong type is logged as `ignoring ...` and skipped.
- Commands: `MediaPlayer1.Play/Pause/Next/Previous`. Only when no `MediaPlayer1` exists does the client fall back to the connected device's `MediaControl1`, whose methods media-api.txt marks `[Deprecated]`. No player and no control: `bluez.ErrNoPlayer`.
- Track identity: title, artist, album and `TrackNumber`. The same song played twice in a row with the same `TrackNumber` is not seen as a new track; the head unit's position just jumps back. Limit: AVRCP gives no unique track ID through `MediaPlayer1`.

## iAP

Framing and decoding come from oandrew/ipod v0.2.0. JaguarConnect adds its own packet splitter and a `recover` around the library's `UnmarshalCmd`, because the library panics on a length byte past the frame (`ipod.PacketReader`) and on some short payloads (found by fuzzing, e.g. `00 64 30`). One mutex serialises every write (responses and notifications), proven by `TestWritesDoNotInterleave` under `-race`.

Advertised lingoes (`RequestLingoProtocolVersion`): General 1.9, Simple Remote 1.2, Extended Remote 1.12, Digital Audio 1.2. Display Remote is not advertised and its commands get ACK `0x04` (bad parameter). `GetiPodOptionsForLingo` returns no options. Versions and the zero options follow Rockbox `apps/iap/iap-core.c` and `iap-lingo0.c`.

### Responses written in this repo

Evidence: Rockbox `apps/iap/iap-lingo0.c`, `iap-lingo4.c` (GPL; read as evidence only, no code copied). oandrew/ipod is not used as evidence.

| Command | Answer |
|---|---|
| General `RequestLingoProtocolVersion` for an unadvertised lingo | ACK `0x04` |
| General `GetiPodOptionsForLingo` | 0 (any lingo); ACK `0x04` for an unadvertised lingo |
| Ext `GetPlayStatus` (0x1C) | position ms, duration ms, state (0 stopped, 1 playing, 2 paused) |
| Ext `GetCurrentPlayingTrackIndex` (0x1E) | `Index-1`, or `-1` with no track |
| Ext `GetNumPlayingTracks` (0x35) | `Index`, or 0 with no track |
| Ext `GetIndexedPlayingTrackTitle/ArtistName/AlbumName` (0x20/0x22/0x24) | current track, ≤127 bytes cut on a UTF-8 rune boundary, NUL-terminated [assumed limit] |
| Ext `GetIndexedPlayingTrackInfo` (0x0C) type 0 | capabilities + duration; other info types ACK `0x04` |
| Ext `PlayControl` (0x29) | Toggle, Play, Pause, Stop (sent as Pause), Next, Previous → BlueZ; success ACK or ACK failed `0x02`; FF/REW etc. ACK failed |
| Ext `SetPlayStatusChangeNotification` (0x26) 1- and 4-byte forms | ACK; sets mask (bits 0 basic, 2 track index, 3 position) |
| Ext notification `PlayStatusChangeNotification` (0x27) | `0x00` stopped, `0x01`+u32 track index, `0x04`+u32 position ms; every 500 ms, only on change, only in extended UI mode |
| Ext unknown command | ACK `0x04` |
| Simple Remote `ContextButtonStatus` | play/pause, next, previous on press edge |
| Display Remote (any) | ACK `0x04` |

Queue model: the head unit sees a queue of `Index` tracks with the current one last. Every track change grows it by one, so index and count stay consistent. Titles for any index return the current track. [assumed: enough for display and next/previous; browsing is not supported.]

### Upstream handlers (oandrew/ipod, unchanged)

- General: `general.HandleGeneral` with this repo's `DeviceGeneral` (name `JaguarConnect`, serial `JC0001`, software version 7.1.2 [assumed], max payload 65535). Covers identify, IDPS tokens, remote UI mode, iPod name/version/serial/model, authentication, preferences, event notification, and the rest of the General lingo.
- Authentication: `GetiPodAuthenticationInfo` answers certificate version 1.1 with no certificate data; `GetiPodAuthenticationSignature` echoes the challenge. That is not a valid signature. A head unit that verifies the iPod will reject it. This is a compatibility limit; the project does not forge or bypass authentication.
- Digital Audio: `audio.HandleAudio` (`AccAck`, `RetAccSampleRateCaps`). The session calls `audio.Start` after the accessory sends authentication info, as upstream's client does. This does not prove audio flows; see `audioStreaming`.
- Extended Remote placeholders (hard-coded data): chapters, audiobook speed, artwork, database browsing (`ResetDBSelection`, `SelectDBRecord`, `GetNumberCategorizedDBRecords`, `RetrieveCategorizedDatabaseRecords`, `PlayCurrentSelection`, `SelectSortDBRecord`, `ResetDBSelectionHierarchy`, `GetDBiTunesInfo`, `GetUIDTrackInfo`, `GetDBTrackInfo`, `GetPBTrackInfo`), shuffle, repeat, display images, `SetCurrentPlayingTrack`.

## Traces

With `--trace-dir DIR`, each iAP session writes `DIR/iap-<UTC time>.trace` in oandrew/ipod's trace format (`<` from the head unit, `>` to it). The directory must exist; the app does not create it. If it is missing or not writable the error is logged and the session runs without a trace. Each file stops growing at 16 MiB; the newest 20 files are kept. The systemd unit passes `--trace-dir /var/lib/jaguarconnect/traces`, created by systemd-tmpfiles.

## Simulator (`--sim`)

```
web UI → headunit (iAP bytes) → net.Pipe → iap.RunDevice/Serve → bluez.Client → private dbus-daemon → fakebluez MediaPlayer1
                                                     <── state ──┘
head-unit display ← decoded from iAP responses and notifications
```

The head-unit panel controls send iAP `PlayControl`. The debug panel calls the BlueZ client directly and is labelled as bypassing iAP.

## Web API

- `GET /`: plain page.
- `GET /api/state`: `{"player": Snapshot, "events": [...], "headUnit": Display | null}`.
- `POST /api/debug/{play|pause|next|previous}`: direct to BlueZ.
- `POST /api/headunit/{cmd}`: through the simulated head unit; 404 outside `--sim`.
- 204 on success, 404 unknown command, 502 when the command fails.

The server listens on `127.0.0.1:8080` by default and has no authentication.
