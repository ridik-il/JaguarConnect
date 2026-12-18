# Architecture

`jaguarconnect` is one Go process. It reads playback state from BlueZ over D-Bus and answers a USB head unit that expects an iPod. The head unit talks iAP over ipod-gadget's `/dev/iap0`. Audio does not pass through this process: `bluealsa-aplay` plays it into the `iPodUSB` ALSA card.

## System

| Part | What | Source |
|---|---|---|
| OS | Raspberry Pi OS Lite (Bookworm, arm64) 2025-05-13, kernel `6.12.119+rpt-rpi-v8`, held | `deploy/image/`, `deploy/install.sh` |
| USB gadget | ipod-gadget `ece6b7b` modules `g_ipod_audio`, `g_ipod_hid`, `g_ipod_gadget`, prebuilt for that kernel | `deploy/kernel/build-modules.sh`, `dist/modules/6.12.119+rpt-rpi-v8/BUILDINFO` |
| Audio | `bluealsa-aplay --single-audio --pcm=plughw:CARD=iPodUSB,DEV=0 --pcm-period-time=20000 --pcm-buffer-time=320000` | `deploy/systemd/bluealsa-aplay-ipod.service` |
| App | `/usr/local/bin/jaguarconnect --trace-dir /var/lib/jaguarconnect/traces` | `deploy/systemd/jaguarconnect.service` |

The card takes only 44100 Hz, S16_LE, stereo, so a 48 kHz phone stream goes through ALSA's plug rate converter (`speexrate_medium`, falling back to `linear`). That converter resamples at the ratio of the two period sizes, not of the sample rates. With bluealsa-aplay's default 100 ms period, the card's period is clamped to 1024 frames and the 48 kHz side gets 1115, so 48 kHz audio would be consumed about 400 ppm too fast and drop out roughly every 15 minutes [assumed: derived from `ipod_audio.c` limits and loopback measurements, not measured on the Pi]. A 20 ms period is 882 frames at 44.1 kHz and 960 at 48 kHz, so the ratio is exact; 320 ms is 16 periods and fits the card's limits ([test/results/audio-realtime.md](test/results/audio-realtime.md), F1). `--single-audio`: a hardware card cannot mix streams, so one phone plays at a time.

Install routes: the release image (`jaguarconnect-v0.1.0-rc1-arm64.img.xz`) or the offline bundle (`jaguarconnect-install.tar.gz`, `deploy/install.sh --offline`) on the pinned stock image ([INSTALLATION.md](INSTALLATION.md), [docs/image-build.md](docs/image-build.md)).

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
| `cmd/jaguarconnect` | Flags, signal handling, wiring. Exit 1 on a fatal error (HTTP listen, simulator start), 0 on SIGINT/SIGTERM. `--version` and the first log line give the module version and VCS stamp from `runtime/debug.ReadBuildInfo`. |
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
| Ext `PlayCurrentSelection` (0x28) | `MediaPlayer1.Play`; ACK success or failed `0x02` |
| Ext `SetCurrentPlayingTrackChapter` (0x04), `SetAudiobookSpeed` (0x0B), `ResetDBSelection` (0x16), `SelectDBRecord` (0x17), `SetShuffle` (0x2E), `SetRepeat` (0x31), `SetDisplayImage` (0x32), `SetCurrentPlayingTrack` (0x37), `SelectSortDBRecord` (0x38) | ACK failed `0x02`. Rockbox documents an ACK with the command status as the reply to each; AVRCP through BlueZ gives us no way to carry them out |
| Ext `GetDBiTunesInfo` (0x3C), `GetUIDTrackInfo` (0x3E), `GetDBTrackInfo` (0x40), `GetPBTrackInfo` (0x42) | ACK `0x04`, Rockbox's default for commands it does not implement |
| Ext unknown command | ACK `0x04` |
| Simple Remote `ContextButtonStatus` | play/pause, next, previous on press edge |
| Display Remote (any) | ACK `0x04` |
| General `GetiPodAuthenticationInfo` (0x1A), `GetiPodAuthenticationSignature` (0x1D) | ACK failed `0x02`, as Rockbox `iap-lingo0.c` does. See Authentication |
| General `AckiPodAuthenticationInfo` (0x1C), `AckiPodAuthenticationStatus` (0x1F) | no reply, as in Rockbox; logged |
| General command 0xEE (iAP2 detect) and other unknown General commands | ACK `0x04` |
| Unhandled lingo (e.g. 0x06) | no reply (Rockbox `iap-core.c`) |

Queue model: the head unit sees a queue of `Index` tracks with the current one last. Every track change grows it by one, so index and count stay consistent. Titles for any index return the current track. [assumed: enough for display and next/previous; browsing is not supported.]

### Upstream handlers (oandrew/ipod, unchanged)

- General: `general.HandleGeneral` with this repo's `DeviceGeneral` (name `JaguarConnect`, serial `JC0001`, software version 7.1.2 [assumed], max payload 65535). Covers identify, IDPS tokens, remote UI mode, iPod name/version/serial/model, accessory authentication, preferences, event notification, and the rest of the General lingo. The iPod-authentication commands never reach it (see Authentication).
- Digital Audio: `audio.HandleAudio` (`AccAck`, `RetAccSampleRateCaps`). The session calls `audio.Start` after the accessory sends authentication info, as upstream's client does. This does not prove audio flows; see `audioStreaming`.
- Extended Remote placeholders (hard-coded data, read-only queries only): chapter info, play status and name (`GetCurrentPlayingTrackChapter*`), `GetAudiobookSpeed`, artwork (`GetArtworkFormats`, `GetTrackArtworkData` → ACK failed, `GetTrackArtworkTimes`), `GetNumberCategorizedDBRecords` (1), `RetrieveCategorizedDatabaseRecords` (empty), `ResetDBSelectionHierarchy` (ACK failed), `GetShuffle` and `GetRepeat` (off), `GetMonoDisplayImageLimits` and `GetColorDisplayImageLimits` (640×960). Every command that would change something is answered by this repo (table above).

## Authentication

iAP has two directions. Every step is logged as `auth <stage> <direction>: <result>`, with the stage and direction names of [docs/research/authentication.md](docs/research/authentication.md). The lines appear in the journal and the UI's event log; the trace holds the bytes.

| Direction | Head unit sends | JaguarConnect sends | Log |
|---|---|---|---|
| iPod authentication (`requested-by-host`: the head unit checks the iPod) | `GetiPodAuthenticationInfo` 0x1A | General ACK, status `0x02` failed: `55 04 00 02 02 1A DE` (with a transaction ID after StartIDPS: `55 06 00 02 tt tt 02 1A cs`) | `auth ipod-certificate requested-by-host: unsupported (ACK 0x02)` |
| | `GetiPodAuthenticationSignature` 0x1D | `55 04 00 02 02 1D DB` | `auth ipod-signature requested-by-host: unsupported (ACK 0x02)` |
| | `AckiPodAuthenticationInfo` 0x1C | nothing | `auth ipod-certificate requested-by-host: rejected (status 0xNN)`, or `accepted (status 0x00)` |
| | `AckiPodAuthenticationStatus` 0x1F | nothing | `auth ipod-status requested-by-host: rejected (status 0xNN)`, or `accepted (status 0x00)` |
| Accessory authentication (`accessory-to-ipod`: the iPod checks the head unit, the normal iPod role; oandrew/ipod handler) | `IdentifyDeviceLingoes` with a device ID | ACK, then `GetDevAuthenticationInfo` 0x14 | `auth accessory-certificate accessory-to-ipod: requested` |
| | `RetDevAuthenticationInfo` 0x15 | after the last section: `AckDevAuthenticationInfo` 0x16 status 0, and for version 2 `GetDevAuthenticationSignature` 0x17 with an all-zero challenge | `... received section n/m, version X.Y`; `auth accessory-signature accessory-to-ipod: requested` |
| | `RetDevAuthenticationSignature` 0x18 | `AckDevAuthenticationStatus` 0x19 status 0 "passed" (`00 19 00`) | `... received`; `auth accessory-status accessory-to-ipod: sent passed (not verified)` |

JaguarConnect never sends `RetiPodAuthenticationInfo` (0x1B) or `RetiPodAuthenticationSignature` (0x1E). `TestNoPathSendsIPodAuthenticationData` sends every General command and checks each reply, and the fuzz target checks the same on random input. A head unit that requires iPod authentication will stop after 0x1A or 0x1D; that is a compatibility limit.

The accessory direction accepts the head unit without checking its certificate or signature. The project has no Apple root certificate to check them against, and the challenge is all zeros. Not checking weakens only our own side; it sends no credentials.

If the UDC state turns `not attached` after an authentication step, the session logs `auth <stage> <direction>: host disconnected <t> after <result>`. A disconnect is not logged as a rejection; only a non-zero status in 0x1C or 0x1F is. If the session stays at its last authentication step for 10 s without lingo setup or any non-General command, it logs `stall after <stage> <direction> for 10s` once [assumed: 10 s].

Other protocols: the iAP2 detect sequence `FF 55 02 00 EE 10` decodes as General command 0xEE and gets ACK `0x04` (`55 04 00 02 04 EE 08`), never an echo; logged as `protocol iap2-detect requested-by-host: unsupported (ACK 0x04)`. A packet for a lingo we do not handle gets no reply, as in Rockbox, and is logged as `protocol lingo 0xNN cmd 0xNN: unsupported (no reply)`. Neither sets `iapActive`.

## Traces

With `--trace-dir DIR`, each iAP session writes `DIR/iap-<UTC time>.trace` in oandrew/ipod's trace format (`<` from the head unit, `>` to it). The directory must exist; the app does not create it. If it is missing or not writable the error is logged and the session runs without a trace. Each file stops growing at 16 MiB and the newest 4 files are kept, so traces use at most 64 MiB. The systemd unit passes `--trace-dir /var/lib/jaguarconnect/traces`, created by systemd-tmpfiles.

## Simulator (`--sim`)

```
web UI → headunit (iAP bytes) → net.Pipe → iap.RunDevice/Serve → bluez.Client → private dbus-daemon → fakebluez MediaPlayer1
                                                     <── state ──┘
head-unit display ← decoded from iAP responses and notifications
```

The head-unit panel has two sets of controls, because which lingo the car's buttons use is unknown: Extended Remote `PlayControl`, and Simple Remote `ContextButtonStatus` press and release (play/pause, next, previous). The debug panel calls the BlueZ client directly and is labelled as bypassing iAP.

## Web API

- `GET /`: plain page.
- `GET /api/state`: `{"player": Snapshot, "events": [...], "headUnit": Display | null}`.
- `POST /api/debug/{play|pause|next|previous}`: direct to BlueZ.
- `POST /api/headunit/{play|pause|next|previous}`: simulated head unit, Extended Remote `PlayControl`; 404 outside `--sim`.
- `POST /api/headunit/button/{play-pause|next|previous}`: simulated head unit, Simple Remote button press; 404 outside `--sim`.
- 204 on success, 404 unknown command or button, 502 when the command fails.

The server listens on `127.0.0.1:8080` by default and has no authentication.
