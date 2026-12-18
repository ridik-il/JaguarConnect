# Plan: bridge-prototype
Status: approved (scope fixed by the project brief) · Date: 2026-12-17 · Slug: bridge-prototype

## Problem
The Jaguar XF X250 (2014) head unit plays music from an iPod over USB. The phone (iPhone, Spotify) only offers Bluetooth. We need a process on a Raspberry Pi Zero 2 W that takes playback state from BlueZ (AVRCP) and answers the head unit's iAP requests as an iPod would, and maps head-unit and steering-wheel commands back to the phone. The hardware arrives on 2026-12-22, so the code must be built and tested without it.

## Goals / Non-goals
- Goal: one Go binary `jaguarconnect` that bridges `org.bluez.MediaPlayer1` to iAP on `/dev/iap0`.
- Goal: track title, artist, album, position, duration and play state go to the head unit; play, pause, next and previous come back.
- Goal: survives BlueZ player loss, `/dev/iap0` loss and process restart without manual action.
- Goal: `--sim` runs the whole path on the Ubuntu VM with a fake BlueZ player on a private D-Bus and a virtual head unit.
- Goal: small embedded web UI for state, controls and diagnostic events.
- Goal: arm64 cross-build and CI.
- Non-goal: the installer, systemd units, BlueZ/ALSA config and kernel module build (deployment stream).
- Non-goal: the audio path itself. BlueALSA routes audio to the `iPodUSB` ALSA card; the app does not touch PCM.
- Non-goal: CAN/MOST, vehicle modifications, album art, browsing the phone library.
- Non-goal: passing iPod authentication. Requests for iPod authentication (General 0x1A, 0x1D) are refused with ACK 0x02 instead of upstream's made-up replies, and every authentication step is logged with stage and direction (docs/research/authentication.md). Accessory authentication stays with oandrew/ipod.

## Current state
At the start the repo held README.md, LICENSE (MIT) and .gitignore. No code.

`github.com/oandrew/ipod` v0.2.0 (MIT, latest tag, same as master) provides: HID report transport (`hid`), packet framing and checksum, command (de)serialisation with lingo registry (`CommandSerde`), message types for the General, Simple Remote, Display Remote, Extended Remote and Digital Audio lingoes, a General lingo handler driven by a `DeviceGeneral` interface, and trace record/replay (`trace`). Its Extended Remote handler returns hard-coded data ("title", 300 s), so we write our own handler on top of its message types. Probing found two input-validation gaps: `PacketReader.ReadPacket` panics on a length byte past the buffer, and several `UnmarshalBinary` methods panic on short payloads (found with go fuzzing). The repo ships no captured trace fixtures.

## Approach
One module, one binary, small internal packages:
- `player`: state model (track, status, position with extrapolation, connection flags) plus a bounded event log; change subscription.
- `bluez`: D-Bus client that finds and watches MediaPlayer1 objects through ObjectManager and sends Play/Pause/Next/Previous.
- `fakebluez`: fake BlueZ (ObjectManager + MediaPlayer1) on a private `dbus-daemon`; used by tests and `--sim`.
- `iap`: iAP session over an `io.ReadWriter` using oandrew/ipod; answers from `player`, sends commands to a controller; own frame splitter and a recover at the decode boundary for the library panics; device open/reopen loop; optional trace recording.
- `headunit`: generic iAP host simulator (accessory side) for tests and `--sim`.
- `usblink`: USB link stages from sysfs and procfs.
- `sim`: wiring for `--sim`.
- `web`: `net/http` + `embed` UI and JSON API.
- `cmd/jaguarconnect`: flags and wiring.

Rejected: Python (would reimplement iAP); separate services (one process is enough on a Pi Zero); driving the sim without D-Bus (would leave the BlueZ client untested in sim).

## Steps (vertical slices)
1. [x] State model: track update, status, extrapolated position, event log.
2. [x] BlueZ client against fake BlueZ: initial sync, property changes, Unicode, malformed values, player removed/re-added, commands.
3. [x] iAP session with virtual head unit: identify, extended mode, play status, title/artist/album with UTF-8-safe truncation, PlayControl, Simple Remote buttons, notifications, malformed packets.
4. [x] Device loop: open, session, reopen after close; trace recording; trace replay test.
5. [x] Web UI + JSON API.
6. [x] `main` wiring, `--sim`, signal handling, non-zero exit on fatal errors.
7. [x] Makefile, CI (lint, test, arm64 build), docs.

Added after review (user-approved, same day), acceptance criteria A–E in [PLAN.md](../../PLAN.md):
8. [x] A. USB lifecycle: `player.Link` stages; `internal/usblink` reads UDC state and ALSA PCM status; cancellation closes the device to unblock reads.
9. [x] B. Protocol: single writer, malformed and fragmented input, golden bytes from Rockbox evidence, bounded fuzz, consistent index/count, no unimplemented lingoes advertised.
10. [x] C. BlueZ: active A2DP source selection, stale signals, invalidated properties, TrackNumber identity, MediaControl1 fallback, bus vs phone reconnect.
11. [x] D. End-to-end simulator through iAP bytes and private D-Bus; debug panel separate.
12. [x] E. All checks, toolchain pin, RSS and binary size.

## Risks & unknowns
- The Jaguar head unit's iAP dialect is unverified: which lingoes, whether it uses Extended Remote or Simple Remote, whether it requires iPod authentication (which this project will not fake).
- Position from BlueZ updates only on events; we extrapolate while playing.
- iAP string length limits for the head unit display are unknown; we cap at a fixed byte length on a UTF-8 boundary.
- `/dev/iap0` gives no EOF on USB disconnect (ipod-gadget source); the UDC state is the signal. Behaviour on the Pi is unverified.

## Definition of done
See the brief: `go test -race ./...` green with the listed behaviours, linters clean, arm64 build, `--sim` UI checked with curl, TEST_RESULTS.md split into automated vs hardware-pending.

## Open questions
- Which iAP lingoes the Jaguar head unit requests (answer on hardware day with `--trace-dir`).
