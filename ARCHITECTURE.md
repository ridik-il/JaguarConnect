# Architecture

`jaguarconnect` is one Go process. It reads playback state from BlueZ over D-Bus and answers a USB head unit that expects an iPod. The head unit talks iAP over ipod-gadget's `/dev/iap0`. Audio does not pass through this process: `bluealsa-aplay` plays it into the `iPodUSB` ALSA card.

## System

| Part | What | Source |
|---|---|---|
| OS | Raspberry Pi OS Lite (Bookworm, arm64) 2025-05-13, kernel `6.12.119+rpt-rpi-v8`, held | `deploy/image/`, `deploy/install.sh` |
| USB gadget | ipod-gadget `ece6b7b` modules `g_ipod_audio`, `g_ipod_hid`, `g_ipod_gadget`, prebuilt for that kernel | `deploy/kernel/build-modules.sh`, `dist/modules/6.12.119+rpt-rpi-v8/BUILDINFO` |
| Audio | `bluealsa-aplay --pcm=plughw:CARD=iPodUSB,DEV=0 --pcm-period-time=20000 --pcm-buffer-time=320000` | `deploy/systemd/bluealsa-aplay-ipod.service` |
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
| `hidActive` | the host has sent at least one HID report since it connected |
| `iapActive` | one of those reports held a valid iAP command |
| `audioStreaming` | `/proc/asound/iPodUSB/pcm0p/sub0/status` says `RUNNING` and `hw_ptr` changed since the last poll |

`configured` is also true when the host picked the mass-storage configuration. None of the first five fields shows that a head unit accepts us as an iPod; `hidActive` and `iapActive` are the first that depend on it speaking iAP.

`audioStreaming` does not come from the iAP Digital Audio exchange. `ipod_audio.c` in ipod-gadget (`ece6b7b`) advances `hw_ptr` only when USB isochronous transfers complete, that is, when the head unit reads audio.

ipod-gadget's `/dev/iap0` implements `.poll`, so Go's netpoller handles it and closing the file unblocks a pending `Read`. That is how cancellation interrupts the session (`TestCancelInterruptsBlockedRead` uses a FIFO for the same behaviour). The driver guards reads and writes with one mutex, and in non-blocking mode a call that finds it taken gets `EAGAIN` without a later wake-up. A notification that met a read therefore hung, with every answer behind it, until the head unit sent something else. `iap.OpenFile` returns a file whose read and write system calls never overlap. `TestGadgetAnswersWhileNotifying` (build tag `gadget`) runs against the real driver on `dummy_hcd`: without this it stopped within seconds, with it 20000 requests were answered. A USB disconnect does not produce EOF on `/dev/iap0`, so the UDC state is the disconnect signal: when it is known and neither `configured` nor `suspended`, and no report has arrived for 2 s, the session is reset as for a newly plugged iPod, and `head unit disconnected (UDC state "...")` is logged. A suspended device keeps its address and configuration (USB 2.0, 9.1.1.6), and a host resumes without identifying again, so the session stays. In `not attached`, `attached`, `powered`, `default` (after a bus reset) and `addressed` there is no active configuration: the HID function is off and the host has to start over. dwc2, the Pi's controller, never reports `suspended` (Linux 6.12.119, `drivers/usb/dwc2/gadget.c`): there a suspend leaves `configured`, and a bus reset or unplug gives `not attached`. The 2 s cover the one-second poll, which can lag behind the first reports after a connect. If the controller keeps saying `configured` after an unplug, the next `IdentifyDeviceLingoes` or `StartIDPS` resets the session. Closing the last file descriptor deactivates the USB function, so the loop waits 1 s before reopening.

Opening `/dev/iap0` presents the iPod to the head unit. The loop opens it 15 s after boot (`CLOCK_BOOTTIME`), phone or not, or at once after a restart past that, and logs `iap: device open, presenting at <t> s after boot`. Until December 2026 it first waited up to 60 s for the phone's media player, because the 2014 Jaguar XF's first `PlayCurrentSelection` and play/pause failed without a phone; `PlayCurrentSelection` now answers OK without a phone (table below). In car tests 3 and 4 (2026-12-22/23) the car offered its sample rates unasked, and entered extended mode before authentication finished, only in the two boots where the iPod appeared 14.9–15.5 s after boot; at 10.9–11.1 s and at 20.9–29.5 s it did not. Two boots against ten is a correlation, not proof. When the car offers no rates within 2 s of the Digital Audio protocol version reply, the loop closes the device (the USB pull-up drops) and reopens it after 15, 30 and 45 s, one sweep per run (`docs/design/jaguar-audio-open.md`, item 8). Both units skip `basic.target` (`DefaultDependencies=no`), so the gadget is ready at about 10–11 s on every boot and the 15 s wait sets the presentation time. Every car boot is a power cut, so journald flushes a damaged journal for 0.4–7.5 s, and `basic.target` waited for that flush (20.3 s in one boot). `jaguarconnect.service` does not wait for `bluetooth.service`, which held the start 0.3–3.3 s behind the gadget unit. The gadget unit sets the group and mode of `/dev/iap0` itself, in case udevd has not applied the rule yet. The app unit dropped `PrivateTmp`, which would order it after `systemd-tmpfiles-setup.service` and so after the flush.

## BlueZ client

Sources: BlueZ 5.66 `doc/media-api.txt` (Debian Bookworm version).

- Player choice (`sync`): score each `MediaPlayer1` by its device. A `MediaTransport1` of that device in state `active` or `pending` adds 8, `Device1.Connected` adds 4, being the player that the device's `MediaControl1.Player` names adds 2, `Status=playing` adds 1. When the phone switches apps, BlueZ 5.66 (`profiles/audio/avrcp.c`) creates a new player, points `MediaControl1.Player` at it and stops updating the old one. Ties go to the lowest object path. Players of a known disconnected device are skipped.
- Signals: `PropertiesChanged` from `org.bluez`, `InterfacesAdded/Removed`, `NameOwnerChanged` for `org.bluez`. Player property changes apply only when they come from the current player path, so a replaced player cannot overwrite state. Invalidated properties are re-read with `GetAll`.
- Values: `Track` fields `Title`, `Artist`, `Album` (string), `Duration`, `TrackNumber` (uint32); `Status`, `Position` (uint32 ms). `Duration` and `Position` 0xFFFFFFFF mean "unknown" in AVRCP and are ignored. A wrong type is logged as `ignoring ...` and skipped.
- Commands: `MediaPlayer1.Play/Pause/Next/Previous`. Only when no `MediaPlayer1` exists does the client fall back to the connected device's `MediaControl1`, whose methods media-api.txt marks `[Deprecated]`. No player and no control: `bluez.ErrNoPlayer`.
- Track identity: title, artist, album and `TrackNumber`. The same song played twice in a row with the same `TrackNumber` is not seen as a new track; the head unit's position just jumps back. Limit: AVRCP gives no unique track ID through `MediaPlayer1`.

## iAP

Framing and decoding come from oandrew/ipod v0.2.0. JaguarConnect adds its own packet splitter and a `recover` around the library's `UnmarshalCmd`, because the library panics on a length byte past the frame (`ipod.PacketReader`) and on some short payloads (found by fuzzing, e.g. `00 64 30`). One mutex serialises every write (responses and notifications), proven by `TestWritesDoNotInterleave` under `-race`.

HID reports: the session has its own report table, taken from ipod-gadget's descriptor (`gadget/ipod.h`): IDs 1-4 to the head unit (11, 13, 19, 62 data bytes), IDs 5-9 from it. oandrew/ipod's `DefaultReportDefs` marks all nine as ours, so it sends frames over 62 bytes as report 9, which the host drops. The simulator uses the mirrored table.

Session state (UI mode, notification mask, held buttons, authentication step, the facts in `player.headUnit`) belongs to one head unit. It is cleared on `IdentifyDeviceLingoes`, on `StartIDPS` and on a disconnect.

Advertised lingoes (`RequestLingoProtocolVersion`): General 1.9, Simple Remote 1.2, Display Remote 1.5, Extended Remote 1.12, Digital Audio 1.2. `GetiPodOptionsForLingo` returns no options. Versions and the zero options follow Rockbox `apps/iap/iap-core.c` and `iap-lingo0.c`.

Display Remote was refused with ACK `0x04` until 2026-12-22. In its first trace the 2014 Jaguar XF identified with General, Display Remote, Extended Interface and Digital Audio (`0x419`), asked the version of General and then of Display Remote while it signed the challenge, and sent nothing more after the refusal. That the refusal ended the session is likely, not proven.

### Responses written in this repo

Evidence, all read only, no code copied; oandrew/ipod itself is not used as evidence:

- Rockbox `apps/iap/iap-lingo0.c`, `iap-lingo3.c`, `iap-lingo4.c`, `iap-core.c`.
- libiap (github.com/mojyack/libiap, `ad06cdf`), an independent iPod-side implementation that cites the Accessory Firmware Specification.
- Captures of real cars and accessories in the issues of github.com/oandrew/ipod-gadget and oandrew/ipod. They show which commands cars send and which answers they carried on after. None is from a Jaguar.

| Command | Answer |
|---|---|
| General `RequestLingoProtocolVersion` for an unadvertised lingo | ACK `0x04` |
| General `GetiPodOptionsForLingo` | 0 (any lingo); ACK `0x04` for an unadvertised lingo |
| Ext `GetPlayStatus` (0x1C) | position ms, duration ms, state (0 stopped, 1 playing, 2 paused); all zero (stopped) until playback starts (below) |
| Ext `GetCurrentPlayingTrackIndex` (0x1E) | 0, phone or not, from the start (one-track queue, below) |
| Ext `GetNumPlayingTracks` (0x35) | 1, phone or not, from the start |
| Ext `GetIndexedPlayingTrackTitle/ArtistName/AlbumName` (0x20/0x22/0x24) | current track, ≤127 bytes cut on a UTF-8 rune boundary, NUL-terminated [assumed limit] |
| Ext `GetIndexedPlayingTrackInfo` (0x0C) | type 0: capabilities + duration; types 1-7 (podcast, date, description, lyrics, genre, composer, artwork count): empty; others ACK `0x04` |
| Ext `PlayControl` (0x29) | Toggle, Play, Pause, Stop (sent as Pause), Next, Previous → BlueZ; success ACK at once, before BlueZ answers (a D-Bus call can take 5 s; the commands run in order after the answer, and a failure is logged and counted; with 16 waiting a new one is dropped, and those still waiting when the session ends are dropped, each with a log line); FF/REW etc. ACK failed. Toggle flips the state that `GetPlayStatus` and the play status and position notifications report at once and sends the phone the flipped command; that state holds until BlueZ reports it or 3 s pass [assumed: BlueZ reported a pause 0.7 s late in car test 3], and explicit play or pause drop it. Before, toggle read the phone's state: the Jaguar sent four toggles in 0.6 s while BlueZ still said "playing", and all four paused the phone. Rockbox `iap-lingo4.c` 0x0029 toggles from its own player state. The Simple Remote play/pause button does the same |
| Ext `SetPlayStatusChangeNotification` (0x26) 1- and 4-byte forms | ACK; sets mask (bits 0 basic, 1 extended status, 2 track index, 3 position). The 1-byte form sets bits 0, 2 and 3 |
| Ext notification `PlayStatusChangeNotification` (0x27) | `0x00` stopped, `0x01`+u32 track index (always 0, sent for each new track as alexankitty/ipod `cmd/ipod/main.go` does, so the head unit reads the titles again), `0x04`+u32 position ms, `0x06`+u8 status (`0x02` stopped, `0x0A` playing, `0x0B` paused); every 500 ms, only on change, only in extended UI mode |
| Ext `PlayCurrentSelection` (0x28) | `MediaPlayer1.Play`; ACK success, any index, also when the phone is not there (alexankitty/ipod answers so; the Jaguar got failed `0x02` four times right after it identified in car test 2). Then `TrackNewAudioAttributes` again, at most once per 5 s, once the rate was announced after authentication (not after the answer to the offered rates alone) (alexankitty/ipod `lingo-extremote/handler.go`, for a Mini F56 that reopens its stream on the command) |
| Ext `SetCurrentPlayingTrack` (0x37) | index 0: as `PlayCurrentSelection`, ACK success; other indexes ACK `0x04`, as Rockbox answers an index past the queue |
| Ext `SetShuffle` (0x2E), `SetRepeat` (0x31) | ACK success, nothing done, as alexankitty/ipod; Rockbox also answers OK. The Jaguar sends `SetRepeat 02 01` while it sets up and got failed `0x02` in car test 3 |
| Ext `SelectDBRecord` (0x17), `SelectSortDBRecord` (0x38) | ACK success, nothing done: the selection is always the phone's queue, which `PlayCurrentSelection` then plays. Rockbox `select_db_record` answers both with ACK success and sorts nothing. The 2014 Jaguar XF sends 0x38 six times, then `PlayCurrentSelection`. Logged once per head unit session |
| Ext `SetCurrentPlayingTrackChapter` (0x04), `SetAudiobookSpeed` (0x0B) | ACK failed `0x02`. Rockbox documents an ACK with the command status as the reply to each; AVRCP through BlueZ gives us no way to carry them out |
| Ext `ResetDBSelection` (0x16), `ResetDBSelectionHierarchy` (0x3B), `SetDisplayImage` (0x32) | ACK success, nothing done: there is no selection and no screen. Cars send these while setting up |
| Ext `GetNumberCategorizedDBRecords` (0x18), `RetrieveCategorizedDatabaseRecords` (0x1A) | 1 record in every category, phone or not; record 0 is named after the current track's artist, album or title, playlists "JaguarConnect", anything else or a missing name "Bluetooth"; any other offset gets one record at that index, so no request goes unanswered. JLR head units of the same family showed "Device Error" for an iPod with an empty library |
| Ext `GetDBiTunesInfo` (0x3C), `GetUIDTrackInfo` (0x3E), `GetDBTrackInfo` (0x40), `GetPBTrackInfo` (0x42) | ACK `0x04`, Rockbox's default for commands it does not implement |
| Ext unknown command | ACK `0x04` |
| Simple Remote `ContextButtonStatus` | play/pause, next, previous on press edge |
| General `SetUIMode` (0x37) | ACK, and the mode is set; most captured cars enter extended mode this way |
| Display Remote `GetPlayStatus` (0x0F) | state (0 stopped, 1 playing, 2 paused), track index, duration ms, position ms; all zero when stopped |
| Display Remote `GetiPodStateInfo` (0x0C) | position ms and s, track index, chapter (none: count 0, chapter `0xFFFF`), play status from the player; volume: not muted, 255 [assumed: the phone's volume is not known]; power: external, as Rockbox on a charger; equalizer 0; shuffle, repeat, alarm, backlight, hold, sound check, audiobook speed off; date and time of the Pi; other types ACK `0x04` |
| Display Remote `SetiPodStateInfo` (0x0E) | play status: playing → Play, paused or stopped → Pause (ACK success at once, as Ext `PlayControl`), end of FF/REW → ACK only, FF/REW → ACK failed; track index: as `SetCurrentPlayingTrack`; volume: ACK, nothing done [assumed]; equalizer 0 ACK, others `0x04`; position, chapter, shuffle, repeat, date, alarm, backlight, sound check, audiobook speed: ACK failed `0x02`; others `0x04` |
| Display Remote `SetCurrentPlayingTrack` (0x11) | in the queue model: current track ACK, next → Next, previous → Previous, earlier ACK failed, past the end `0x04` |
| Display Remote `GetIndexedPlayingTrackInfo` (0x12) | current track whatever the index: capabilities + duration, artist, album, title (as the Ext strings), empty genre, composer, chapter, lyrics; no artwork; other types `0x04` |
| Display Remote `GetNumPlayingTracks` (0x14) | as Ext 0x35 |
| Display Remote `SetRemoteEventNotification` (0x08), `GetRemoteEventStatus` (0x0A) | ACK; sets the event mask. `RemoteEventNotification` (0x09) every 500 ms, only on change, in any UI mode: `0x00`+u32 position ms, `0x0F`+u16 position s, `0x01`+u32 track index, `0x03`+u8 play status. The status returns the events sent since it was last asked |
| Display Remote equalizer (0x01, 0x03, 0x04, 0x06), sound check (0x1C, 0x1E), battery (0x1A), artwork (0x16, 0x18, 0x1F) | as Rockbox: one profile 0 "Default"; sound check off, turning it on fails; external power; no artwork formats, artwork data `0x04`, no artwork times |
| Display Remote unknown command | ACK `0x04` |
| General `GetDevAuthenticationSignature` (0x17), sent by us | retry counter 1, as in Rockbox and libiap (upstream: 0) |
| General `GetiPodAuthenticationInfo` (0x1A), `GetiPodAuthenticationSignature` (0x1D) | ACK failed `0x02`, as Rockbox `iap-lingo0.c` does. See Authentication |
| General `AckiPodAuthenticationInfo` (0x1C), `AckiPodAuthenticationStatus` (0x1F) | no reply, as in Rockbox; logged |
| General command 0xEE (iAP2 detect) and other unknown General commands | ACK `0x04` |
| Unhandled lingo (e.g. 0x06) | no reply (Rockbox `iap-core.c`) |
| Any command whose handling panics | dropped, no reply, logged as `dropping command … : panic: …`; the session goes on |

Stopped view: until the head unit's first play command (`PlayCurrentSelection`, `PlayControl` toggle or play, `SetCurrentPlayingTrack(0)`, the Simple Remote play/pause or play button), `GetPlayStatus` reports a stopped iPod with length and position 0, and play status notifications report stopped, with no positions. The queue of one track, its titles and track index notifications are real from the start. The 2014 Jaguar XF sent `PlayCurrentSelection` four times and began reading the audio endpoint 0.75 s later only in the session that was told "stopped" after it entered extended mode; told "paused", it sent neither (car test 3). In that session it sent `PlayCurrentSelection` four times again at 223.8 s and 231.3 s, each after a "stopped" notification while it was told of two tracks, and in another session it read the titles with one track. The play/pause toggle (Extended Remote 0x01, Simple Remote button) means play while the view is stopped or the phone has no media player. A toggle within 1 s of the start of playback, of any `PlayCurrentSelection` or of the last toggle, ignored ones included, is answered and ignored, so a burst counts once: in the session whose audio endpoint was read, the Jaguar sent `PlayCurrentSelection` four times at 17.71-17.78 s and then seven toggles 0.19 s apart at 18.68-20.07 s; in another session four toggles in 0.6 s left the phone paused. A play without a BlueZ media player answers success and is sent once the player appears; a pause from the head unit or a new session drops it. In the session whose audio endpoint was read, the phone was absent until 170 s, and `PlayCurrentSelection` got "no Bluetooth media player" four times. The first play command logs `iap: car started playback (0x28)` (or the command's name). It starts over with each identification and unplug. [assumed: one track with real titles before the first play does not keep the Jaguar from sending `PlayCurrentSelection`; untested in the car.]

Queue model: over the Extended Remote the head unit sees a queue of one track, the current one, at index 0, as in alexankitty/ipod (`lingo-extremote/handler.go`, `GetNumPlayingTracks`, `GetCurrentPlayingTrackIndex`). Titles and track info for any index return the current track. A new track sends the track index notification (0) and the head unit reads the titles again. Until December 2026 the queue grew by one track per change; in car test 3 the Jaguar then read index 0 again after a track change and got the new track, with another length than it had read for index 0 before. The Display Remote keeps the growing queue (`queue()`), unchanged. [assumed: browsing is not supported.]

### Upstream handlers (oandrew/ipod, unchanged)

- General: `general.HandleGeneral` with this repo's `DeviceGeneral` (name `JaguarConnect`, serial `JC0001`, software version 7.1.2 [assumed], max payload 65535). Covers identify, IDPS tokens, remote UI mode, iPod name/version/serial/model, accessory authentication, preferences, event notification, and the rest of the General lingo. The iPod-authentication commands never reach it (see Authentication).
- Digital Audio: `audio.HandleAudio` builds `TrackNewAudioAttributes`. When it is asked for, and the refusals, are this repo's; see Digital audio negotiation.
- Extended Remote placeholders (hard-coded data, read-only queries only): chapter info, play status and name (`GetCurrentPlayingTrackChapter*`), `GetAudiobookSpeed`, artwork (`GetArtworkFormats`, `GetTrackArtworkData` → ACK failed, `GetTrackArtworkTimes`), `GetShuffle` and `GetRepeat` (off), `GetMonoDisplayImageLimits` and `GetColorDisplayImageLimits` (640×960). Every command that would change something is answered by this repo (table above).

## Digital audio negotiation

The iPod announces the rate it will use, 44100 Hz; it never asks for the head unit's rates (`GetAccSampleRateCaps`, `0A 02`). The head unit opens the USB audio stream itself. The result is in `player.headUnit.digitalAudio`; it does not prove that audio flows (see `audioStreaming`).

| Step | Bytes (without transaction IDs) | Log |
|---|---|---|
| After authentication: iPod announces 44100 Hz, `TrackNewAudioAttributes`; state `requested` unless already `accepted` | `0A 04 00 00 AC 44` + 8 zero bytes | `digital audio: announcing 44100 Hz after authentication` |
| No `AccAck` for it within 2 s: resent, 5 times at most | the same | after the last, `digital audio: no ACK for 44100 Hz after 6 announcements` |
| Head unit lists its rates unasked, `RetAccSampleRateCaps` | `0A 03` + u32 Hz each | `digital audio: head unit offers [32000 44100 48000] Hz` |
| 44100 is in the list: iPod announces it, `TrackNewAudioAttributes` | `0A 04 00 00 AC 44` + 8 zero bytes (sound check, volume) | `digital audio: head unit accepts 44100 Hz` |
| 44100 is not in the list: iPod refuses, `iPodAck` | `0A 01 04 03` | `digital audio: refused: head unit does not offer 44100 Hz` |
| Head unit acknowledges, `AccAck` | `0A 00 00 04` | `digital audio: head unit acknowledged 44100 Hz`, state `accepted`, resending stops; with another status `digital audio: refused by the head unit (status 0xNN for command 0xNN)` |

Why announce without asking: in car tests 2 and 3 (2026-12-22) the 2014 Jaguar XF took 56–57 s to sign and then waited silently after 0x19. It never answered `GetAccSampleRateCaps` (5 sent, none answered, nothing followed). Twice its silence ended the moment it got `TrackNewAudioAttributes` 44100 Hz, sent then only by accident on a track change; it acknowledged at once, went on polling, and once set 44.1 kHz on the audio endpoint 2 s later. Each of its unasked lists offered 32, 44.1 and 48 kHz. It did not acknowledge the answer to its list sent before authentication, nor every later announcement, so the one after 0x19 is resent every 2 s, 5 times at most [assumed: interval and limit; nuxcodes/rockpod quotes the specification, "resent until it is acknowledged", without either].

The announcement goes out:

1. After `AckDevAuthenticationStatus` (0x19), the same for `IdentifyDeviceLingoes` and IDPS, also when the head unit authenticates again. The 2014 Jaguar XF signs (first trace, 2026-12-22). libiap does this ([iap.c](https://github.com/mojyack/libiap/blob/ad06cdfc66f5db55d16b741df265269309105af3/src/iap/iap.c), `handle_in_auth`; its `docs/log.txt` shows a real accessory answering), Apple's patent [US 7826318](https://patents.google.com/patent/US7826318B2/en) authenticates (step 904) before it requests the rates (908), and nuxcodes/rockpod quotes the accessory specification: digital audio requires authentication.
   Until December 2026 JaguarConnect asked as oandrew/ipod does, after the certificate and before `AckDevAuthenticationInfo`. Most captured hosts answer that. A Ford Sync 2 ([ipod-gadget 28](https://github.com/oandrew/ipod-gadget/issues/28)), a Panasonic SC-PMX90 (same issue) and a Yamaha CRX-332 ([25](https://github.com/oandrew/ipod-gadget/issues/25)) never do, and a Sony STR-DH550 ([10](https://github.com/oandrew/ipod-gadget/issues/10)) answers only after 0x19. A host that identifies like the Ford answered when asked after 0x19 ([4](https://github.com/oandrew/ipod-gadget/issues/4)). That the late request cures the silent ones is likely, not shown; the Ford's owner also reports having had audio for a while, although no posted trace holds an answer.
2. After the certificate for authentication version 1, which has no signature step here.
3. At once when `IdentifyDeviceLingoes` lists the lingo (bit 10) with device ID 0, that is, the head unit declines authentication [assumed: every captured host that lists the lingo has device ID 0x200; podbox 4255947 does the same]. It cannot affect a host that authenticates.

A head unit that was asked for its certificate and never sends it, or that never signs, gets no announcement: an iPod requires authentication first. It stays at `none`, after `auth accessory-certificate accessory-to-ipod: requested` or `auth accessory-signature accessory-to-ipod: requested`, unless it offers its rates unasked. The first usable list counts: once 44100 Hz is accepted, another list is not answered until the next identification. A head unit that refused, or whose list lacks 44100 Hz, gets no announcement.

Until 2026-12-22 the iPod also asked 2 s after the challenge if the signature had not come, for a Renault Megane III that signs after 57.5 s ([podbox 2a0046d](https://github.com/anthonyfletcher/podbox/commit/2a0046daa53ec96c562132a7b97cf4282c1f4f23)). The Jaguar took longer than 2 s, so it got that request before its signature, while it was asking for lingo versions. The fallback was an assumption and is gone.

The exchange runs once per identification, which is also what cars repeat when the source is selected again (several in one trace in issues 4, 15 and 21).

`TrackNewAudioAttributes` is then sent again for every new track, before the track index notification and whether or not notifications are on. That includes the time when the announcement after authentication is still unacknowledged, or was given up after 6 sends: in car test 3 the Jaguar ended its wait after 0x19 on the announcement for a new track. The iPod advertises Digital Audio 1.2, and nuxcodes/rockpod ([iap-core.c](https://github.com/nuxcodes/rockpod/blob/951d17c/apps/iap/iap-core.c), `iap_send_audio_attrs`) quotes the accessory specification: from version 1.01 on it goes out before every track and "is resent until it is acknowledged". [podbox af0540f](https://github.com/anthonyfletcher/podbox/commit/af0540ffcf47838183d5c4b0091b157815e8713e) announces every track too. Apple's patent has a variant that sends nothing while the rate stays the same (step 916) and makes the acknowledgement optional. [assumed: no capture shows the command for a second track; ipod-gadget, which played on the cars of issues 15 and 17, sends it only once per identification]

- Only a new track index of the phone triggers it: not play/pause, not a position, and no command of the head unit. A Mini answers it, or the track index, with `PlayCurrentSelection`, and a fork of oandrew/ipod that reported the track again in answer to that looped ([de35404](https://github.com/alexankitty/ipod/commit/de35404c3e754470e9b68a3e2db2214ebb16876f), [aac35eb](https://github.com/alexankitty/ipod/commit/aac35eb65b1ccda3696b293809fc42e22867778d)). Here `PlayCurrentSelection` sends the rate at most once per 5 s and never a track, so the two cannot loop. That Mini also reopens its audio stream on the command, so a short gap at a track change is possible.
- The announcement for a new track is not resent without an acknowledgement; only the one after authentication is (above). `PlayCurrentSelection` also sends it, at most once per 5 s (Extended Remote table).

## Authentication

iAP has two directions. Every step is logged as `auth <stage> <direction>: <result>`, with the stage and direction names of [docs/research/authentication.md](docs/research/authentication.md). The lines appear in the journal and the UI's event log; the trace holds the bytes.

| Direction | Head unit sends | JaguarConnect sends | Log |
|---|---|---|---|
| iPod authentication (`requested-by-host`: the head unit checks the iPod) | `GetiPodAuthenticationInfo` 0x1A | General ACK, status `0x02` failed: `55 04 00 02 02 1A DE` (with a transaction ID after StartIDPS: `55 06 00 02 tt tt 02 1A cs`) | `auth ipod-certificate requested-by-host: unsupported (ACK 0x02)` |
| | `GetiPodAuthenticationSignature` 0x1D | `55 04 00 02 02 1D DB` | `auth ipod-signature requested-by-host: unsupported (ACK 0x02)` |
| | `AckiPodAuthenticationInfo` 0x1C | nothing | `auth ipod-certificate requested-by-host: rejected (status 0xNN)`, or `accepted (status 0x00)` |
| | `AckiPodAuthenticationStatus` 0x1F | nothing | `auth ipod-status requested-by-host: rejected (status 0xNN)`, or `accepted (status 0x00)` |
| Accessory authentication (`accessory-to-ipod`: the iPod checks the head unit, the normal iPod role; oandrew/ipod handler) | `IdentifyDeviceLingoes` with a device ID, or `EndIDPS` with status "continue" | ACK or `IDPSStatus`, then `GetDevAuthenticationInfo` 0x14 | `auth accessory-certificate accessory-to-ipod: requested` |
| | `RetDevAuthenticationInfo` 0x15 | after the last section: `AckDevAuthenticationInfo` 0x16 status 0, and for version 2 `GetDevAuthenticationSignature` 0x17 with a random 20-byte challenge (`crypto/rand`; oandrew/ipod sends zeros) and retry counter 1 | `... received section n/m, version X.Y`; `auth accessory-signature accessory-to-ipod: requested` |
| | `RetDevAuthenticationSignature` 0x18 | `AckDevAuthenticationStatus` 0x19 status 0 "passed" (`00 19 00`) | `... received`; `auth accessory-status accessory-to-ipod: sent passed (not verified)` |

JaguarConnect never sends `RetiPodAuthenticationInfo` (0x1B) or `RetiPodAuthenticationSignature` (0x1E). `TestNoPathSendsIPodAuthenticationData` sends every General command and checks each reply, and the fuzz target checks the same on random input. A head unit that requires iPod authentication will stop after 0x1A or 0x1D; that is a compatibility limit.

The accessory direction accepts the head unit without checking its certificate or signature. The project has no Apple root certificate to check them against; the challenge is random, but nothing checks the signature. Not checking weakens only our own side; it sends no credentials.

If the host goes away (see Link stages) after an authentication step, the session logs `auth <stage> <direction>: host disconnected <t> after <result>`. A disconnect is not logged as a rejection; only a non-zero status in 0x1C or 0x1F is. If the session stays at its last authentication step for 10 s without lingo setup or any non-General command, it logs `stall after <stage> <direction> for 10s` once [assumed: 10 s].

Other protocols: the iAP2 detect sequence `FF 55 02 00 EE 10` decodes as General command 0xEE and gets ACK `0x04` (`55 04 00 02 04 EE 08`), never an echo; logged as `protocol iap2-detect requested-by-host: unsupported (ACK 0x04)`. A packet for a lingo we do not handle gets no reply, as in Rockbox, and is logged as `protocol lingo 0xNN cmd 0xNN: unsupported (no reply)`. Neither sets `iapActive`.

## Audio telemetry

While the UDC state is `configured`, the app reads every 5 s the packet counters of the patched audio module (`/sys/module/g_ipod_audio/parameters/packets_sent`, `packets_missed`) and `state`, `trigger_time` and `hw_ptr` of `/proc/asound/iPodUSB/pcm0p/sub0/status`. It logs `audio: sent +N missed +M pcm STATE hw_ptr X [trigger T]` when a value changed, or every 30 s otherwise, and `audio: packets flowing` or `audio: packets stopped` when the sent counter starts or stops growing. A file that cannot be read is logged once (`audio: cannot read …`). So the journal shows whether the head unit read the audio stream, without a command in the car.

## Traces

With `--trace-dir DIR`, each iAP session writes `DIR/iap-<UTC time>.trace` in oandrew/ipod's trace format (`<` from the head unit, `>` to it). The file is created when the first HID report arrives, so a session or restart loop without a head unit leaves none. The directory must exist; the app does not create it. If it is missing or not writable, that is logged at the first report and the session runs without a trace. Each file stops growing at 16 MiB. Before a new file is created, the oldest are deleted, by the time in their names, until the rest take at most 48 MiB, so the total stays within 64 MiB while the new one grows. Small traces therefore survive: a short session takes a few KiB. Written data are synced to the card within a second (one `fsync` a second at most, a few KiB each): the Pi loses power when the car is switched off, and traces from car tests were found empty. Files count in 4 KiB blocks, which also limits their number to 12289. The systemd unit passes `--trace-dir /var/lib/jaguarconnect/traces`, created by systemd-tmpfiles.

## Simulator (`--sim`)

```
web UI → headunit (iAP bytes) → net.Pipe → iap.RunDevice/Serve → bluez.Client → private dbus-daemon → fakebluez MediaPlayer1
                                                     <── state ──┘
head-unit display ← decoded from iAP responses and notifications
```

The simulated head unit identifies with the Jaguar's lingoes (`0x419`) and with authentication, returns placeholder text for its certificate and signature (nothing checks them), asks the versions of General, Display Remote, Extended Interface and Digital Audio before it signs, as the Jaguar did, offers 32, 44.1 and 48 kHz and acknowledges the announced rate. It sends `PlayCurrentSelection` right after it enters extended mode, as the Jaguar did, and turns on Display Remote track index and play status events and polls Display Remote `GetPlayStatus`.

The head-unit panel has two sets of controls, because which lingo the car's buttons use is unknown: Extended Remote `PlayControl`, and Simple Remote `ContextButtonStatus` press and release (play/pause, next, previous). The debug panel calls the BlueZ client directly and is labelled as bypassing iAP.

## Web API

- `GET /`: plain page.
- `GET /api/state`: `{"player": Snapshot, "events": [...], "headUnit": Display | null}`. The top-level `headUnit` is the simulator's display. `player.headUnit` holds what the current iAP session has shown: `session` (grows on every identification, disconnect and device close, when the other fields start over), `textRequests` (title, artist and album requests answered), `controlsOK`, `controlsFailed`, `lastControl`, `lastControlOK`, `digitalAudio` (`none`, `requested`, `accepted`, `refused`).
- `POST /api/debug/{play|pause|next|previous}`: direct to BlueZ.
- `POST /api/headunit/{play|pause|next|previous}`: simulated head unit, Extended Remote `PlayControl`; 404 outside `--sim`.
- `POST /api/headunit/button/{play-pause|next|previous}`: simulated head unit, Simple Remote button press; 404 outside `--sim`.
- 204 on success, 404 unknown command or button, 502 when the command fails.

The server listens on `127.0.0.1:8080` by default and has no authentication.
