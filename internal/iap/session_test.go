package iap_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ridik-il/JaguarConnect/internal/iap"
	"github.com/ridik-il/JaguarConnect/internal/player"
)

// The expected bytes in these tests come from the iAP framing and message
// layouts documented in Rockbox apps/iap/iap-lingo0.c and iap-lingo4.c (the
// telegram tables in the comments), not from oandrew/ipod. pkt and report
// are written from that description:
//
//	packet: 0x55, length, payload (lingo, command, data), checksum
//	checksum: (0x100 - (length + sum(payload))) & 0xFF
//	report: HID report ID, link control, data padded to the report size
//
// Report sizes come from the ipod-gadget HID descriptor (IDs 1-4 carry 11,
// 13, 19 and 62 data bytes towards the host).

func pkt(payload ...byte) []byte {
	sum := byte(len(payload))
	for _, b := range payload {
		sum += b
	}
	out := append([]byte{0x55, byte(len(payload))}, payload...)
	return append(out, -sum)
}

func report(frame []byte) []byte {
	for _, r := range []struct{ id, size int }{{1, 11}, {2, 13}, {3, 19}, {4, 62}} {
		if len(frame) <= r.size {
			out := append([]byte{byte(r.id), 0x00}, frame...)
			return append(out, make([]byte, r.size-len(frame))...)
		}
	}
	panic("frame too long for one report")
}

// hostReport is report for the other direction: the gadget's Output reports,
// IDs 5-9 with 7, 9, 13, 19 and 62 data bytes.
func hostReport(frame []byte) []byte {
	for _, r := range []struct{ id, size int }{{5, 7}, {6, 9}, {7, 13}, {8, 19}, {9, 62}} {
		if len(frame) <= r.size {
			out := append([]byte{byte(r.id), 0x00}, frame...)
			return append(out, make([]byte, r.size-len(frame))...)
		}
	}
	panic("frame too long for one report")
}

// recorder is a Controller that records commands and applies them to the
// state like a phone would.
type recorder struct {
	st    *player.State
	mu    sync.Mutex
	calls []string
	fail  error
}

func (r *recorder) record(c string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, c)
	return r.fail
}

func (r *recorder) Play() error     { r.st.SetStatus(player.StatusPlaying); return r.record("play") }
func (r *recorder) Pause() error    { r.st.SetStatus(player.StatusPaused); return r.record("pause") }
func (r *recorder) Next() error     { return r.record("next") }
func (r *recorder) Previous() error { return r.record("previous") }

// Calls returns the commands so far, once the queued ones have run. Tests
// that call it run in a synctest bubble.
func (r *recorder) Calls() []string {
	synctest.Wait()
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

type headUnit struct {
	t    *testing.T
	conn net.Conn
	rec  *recorder
	done chan error
}

// serve runs a session on one end of a pipe; the test plays the head unit
// on the other end.
func serve(t *testing.T, st *player.State) *headUnit {
	t.Helper()
	rec := &recorder{st: st}
	hu := serveWith(t, st, rec)
	hu.rec = rec
	return hu
}

// serveWith is serve with another phone.
func serveWith(t *testing.T, st *player.State, ctl iap.Controller) *headUnit {
	t.Helper()
	ipodEnd, accEnd := net.Pipe()
	hu := &headUnit{t: t, conn: accEnd, done: make(chan error, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { hu.done <- iap.Serve(ctx, ipodEnd, st, ctl) }()
	t.Cleanup(func() {
		cancel()
		accEnd.Close()
		ipodEnd.Close()
		<-hu.done
	})
	return hu
}

func (h *headUnit) send(b []byte) {
	h.t.Helper()
	h.conn.SetWriteDeadline(time.Now().Add(2 * time.Second)) // the iPod may be stuck on a report nobody reads
	if _, err := h.conn.Write(b); err != nil {
		h.t.Fatalf("write: %v", err)
	}
}

func (h *headUnit) read() []byte {
	h.t.Helper()
	h.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1024)
	n, err := h.conn.Read(buf)
	if err != nil {
		h.t.Fatalf("read report: %v", err)
	}
	return buf[:n]
}

func (h *headUnit) expect(payload ...byte) {
	h.t.Helper()
	want := report(pkt(payload...))
	if got := h.read(); !bytes.Equal(got, want) {
		h.t.Fatalf("response\n got % X\nwant % X", got, want)
	}
}

// expectChallenge reads GetDevAuthenticationSignature (0x17): head (lingo,
// command and any transaction ID), a 20-byte challenge and retry counter 1.
// It returns the challenge.
func (h *headUnit) expectChallenge(head ...byte) []byte {
	h.t.Helper()
	f := readFrame(h.t, h) // 0x55, length, payload, checksum
	p := f[2 : len(f)-1]
	if !bytes.HasPrefix(p, head) || len(p) != len(head)+21 || p[len(p)-1] != 0x01 {
		h.t.Fatalf("got % X, want % X, a 20-byte challenge and retry counter 1", p, head)
	}
	return p[len(head) : len(head)+20]
}

// enterExtendedMode sends EnterRemoteUIMode and checks the pending ACK
// (300 ms) and the success ACK.
func (h *headUnit) enterExtendedMode() {
	h.t.Helper()
	h.send(hostReport(pkt(0x00, 0x05)))
	h.expect(0x00, 0x02, 0x06, 0x05, 0x00, 0x00, 0x01, 0x2C)
	h.expect(0x00, 0x02, 0x00, 0x05)
}

// startPlayback sends PlayCurrentSelection, which ends the stopped view
// (TestStoppedWithNoTracksUntilTheCarStartsPlayback). The phone is put back
// as it was, so that the test goes on with the state it set up.
func (h *headUnit) startPlayback(st *player.State) {
	h.t.Helper()
	status := st.Snapshot().Status
	h.send(hostReport(pkt(0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF)))
	h.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x28)
	synctest.Wait() // the play has reached the phone
	st.SetStatus(status)
	if h.rec != nil {
		h.rec.mu.Lock()
		h.rec.calls = nil
		h.rec.mu.Unlock()
	}
}

func playing(t *testing.T) *player.State {
	t.Helper()
	st := player.New()
	st.SetPlayerConnected(true)
	st.SetTrack(player.Track{Title: "Song", Artist: "Band", Album: "LP", Duration: 200 * time.Second})
	st.SetPosition(30 * time.Second)
	st.SetStatus(player.StatusPaused)
	return st
}

func TestGoldenPlayStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.startPlayback(st)

		// Literal bytes once, so the helpers are checked too: GetPlayStatus is
		// "55 03 04 00 1C DD" in Rockbox's table.
		if got := pkt(0x04, 0x00, 0x1C); !bytes.Equal(got, []byte{0x55, 0x03, 0x04, 0x00, 0x1C, 0xDD}) {
			t.Fatalf("pkt helper = % X", got)
		}
		hu.send([]byte{0x01, 0x00, 0x55, 0x03, 0x04, 0x00, 0x1C, 0xDD, 0, 0, 0, 0, 0})

		// ReturnPlayStatus: length 200000 ms, position 30000 ms, paused (0x02).
		want := []byte{
			0x03, 0x00,
			0x55, 0x0C, 0x04, 0x00, 0x1D,
			0x00, 0x03, 0x0D, 0x40,
			0x00, 0x00, 0x75, 0x30,
			0x02,
			0xDC,
			0, 0, 0, 0,
		}
		if got := hu.read(); !bytes.Equal(got, want) {
			t.Fatalf("response\n got % X\nwant % X", got, want)
		}
	})
}

func TestGoldenResponses(t *testing.T) {
	tests := []struct {
		name string
		req  []byte
		want []byte
	}{
		{"title", []byte{0x04, 0x00, 0x20, 0, 0, 0, 0}, []byte{0x04, 0x00, 0x21, 'S', 'o', 'n', 'g', 0x00}},
		{"artist", []byte{0x04, 0x00, 0x22, 0, 0, 0, 0}, []byte{0x04, 0x00, 0x23, 'B', 'a', 'n', 'd', 0x00}},
		{"album", []byte{0x04, 0x00, 0x24, 0, 0, 0, 0}, []byte{0x04, 0x00, 0x25, 'L', 'P', 0x00}},
		{"current index", []byte{0x04, 0x00, 0x1E}, []byte{0x04, 0x00, 0x1F, 0, 0, 0x01, 0xF5}},
		{"track count", []byte{0x04, 0x00, 0x35}, []byte{0x04, 0x00, 0x36, 0, 0, 0x03, 0xE8}},
		{"track caps", []byte{0x04, 0x00, 0x0C, 0x00, 0, 0, 0, 0, 0, 0},
			[]byte{0x04, 0x00, 0x0D, 0x00, 0, 0, 0, 0, 0x00, 0x03, 0x0D, 0x40, 0, 0}},
		{"play control next", []byte{0x04, 0x00, 0x29, 0x03}, []byte{0x04, 0x00, 0x01, 0x00, 0x00, 0x29}},
		{"play control fast forward not implemented", []byte{0x04, 0x00, 0x29, 0x05}, []byte{0x04, 0x00, 0x01, 0x02, 0x00, 0x29}},
		{"notifications on", []byte{0x04, 0x00, 0x26, 0x01}, []byte{0x04, 0x00, 0x01, 0x00, 0x00, 0x26}},
		{"unknown extended command", []byte{0x04, 0x00, 0x7F}, []byte{0x04, 0x00, 0x01, 0x04, 0x00, 0x7F}},
		{"extended remote version", []byte{0x00, 0x0F, 0x04}, []byte{0x00, 0x10, 0x04, 0x01, 0x0C}},
		{"rf transmitter not advertised", []byte{0x00, 0x0F, 0x05}, []byte{0x00, 0x02, 0x04, 0x0F}},
		{"no lingo options", []byte{0x00, 0x4B, 0x00}, []byte{0x00, 0x4C, 0x00, 0, 0, 0, 0, 0, 0, 0, 0}},
	}
	st := playing(t)
	hu := serve(t, st)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hu.t = t
			hu.send(hostReport(pkt(tt.req...)))
			hu.expect(tt.want...)
		})
	}
}

// be32 encodes v big-endian.
func be32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }

// The Extended Remote reports a list of 1000 tracks. The phone's first track
// is at index 500, each new one at the next index, wrapping at the end, and
// every index answers for the current track. Without a new index the head
// unit keeps the old titles; a list with the index in the middle keeps it
// away from the end where the head unit wraps (senyeah/ipod-bridge
// bridge/pod.go, virtualCount, syncPhone).
func TestTrackListIsLarge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := player.New()
		hu := serve(t, st)
		hu.startPlayback(st)
		expectIndex := func(want uint32) {
			t.Helper()
			hu.send(hostReport(pkt(0x04, 0x00, 0x1E)))
			hu.expect(append([]byte{0x04, 0x00, 0x1F}, be32(want)...)...)
			hu.send(hostReport(pkt(0x04, 0x00, 0x35)))
			hu.expect(0x04, 0x00, 0x36, 0, 0, 0x03, 0xE8)
		}
		st.SetPlayerConnected(true)
		st.SetTrack(player.Track{Title: "First"})
		expectIndex(501) // after the placeholder's 500
		st.SetTrack(player.Track{Title: "Second"})
		expectIndex(502)
		for _, i := range []uint32{0, 500, 501, 999} {
			hu.send(hostReport(pkt(append([]byte{0x04, 0x00, 0x20}, be32(i)...)...)))
			hu.expect(0x04, 0x00, 0x21, 'S', 'e', 'c', 'o', 'n', 'd', 0x00)
		}
		for i := range 497 {
			st.SetTrack(player.Track{Title: fmt.Sprint(i)})
		}
		expectIndex(999)
		st.SetTrack(player.Track{Title: "Wrapped"})
		expectIndex(0)
	})
}

func TestLongUnicodeTitleIsCutOnRuneBoundary(t *testing.T) {
	tests := []struct {
		name  string
		title string
		want  string
	}{
		{"short emoji", "Happy 😀", "Happy 😀"},
		{"cjk cut", strings.Repeat("夜", 50), strings.Repeat("夜", 42)},   // 3 bytes each: 126 <= 127
		{"emoji cut", strings.Repeat("🎶", 40), strings.Repeat("🎶", 31)}, // 4 bytes each: 124 <= 127
		{"ascii cut", strings.Repeat("a", 200), strings.Repeat("a", 127)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := playing(t)
			st.SetTrack(player.Track{Title: tt.title})
			hu := serve(t, st)
			hu.send(hostReport(pkt(0x04, 0x00, 0x20, 0, 0, 0, 0)))
			frame := readFrame(t, hu)
			got := string(frame[5 : len(frame)-2]) // after 55 len 04 00 21, before NUL and checksum
			if got != tt.want {
				t.Fatalf("title = %q (%d bytes), want %q", got, len(got), tt.want)
			}
		})
	}
}

// readFrame reads reports until a frame is complete and returns it without
// padding. Link control bit 0x02 means more reports follow. Every report
// must be one that ipod-gadget's HID report descriptor (gadget/ipod.h,
// ipod_hid_report) declares as Input: IDs 1-4 with 12, 14, 20 and 63 bytes
// after the ID. IDs 5-9 are Output; a host drops them on the IN endpoint.
func readFrame(t *testing.T, hu *headUnit) []byte {
	t.Helper()
	inputLen := map[byte]int{1: 12, 2: 14, 3: 20, 4: 63}
	var frame []byte
	for {
		r := hu.read()
		if want := inputLen[r[0]]; len(r)-1 != want {
			t.Fatalf("report ID %#02x with %d bytes is not an Input report of the gadget", r[0], len(r)-1)
		}
		frame = append(frame, r[2:]...)
		if r[1]&0x02 == 0 {
			break
		}
	}
	n := int(frame[1])
	return frame[:n+3]
}

func TestPlayControlsReachPhone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.startPlayback(st)
		for _, c := range []byte{0x01, 0x01, 0x03, 0x04, 0x0A, 0x0B, 0x08, 0x09, 0x02} {
			time.Sleep(time.Second) // toggles closer together are ignored
			hu.send(hostReport(pkt(0x04, 0x00, 0x29, c)))
			hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
		}
		want := []string{"play", "pause", "next", "previous", "play", "pause", "next", "previous", "pause"}
		if got := hu.rec.Calls(); !slices.Equal(got, want) {
			t.Fatalf("calls = %v, want %v", got, want)
		}
	})
}

// PlayControl toggle flips the state the head unit sees at once and asks the
// phone for the flipped state, as an iPod would. The 2014 Jaguar XF sent four
// toggles in 0.6 s while BlueZ still reported "playing", and every one of
// them paused the phone (car test 3). Four toggles now leave the phone as it
// was, whatever BlueZ reports meanwhile. Rockbox iap-lingo4.c (0x0029)
// toggles from its own player state.
func TestToggleFlipsTheReportedStateAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		st.SetStatus(player.StatusPlaying)
		// The phone carries out commands on a state the session does not see:
		// it has not reported them yet.
		phone := &recorder{st: player.New()}
		hu := serveWith(t, st, phone)
		hu.startPlayback(st)
		phone.calls = nil
		for i, state := range []byte{0x02, 0x01, 0x02, 0x01} { // paused, playing
			time.Sleep(time.Second) // toggles closer together are ignored
			hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x01)))
			hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
			hu.send(hostReport(pkt(0x04, 0x00, 0x1C)))
			pos := binary.BigEndian.AppendUint32(nil, uint32(30000+1000*(i+1))) // the phone plays on
			hu.expect(slices.Concat([]byte{0x04, 0x00, 0x1D, 0x00, 0x03, 0x0D, 0x40}, pos, []byte{state})...)
		}
		if got, want := phone.Calls(), []string{"pause", "play", "pause", "play"}; !slices.Equal(got, want) {
			t.Fatalf("phone commands = %v, want %v", got, want)
		}
	})
}

// Explicit play and pause work as before: the head unit sees the phone's own
// report again. A toggled state is also dropped once toggleHold (3 s) passes
// without the phone reporting it.
func TestToggledStateEnds(t *testing.T) {
	for _, tt := range []struct {
		name string
		then func(hu *headUnit)
	}{
		{"explicit play", func(hu *headUnit) {
			hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x0A)))
			hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
		}},
		{"after 3 s", func(*headUnit) { time.Sleep(3 * time.Second) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := playing(t)
				st.SetStatus(player.StatusPlaying)
				hu := serveWith(t, st, &recorder{st: player.New()}) // the phone does not report
				hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x01)))
				hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
				tt.then(hu)
				hu.send(hostReport(pkt(0x04, 0x00, 0x1C)))
				// ReturnPlayStatus: state after length and position.
				if r := hu.read(); r[15] != 0x01 {
					t.Fatalf("state = %#02x, want 0x01 (playing, as the phone says)", r[15])
				}
			})
		})
	}
}

// Notifications follow the toggled state too: no positions while the head
// unit is told "paused", although the phone has not reported the pause yet.
func TestNoPositionsAfterTogglingToPaused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		st.SetStatus(player.StatusPlaying)
		hu := serveWith(t, st, &recorder{st: player.New()}) // the phone does not report
		hu.enterExtendedMode()
		hu.startPlayback(st)
		time.Sleep(time.Second) // toggles closer to the start of playback are ignored
		hu.send(hostReport(pkt(0x04, 0x00, 0x26, 0x01)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)
		hu.read() // the position, reported once when enabled
		hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x01)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
		hu.expectSilence(2 * time.Second)
	})
}

// A phone command is answered with success at once, as an iPod's own
// player does not fail; a failure is logged and counted.
func TestFailedCommandIsLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.rec.mu.Lock()
		hu.rec.fail = errors.New("no Bluetooth media player")
		hu.rec.mu.Unlock()
		hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x03)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
		synctest.Wait()
		expectLogged(t, st, "next: no Bluetooth media player")
		if h := st.Snapshot().HeadUnit; h.ControlsFailed != 1 {
			t.Errorf("session facts = %+v, want one failed command", h)
		}
	})
}

func TestSteeringWheelButtonsActOnPress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		// Simple Remote ContextButtonStatus (0x02 0x00) with a little-endian
		// button mask: 0x01 play/pause, 0x08 next, 0x10 previous; 0x00 release.
		for _, mask := range []byte{0x01, 0x01, 0x00, 0x08, 0x00, 0x10, 0x00, 0x01, 0x00} {
			hu.send(hostReport(pkt(0x02, 0x00, mask)))
			time.Sleep(200 * time.Millisecond)
		}
		// Simple Remote has no response; a round trip makes sure all buttons
		// were handled.
		hu.expectQuiet()
		want := []string{"play", "next", "previous", "pause"}
		if got := hu.rec.Calls(); !slices.Equal(got, want) {
			t.Fatalf("calls = %v, want %v", got, want)
		}
	})
}

func TestFragmentedReportsAndSeveralPacketsPerFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.startPlayback(st)

		// Two packets (16 bytes) split over two 11-byte reports:
		// link control 0x02 "more to follow", then 0x01 "continuation".
		frame := append(pkt(0x04, 0x00, 0x1C), pkt(0x04, 0x00, 0x20, 0, 0, 0, 0)...)
		first := append([]byte{0x01, 0x02}, frame[:11]...)
		second := append(append([]byte{0x01, 0x01}, frame[11:]...), make([]byte, 6)...)
		hu.send(first)
		hu.send(second)
		hu.expect(0x04, 0x00, 0x1D, 0x00, 0x03, 0x0D, 0x40, 0x00, 0x00, 0x75, 0x30, 0x02)
		hu.expect(0x04, 0x00, 0x21, 'S', 'o', 'n', 'g', 0x00)

		// Two packets in one report.
		hu.send(hostReport(append(pkt(0x04, 0x00, 0x1E), pkt(0x04, 0x00, 0x35)...)))
		hu.expect(0x04, 0x00, 0x1F, 0, 0, 0x01, 0xF5) // 501
		hu.expect(0x04, 0x00, 0x36, 0, 0, 0x03, 0xE8) // 1000
	})
}

func TestMalformedInputIsDropped(t *testing.T) {
	good := pkt(0x04, 0x00, 0x1C)
	badSum := slices.Clone(good)
	badSum[len(badSum)-1]++
	tests := []struct {
		name   string
		report []byte
	}{
		{"bad checksum", report(badSum)},
		{"length past end", report([]byte{0x55, 0xFF, 0x04, 0x00})},
		{"large length past end", report([]byte{0x55, 0x00, 0xFF, 0xFF, 0x01})},
		{"zero length", report([]byte{0x55, 0x00, 0x00, 0x00, 0x00})},
		{"start byte only", report([]byte{0x55})},
		{"unknown report id", append([]byte{0x7F, 0x00}, good...)},
		{"short report", []byte{0x01, 0x00}},
		{"unknown lingo", report(pkt(0x0E, 0x01))},
		{"payload that panics the upstream decoder", report(pkt(0x00, 0x64, 0x30))},
		{"short payload", report(pkt(0x04, 0x00, 0x20, 0x00))},
	}
	st := playing(t)
	hu := serve(t, st)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hu.t = t
			before := len(st.Events())
			hu.send(tt.report)
			// The session is still alive and answers correctly.
			hu.expectQuiet()
			if len(st.Events()) == before {
				t.Fatalf("nothing logged for %s", tt.name)
			}
		})
	}
}

func TestDisconnectMidPacketEndsSession(t *testing.T) {
	st := playing(t)
	ipodEnd, accEnd := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- iap.Serve(context.Background(), ipodEnd, st, &recorder{st: st}) }()

	accEnd.Write(report(pkt(0x04, 0x00, 0x1E)))
	accEnd.Read(make([]byte, 64))
	if !st.Snapshot().Link.IAPActive {
		t.Fatal("iAP not marked active after a valid command")
	}
	accEnd.Write([]byte{0x01, 0x02, 0x55, 0x08, 0x04, 0x00, 0x20, 0, 0, 0, 0, 0, 0})
	accEnd.Close()

	select {
	case err := <-done:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("Serve = %v, want EOF", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return after disconnect")
	}
	if st.Snapshot().Link.IAPActive {
		t.Fatal("iAP still marked active after disconnect")
	}
}

// shortWriter accepts only part of each write, as a faulty device might.
type shortWriter struct{ net.Conn }

func (w shortWriter) Write(p []byte) (int, error) {
	return w.Conn.Write(p[:len(p)/2])
}

func TestPartialWriteIsReported(t *testing.T) {
	st := playing(t)
	ipodEnd, accEnd := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- iap.Serve(ctx, shortWriter{ipodEnd}, st, &recorder{st: st}) }()
	defer func() {
		cancel()
		accEnd.Close()
		<-done
	}()

	accEnd.Write(report(pkt(0x04, 0x00, 0x1E)))
	accEnd.Read(make([]byte, 64))
	deadline := time.Now().Add(2 * time.Second)
	for !logged(st, "short write") {
		if time.Now().After(deadline) {
			t.Fatal("short write not reported")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func logged(st *player.State, substr string) bool {
	for _, ev := range st.Events() {
		if strings.Contains(ev.Message, substr) {
			return true
		}
	}
	return false
}

func TestNotificationsGolden(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.enterExtendedMode()
		hu.startPlayback(st)
		hu.send(hostReport(pkt(0x04, 0x00, 0x26, 0x01)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)

		// Paused: nothing to report. Playing: position in ms (code 0x04),
		// at the next 500 ms tick.
		st.SetStatus(player.StatusPlaying)
		hu.expect(0x04, 0x00, 0x27, 0x04, 0x00, 0x00, 0x77, 0x24) // 30500 ms

		// New track: track index (code 0x01), the next index of the track
		// list (TestTrackListIsLarge); then the position from 0.
		st.SetTrack(player.Track{Title: "Next", Duration: time.Minute})
		hu.expect(0x04, 0x00, 0x27, 0x01, 0x00, 0x00, 0x01, 0xF6) // index 502
		hu.expect(0x04, 0x00, 0x27, 0x04, 0x00, 0x00, 0x01, 0xF4) // 500 ms

		// Stopped (code 0x00, no data).
		st.SetStatus(player.StatusStopped)
		hu.expect(0x04, 0x00, 0x27, 0x00)

		// Disabled: no more notifications; the next report is the answer
		// to GetCurrentPlayingTrackIndex.
		hu.send(hostReport(pkt(0x04, 0x00, 0x26, 0x00)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)
		st.SetStatus(player.StatusPlaying)
		time.Sleep(2 * time.Second)
		hu.expectQuiet()
	})
}

func TestNoNotificationsOutsideExtendedMode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		st.SetStatus(player.StatusPlaying)
		hu := serve(t, st)
		hu.send(hostReport(pkt(0x04, 0x00, 0x26, 0x01)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)
		time.Sleep(3 * time.Second)
		hu.expectQuiet()
	})
}

// TestWritesDoNotInterleave runs notifications every millisecond while the
// head unit sends requests, and checks every report on the wire is one
// whole, valid packet. Run with -race.
func TestWritesDoNotInterleave(t *testing.T) {
	defer iap.SetNotifyInterval(time.Millisecond)()
	st := playing(t)
	hu := serve(t, st)
	hu.enterExtendedMode()
	hu.send(hostReport(pkt(0x04, 0x00, 0x26, 0x01)))
	hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)
	st.SetStatus(player.StatusPlaying)

	const requests = 200
	answers := make(chan int, 1)
	go func() {
		n := 0
		buf := make([]byte, 1024)
		for n < requests {
			hu.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			k, err := hu.conn.Read(buf)
			if err != nil {
				break
			}
			r := buf[:k]
			plen := int(r[3])
			frame := r[2 : 2+plen+3]
			if r[1] != 0x00 || !bytes.Equal(frame, pkt(frame[2:2+plen]...)) {
				t.Errorf("malformed report % X", r)
				break
			}
			if frame[2] == 0x04 && frame[4] == 0x1F {
				n++
			}
		}
		answers <- n
	}()
	for range requests {
		st.SetTrack(player.Track{Title: "x", Number: uint32(time.Now().UnixNano())})
		hu.send(hostReport(pkt(0x04, 0x00, 0x1E)))
	}
	if n := <-answers; n != requests {
		t.Fatalf("got %d answers, want %d", n, requests)
	}
}

// The head unit may ask the iPod to prove it is a genuine iPod (iPod
// authentication). That needs an Apple certificate and private key, which
// this project does not have and will not fake. Rockbox apps/iap/iap-lingo0.c
// answers both requests with ACK "command failed" (0x02); so do we.
func TestIPodAuthenticationIsRefused(t *testing.T) {
	challenge := bytes.Repeat([]byte{0xA5}, 20)
	tests := []struct {
		name  string
		req   []byte
		event string
	}{
		{"GetiPodAuthenticationInfo", []byte{0x00, 0x1A}, "auth ipod-certificate requested-by-host: unsupported (ACK 0x02)"},
		{"GetiPodAuthenticationSignature", append(append([]byte{0x00, 0x1D}, challenge...), 0x01), "auth ipod-signature requested-by-host: unsupported (ACK 0x02)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := playing(t)
			hu := serve(t, st)
			hu.send(hostReport(pkt(tt.req...)))
			hu.expect(0x00, 0x02, 0x02, tt.req[1])
			if !logged(st, tt.event) {
				t.Fatalf("event %q not logged", tt.event)
			}
		})
	}
}

// After StartIDPS the head unit sends transaction IDs; the refusal echoes
// the transaction of the request.
func TestIPodAuthenticationIsRefusedWithTransactionIDs(t *testing.T) {
	st := playing(t)
	hu := serve(t, st)
	hu.send(hostReport(pkt(0x00, 0x38, 0x00, 0x01)))
	hu.read() // StartIDPS ACK
	hu.send(hostReport(pkt(0x00, 0x1A, 0x00, 0x02)))
	hu.expect(0x00, 0x02, 0x00, 0x02, 0x02, 0x1A)
	if !logged(st, "auth ipod-certificate requested-by-host: unsupported (ACK 0x02)") {
		t.Fatal("refusal not logged")
	}
}

// Accessory authentication (the iPod checks the head unit) is the normal
// iPod role and stays with oandrew/ipod. Each step is logged with its stage
// and direction (docs/research/authentication.md, "Log lines").
func TestAccessoryAuthenticationIsLogged(t *testing.T) {
	st := playing(t)
	hu := serve(t, st)

	// Identify with a device ID: upstream asks for the certificate.
	hu.send(hostReport(pkt(0x00, 0x13, 0, 0, 0, 0x11, 0, 0, 0, 0x02, 0, 0, 0x02, 0x00)))
	hu.expect(0x00, 0x02, 0x00, 0x13)
	hu.expect(0x00, 0x14)
	// Certificate v2.0, one section.
	hu.send(hostReport(pkt(0x00, 0x15, 0x02, 0x00, 0x00, 0x00, 0xC1, 0xC2, 0xC3)))
	hu.expect(0x00, 0x16, 0x00)
	hu.expect(0x0A, 0x02)
	hu.expect(0x00, 0x27, 0x00)
	hu.read() // signature request
	hu.expect(announcement...)
	hu.send(hostReport(pkt(rateAck...)))
	// Upstream reports the signature as passed without checking it.
	hu.send(hostReport(pkt(0x00, 0x18, 0x11, 0x22)))
	hu.expect(0x00, 0x19, 0x00)

	for _, want := range []string{
		"auth accessory-certificate accessory-to-ipod: requested",
		"auth accessory-certificate accessory-to-ipod: received section 0/0, version 2.0",
		"auth accessory-signature accessory-to-ipod: requested",
		"auth accessory-signature accessory-to-ipod: received",
		"auth accessory-status accessory-to-ipod: sent passed (not verified)",
	} {
		if !logged(st, want) {
			t.Errorf("event %q not logged", want)
		}
	}
}

// Test 2 of docs/research/authentication.md: the head unit rejects the
// iPod. A non-zero status in 0x1C or 0x1F gets no reply (Rockbox: "Returns:
// (none)") and is logged as a rejection.
func TestAuthenticationRejectedByHost(t *testing.T) {
	challenge := bytes.Repeat([]byte{0xA5}, 20)
	tests := []struct {
		name   string
		req    []byte
		status []byte
		event  string
	}{
		{"certificate", []byte{0x00, 0x1A}, []byte{0x00, 0x1C, 0x01}, "auth ipod-certificate requested-by-host: rejected (status 0x01)"},
		{"signature", append(append([]byte{0x00, 0x1D}, challenge...), 0x01), []byte{0x00, 0x1F, 0x01}, "auth ipod-status requested-by-host: rejected (status 0x01)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := playing(t)
			hu := serve(t, st)
			hu.send(hostReport(pkt(tt.req...)))
			hu.expect(0x00, 0x02, 0x02, tt.req[1])
			hu.send(hostReport(pkt(tt.status...)))
			// The next reply belongs to the next request: no reply to the status.
			hu.expectQuiet()
			if !logged(st, tt.event) {
				t.Fatalf("event %q not logged", tt.event)
			}
		})
	}
}

// A USB disconnect right after an authentication step is reported as a
// disconnect, not as a rejection. /dev/iap0 gives no EOF on disconnect, so
// the UDC state is the signal.
func TestDisconnectAfterAuthenticationIsNotARejection(t *testing.T) {
	defer iap.SetNotifyInterval(10 * time.Millisecond)()
	st := playing(t)
	hu := serve(t, st)
	hu.send(hostReport(pkt(0x00, 0x1A)))
	hu.expect(0x00, 0x02, 0x02, 0x1A)

	st.UpdateLink(func(l *player.Link) { l.UDCState = "not attached" })
	waitFor(t, "disconnect logged", func() bool {
		return logged(st, "auth ipod-certificate requested-by-host: host disconnected") &&
			logged(st, "after unsupported (ACK 0x02)")
	})
	if logged(st, "rejected") {
		t.Fatal("disconnect logged as a rejection")
	}
}

// Test 3 of docs/research/authentication.md: protocols this app does not
// speak. Neither marks iAP as established.
func TestUnsupportedProtocolIsLogged(t *testing.T) {
	t.Run("iAP2 detect", func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		// FF 55 02 00 EE 10 is the iAP2 detect sequence. Read as iAP1 it is
		// General command 0xEE, which gets "bad parameter", never an echo.
		hu.send([]byte{0x05, 0x00, 0xFF, 0x55, 0x02, 0x00, 0xEE, 0x10, 0x00})
		hu.expect(0x00, 0x02, 0x04, 0xEE)
		if !logged(st, "protocol iap2-detect requested-by-host: unsupported (ACK 0x04)") {
			t.Fatal("iAP2 detect not logged")
		}
		if st.Snapshot().Link.IAPActive {
			t.Fatal("iAP2 detect marked iAP as established")
		}
	})
	t.Run("unknown lingo", func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.send(hostReport(pkt(0x06, 0x01)))
		hu.expectQuiet()
		if !logged(st, "protocol lingo 0x06 cmd 0x01: unsupported (no reply)") {
			t.Fatal("unknown lingo not logged")
		}
	})
}

// Extended Remote commands the phone cannot carry out get ACK "command
// failed" (0x02). Rockbox apps/iap/iap-lingo4.c documents an ACK with the
// command status as the reply to each of them; nothing claims success.
// Database queries that Rockbox does not implement get "bad parameter".
func TestUnsupportedExtendedCommandsAreRefused(t *testing.T) {
	tests := []struct {
		name   string
		req    []byte
		status byte
	}{
		{"SetCurrentPlayingTrackChapter", []byte{0x04, 0x00, 0x04, 0, 0, 0, 1}, 0x02},
		{"SetAudiobookSpeed", []byte{0x04, 0x00, 0x0B, 0x01}, 0x02},
		{"GetDBiTunesInfo", []byte{0x04, 0x00, 0x3C}, 0x04},
		{"GetUIDTrackInfo", []byte{0x04, 0x00, 0x3E}, 0x04},
		{"GetDBTrackInfo", []byte{0x04, 0x00, 0x40}, 0x04},
		{"GetPBTrackInfo", []byte{0x04, 0x00, 0x42}, 0x04},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				hu := serve(t, playing(t))
				hu.send(hostReport(pkt(tt.req...)))
				hu.expect(0x04, 0x00, 0x01, tt.status, 0x00, tt.req[2])
				if got := hu.rec.Calls(); len(got) != 0 {
					t.Fatalf("phone commands = %v, want none", got)
				}
			})
		})
	}
}

// Cars send these two while setting up, before they ask for the position:
// ResetDBSelection in ipod-gadget issues 4, 15, 17, 19 and 28, and a logo
// with SetDisplayImage in issue 19 (the report below; the image runs to
// block 0x30) and 28. Every one of those captures shows the car carrying on
// after ACK 0x00; none shows a refusal. Rockbox (iap-lingo4.c, 0x0016) and
// libiap (src/iap/iap.c, both) also answer 0x00.
func TestSetupCommandsWithoutEffectAreAccepted(t *testing.T) {
	hu := serve(t, playing(t))
	hu.send(hostReport(pkt(0x04, 0x00, 0x16)))
	hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x16)
	hu.send([]byte{0x08, 0x00, 0x55, 0x0E, 0x04, 0x00, 0x32, 0x00, 0x00, 0x02, 0x00, 0x60, 0x00, 0x30, 0x00, 0x00, 0x00, 0xC0, 0x6A, 0x00, 0x00})
	hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x32)
	// ResetDBSelectionHierarchy, audio: no database query may fail (see
	// TestEveryDatabaseCategoryHasOneRecord).
	hu.send(hostReport(pkt(0x04, 0x00, 0x3B, 0x01)))
	hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x3B)
}

// Cars ask for genre, composer and artwork count next to the title
// (ipod-gadget issues 4, 15 and 28: info types 5, 6 and 7) and carry on when
// each is empty. The layouts are those of Rockbox iap-lingo4.c, 0x000C,
// except for the artwork count, an empty list as the cars were sent. The
// genre is the placeholder name (TestNoTrackDataGivesPlaceholders): the
// phone does not send one.
func TestTrackInfoWeDoNotHaveIsEmpty(t *testing.T) {
	hu := serve(t, playing(t))
	for _, tt := range []struct {
		infoType byte
		data     []byte
	}{
		{0x01, []byte{0}},
		{0x02, []byte{0, 0, 0, 0, 0, 0, 0, 0}},
		{0x03, []byte{0, 0, 0, 0}},
		{0x04, []byte{0, 0, 0, 0}},
		{0x05, []byte("Bluetooth\x00")},
		{0x06, []byte{0}},
		{0x07, nil},
	} {
		hu.send(hostReport(pkt(0x04, 0x00, 0x0C, tt.infoType, 0, 0, 0, 0, 0, 0)))
		hu.expect(append([]byte{0x04, 0x00, 0x0D, tt.infoType}, tt.data...)...)
	}
	hu.send(hostReport(pkt(0x04, 0x00, 0x0C, 0x08, 0, 0, 0, 0, 0, 0)))
	hu.expect(0x04, 0x00, 0x01, 0x04, 0x00, 0x0C)
}

// SelectDBRecord and SelectSortDBRecord get ACK success and change nothing:
// the selection is always the phone's queue, and PlayCurrentSelection then
// plays it. Rockbox iap-lingo4.c answers both through select_db_record with
// ACK success, and sorts nothing. The 2014 Jaguar XF sent 0x38 six times,
// then PlayCurrentSelection. Logged once per head unit session.
func TestDatabaseSelectionIsAccepted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		for range 3 {
			hu.send(hostReport(pkt(0x04, 0x00, 0x38, 0x01, 0, 0, 0, 0, 0x00)))
			hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x38)
			hu.send(hostReport(pkt(0x04, 0x00, 0x17, 0x05, 0, 0, 0, 0)))
			hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x17)
		}
		if got := hu.rec.Calls(); len(got) != 0 {
			t.Fatalf("phone commands = %v, want none", got)
		}
		n := 0
		for _, ev := range st.Events() {
			if strings.Contains(ev.Message, "database selection") {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("selection logged %d times, want once", n)
		}
	})
}

// PlayCurrentSelection and SetCurrentPlayingTrack, any index, map to
// MediaPlayer1.Play and answer OK, even when the phone is not there yet:
// every index is the current track (alexankitty/ipod answers both with
// success). The Jaguar sent PlayCurrentSelection four times right after it
// identified and got "failed" each time (car test 2).
func TestSelectingTheCurrentTrackPlays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, req := range [][]byte{
			{0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF},
			{0x04, 0x00, 0x28, 0, 0, 0, 0},
			{0x04, 0x00, 0x37, 0, 0, 0, 0},
			{0x04, 0x00, 0x37, 0, 0, 0x01, 0xF5}, // the current index
			{0x04, 0x00, 0x37, 0, 0, 0x01, 0xF4}, // the placeholder's, before the first track
			{0x04, 0x00, 0x37, 0xFF, 0xFF, 0xFF, 0xFF},
		} {
			hu := serve(t, playing(t))
			hu.rec.mu.Lock()
			hu.rec.fail = errors.New("no Bluetooth media player")
			hu.rec.mu.Unlock()
			hu.send(hostReport(pkt(req...)))
			hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, req[2])
			if got := hu.rec.Calls(); !slices.Equal(got, []string{"play"}) {
				t.Fatalf("% X: phone commands = %v, want [play]", req, got)
			}
		}
	})
}

// Before the phone's first track the placeholder is at index 500 and the
// first track at 501; the head unit's 0x37 for 500, the index it read,
// plays and does not go back.
func TestIndexBeforeTheFirstTrackIs500(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := player.New()
		hu := serve(t, st)
		hu.send(hostReport(pkt(0x04, 0x00, 0x1E)))
		hu.expect(0x04, 0x00, 0x1F, 0, 0, 0x01, 0xF4)
		st.SetPlayerConnected(true)
		st.SetTrack(player.Track{Title: "First"})
		hu.send(hostReport(pkt(0x04, 0x00, 0x37, 0, 0, 0x01, 0xF4)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x37)
		synctest.Wait()
		if got := hu.rec.Calls(); !slices.Equal(got, []string{"play"}) {
			t.Fatalf("phone commands = %v, want [play]", got)
		}
	})
}

// SetCurrentPlayingTrack with the index after the current one is the head
// unit's next button, the one before it its previous button, as the
// Panasonic of senyeah/ipod-bridge sends them (bridge/pod.go, 0x37); both
// wrap at the ends of the list. The current or any other index plays.
func TestSetCurrentPlayingTrackSkipsToNeighbours(t *testing.T) {
	for _, tt := range []struct {
		name   string
		tracks int // new tracks after the first: the current index is 501 + tracks
		to     uint32
		want   string
	}{
		{"next", 0, 502, "next"},
		{"previous", 1, 501, "previous"},
		{"before the first track: the placeholder", 0, 500, "play"},
		{"next wraps to 0", 498, 0, "next"},
		{"previous wraps to 999", 499, 999, "previous"},
		{"current", 0, 501, "play"},
		{"another", 0, 7, "play"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := playing(t)
				for i := range tt.tracks {
					st.SetTrack(player.Track{Title: fmt.Sprint(i)})
				}
				hu := serve(t, st)
				hu.send(hostReport(pkt(append([]byte{0x04, 0x00, 0x37}, be32(tt.to)...)...)))
				hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x37)
				synctest.Wait()
				if got := hu.rec.Calls(); !slices.Equal(got, []string{tt.want}) {
					t.Fatalf("phone commands = %v, want [%s]", got, tt.want)
				}
			})
		})
	}
}

// SetRepeat and SetShuffle are accepted without a phone command, as
// alexankitty/ipod answers them; Rockbox iap-lingo4.c answers both OK. The
// Jaguar sent SetRepeat 02 01 (car tests 3 and 5). GetRepeat and GetShuffle
// then return what was set, as an iPod does; they started off.
func TestRepeatAndShuffleAreAccepted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hu := serve(t, playing(t))
		hu.send(hostReport(pkt(0x04, 0x00, 0x2F)))
		hu.expect(0x04, 0x00, 0x30, 0x00)
		hu.send(hostReport(pkt(0x04, 0x00, 0x2C)))
		hu.expect(0x04, 0x00, 0x2D, 0x00)
		for _, req := range [][]byte{{0x04, 0x00, 0x31, 0x02, 0x01}, {0x04, 0x00, 0x2E, 0x01}} {
			hu.send(hostReport(pkt(req...)))
			hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, req[2])
		}
		hu.send(hostReport(pkt(0x04, 0x00, 0x2F)))
		hu.expect(0x04, 0x00, 0x30, 0x02)
		hu.send(hostReport(pkt(0x04, 0x00, 0x2C)))
		hu.expect(0x04, 0x00, 0x2D, 0x01)
		if got := hu.rec.Calls(); len(got) != 0 {
			t.Fatalf("phone commands = %v, want none", got)
		}
	})
}

// A session that stops after an authentication step, before any lingo
// setup or Extended Remote command, logs one stall line after 10 s.
func TestStallAfterAuthenticationIsLoggedOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.send(hostReport(pkt(0x00, 0x1A)))
		hu.expect(0x00, 0x02, 0x02, 0x1A)

		time.Sleep(9 * time.Second)
		if logged(st, "stall after") {
			t.Fatal("stall logged before 10 s")
		}
		time.Sleep(20 * time.Second)
		n := 0
		for _, ev := range st.Events() {
			if ev.Message == "stall after ipod-certificate requested-by-host for 10s" {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("stall lines = %d, want 1", n)
		}
	})
}

// Once the head unit moves on to lingo setup or Extended Remote commands,
// a quiet period is not a stall.
func TestNoStallPastAuthentication(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.send(hostReport(pkt(0x00, 0x1A)))
		hu.expect(0x00, 0x02, 0x02, 0x1A)
		hu.expectQuiet()
		time.Sleep(30 * time.Second)
		if logged(st, "stall after") {
			t.Fatal("stall logged after the session moved past authentication")
		}
	})
}

// A head unit that comes back after an unplug or an ignition cycle starts
// again with IdentifyDeviceLingoes or StartIDPS. /dev/iap0 reports no EOF
// in between, so the session itself must go back to its initial state.
// Rockbox (apps/iap/iap-lingo0.c, case 0x13) does the same: "Issuing this
// command exits any extended interface states", then iap_reset_device.
func TestNewIdentificationStartsAFreshSession(t *testing.T) {
	for _, tt := range []struct {
		name     string
		identify []byte
		ack      []byte
		mode     []byte // RequestRemoteUIMode
		modeIs   []byte // ReturnRemoteUIMode: standard
		next     []byte // ContextButtonStatus, next pressed
	}{
		{"IdentifyDeviceLingoes",
			[]byte{0x00, 0x13, 0, 0, 0, 0x15, 0, 0, 0, 0, 0, 0, 0, 0}, []byte{0x00, 0x02, 0x00, 0x13},
			[]byte{0x00, 0x03}, []byte{0x00, 0x04, 0x00},
			[]byte{0x02, 0x00, 0x08}},
		{"StartIDPS",
			[]byte{0x00, 0x38, 0x00, 0x01}, []byte{0x00, 0x02, 0x00, 0x01, 0x00, 0x38},
			[]byte{0x00, 0x03, 0x00, 0x02}, []byte{0x00, 0x04, 0x00, 0x02, 0x00},
			[]byte{0x02, 0x00, 0x00, 0x03, 0x08}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := playing(t)
				hu := serve(t, st)
				hu.enterExtendedMode()
				hu.send(hostReport(pkt(0x04, 0x00, 0x26, 0x01)))
				hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)
				hu.send(hostReport(pkt(0x02, 0x00, 0x08))) // next held down, then unplugged
				synctest.Wait()

				hu.send(hostReport(pkt(tt.identify...)))
				hu.expect(tt.ack...)
				st.SetStatus(player.StatusPlaying)
				time.Sleep(2 * time.Second) // a notification would come first
				hu.send(hostReport(pkt(tt.mode...)))
				hu.expect(tt.modeIs...)

				hu.send(hostReport(pkt(tt.next...)))
				synctest.Wait()
				if got := hu.rec.Calls(); !slices.Equal(got, []string{"next", "next"}) {
					t.Fatalf("calls = %v, want the new session's press to count", got)
				}
			})
		})
	}
}

// usblink polls the UDC state once a second, so right after enumeration it
// can still say "not attached" while the head unit is already talking.
func TestStaleLinkStateDoesNotDropNotifications(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		st.UpdateLink(func(l *player.Link) { l.UDCState = "not attached" })
		hu := serve(t, st)
		hu.enterExtendedMode()
		hu.startPlayback(st)
		hu.send(hostReport(pkt(0x04, 0x00, 0x26, 0x01)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)
		time.Sleep(900 * time.Millisecond)
		st.UpdateLink(func(l *player.Link) { l.UDCState, l.Configured = "configured", true })

		st.SetStatus(player.StatusPlaying)
		hu.expect(0x04, 0x00, 0x27, 0x04, 0x00, 0x00, 0x75, 0x94) // 30100 ms, at the 1 s tick
	})
}

func TestUnplugEndsTheHeadUnitsSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		st.UpdateLink(func(l *player.Link) { l.UDCState, l.Configured = "configured", true })
		hu := serve(t, st)
		hu.enterExtendedMode()
		if l := st.Snapshot().Link; !l.HIDActive || !l.IAPActive {
			t.Fatalf("link = %+v, want HID and iAP active", l)
		}

		st.UpdateLink(func(l *player.Link) { l.UDCState, l.Configured = "not attached", false })
		time.Sleep(5 * time.Second)
		if l := st.Snapshot().Link; l.HIDActive || l.IAPActive {
			t.Fatalf("link after unplug = %+v, want HID and iAP inactive", l)
		}
		if !logged(st, "head unit disconnected") {
			t.Fatal("disconnect not logged")
		}

		// Plugged in again: standard mode, active once it talks.
		st.UpdateLink(func(l *player.Link) { l.UDCState, l.Configured = "configured", true })
		hu.send(hostReport(pkt(0x00, 0x03)))
		hu.expect(0x00, 0x04, 0x00)
		if l := st.Snapshot().Link; !l.HIDActive || !l.IAPActive {
			t.Fatalf("link after replug = %+v, want HID and iAP active", l)
		}
	})
}

// A suspended device keeps its address and configuration (USB 2.0, 9.1.1.6),
// and the head unit carries on after a resume without identifying again.
// In every other state the kernel has no active configuration.
func TestSuspendKeepsTheHeadUnitsSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		setUDC(st, "configured")
		hu := serve(t, st)
		hu.enterExtendedMode()
		hu.startPlayback(st)
		hu.send(hostReport(pkt(0x04, 0x00, 0x26, 0x01)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)
		hu.send(hostReport(pkt(0x02, 0x00, 0x08))) // next, and held
		synctest.Wait()
		before := st.Snapshot().HeadUnit

		setUDC(st, "suspended")
		time.Sleep(time.Minute)
		setUDC(st, "configured")
		hu.send(hostReport(pkt(0x02, 0x00, 0x08))) // still held: not a new press
		synctest.Wait()
		if got := hu.rec.Calls(); !slices.Equal(got, []string{"next"}) {
			t.Fatalf("calls = %v, want one next", got)
		}

		if l := st.Snapshot().Link; !l.HIDActive || !l.IAPActive {
			t.Fatalf("link after a suspend = %+v, want HID and iAP active", l)
		}
		if got := st.Snapshot().HeadUnit; got != before {
			t.Fatalf("session facts = %+v, want %+v", got, before)
		}
		// Still in extended mode with notifications on.
		st.SetTrack(player.Track{Title: "Next"})
		hu.expect(0x04, 0x00, 0x27, 0x01, 0x00, 0x00, 0x01, 0xF6) // index 502
	})
}

func TestLosingTheConfigurationEndsTheSession(t *testing.T) {
	for _, udc := range []string{"not attached", "attached", "powered", "default", "addressed"} {
		t.Run(udc, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := playing(t)
				setUDC(st, "configured")
				hu := serve(t, st)
				hu.enterExtendedMode()
				setUDC(st, "suspended") // a suspend first must not hide it
				time.Sleep(5 * time.Second)
				setUDC(st, udc)
				time.Sleep(5 * time.Second)
				setUDC(st, "configured")
				hu.send(hostReport(pkt(0x00, 0x03)))
				hu.expect(0x00, 0x04, 0x00) // standard mode
			})
		})
	}
}

// Most cars in the traces posted to github.com/oandrew/ipod-gadget enter
// extended mode with SetUIMode 0x01, not EnterRemoteUIMode: issue 4, 15 and
// 28 send 00 37 tt tt 01, then SetPlayStatusChangeNotification. oandrew/ipod
// acknowledges the command without changing the mode.
func TestSetUIModeEntersExtendedMode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.send(hostReport(pkt(0x00, 0x38, 0x00, 0x00)))
		hu.expect(0x00, 0x02, 0x00, 0x00, 0x00, 0x38)
		hu.send(hostReport(pkt(0x00, 0x37, 0x00, 0x11, 0x01)))
		hu.expect(0x00, 0x02, 0x00, 0x11, 0x00, 0x37)
		hu.startPlayback(st)
		hu.send(hostReport(pkt(0x04, 0x00, 0x26, 0x00, 0x1A, 0x00, 0x00, 0x08, 0x2D)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x1A, 0x00, 0x00, 0x26)
		st.SetStatus(player.StatusPlaying)
		hu.expect(0x04, 0x00, 0x27, 0x00, 0x01, 0x04, 0x00, 0x00, 0x77, 0x24)
	})
}

// Cars also ask for mask 0x82E and 0xA2F (ipod-gadget issues 15 and 4): bit
// 1 is the extended play status. Codes from libiap
// (src/iap/spec/lingoes/extended-interface/play-status-change-notification.h,
// which cites the Accessory Firmware Specification p. 426): 0x06, then 0x02
// stopped, 0x0A playing, 0x0B paused.
func TestExtendedPlayStatusNotifications(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.enterExtendedMode()
		hu.startPlayback(st)
		hu.send(hostReport(pkt(0x04, 0x00, 0x26, 0x00, 0x00, 0x00, 0x02)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)
		for _, tt := range []struct {
			status player.Status
			want   byte
		}{{player.StatusPlaying, 0x0A}, {player.StatusPaused, 0x0B}, {player.StatusStopped, 0x02}} {
			st.SetStatus(tt.status)
			hu.expect(0x04, 0x00, 0x27, 0x06, tt.want)
		}
	})
}

// A BMW ComBox sends twelve identification tokens (ipod-gadget issue 23,
// trace1.txt; its strings are replaced here). The 67-byte reply needs two
// reports. With oandrew/ipod's report table the first went out as report 9,
// and the car started identification over, twelve times.
func TestLongIdentificationReplyUsesInputReports(t *testing.T) {
	hu := serve(t, playing(t))
	hu.send(hostReport(pkt(0x00, 0x38, 0x00, 0x00)))
	hu.expect(0x00, 0x02, 0x00, 0x00, 0x00, 0x38)

	tokens := []byte{0x00, 0x39, 0x00, 0x07, 0x0C,
		0x12, 0x00, 0x00, 0x07, 0x00, 0x02, 0x03, 0x04, 0x0A, 0x0C, 0x0D, 0x00, 0x00, 0x00, 0x02, 0x00, 0x00, 0x02, 0x00,
		0x0A, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x02, 0x14}
	for _, info := range []byte{0x01, 0x04, 0x05, 0x06, 0x07, 0x08} {
		tokens = append(tokens, 0x05, 0x00, 0x02, info, 'A', 0x00)
	}
	tokens = append(tokens, 0x05, 0x00, 0x02, 0x09, 0xFF, 0xFC)
	tokens = append(tokens, 0x06, 0x00, 0x04, 0x01, 'c', '.', 0x00)
	tokens = append(tokens, 0x0D, 0x00, 0x05, 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 'A', 0x00)
	tokens = append(tokens, 0x10, 0x00, 0x07, 0x00, 0x08, 0x00, 0x06, 0x02, 0x80, 0x01, 0xE0, 0x02, 0x80, 0x01, 0xE0, 0x01, 0x78)
	frame := pkt(tokens...)
	hu.send(append([]byte{0x09, 0x02}, frame[:62]...))
	hu.send(append(append([]byte{0x09, 0x01}, frame[62:]...), make([]byte, 124-len(frame))...))

	// One entry per token: length, token ID, 0x00 accepted, and for some
	// the token's sub-ID. From the captured reply.
	want := pkt(0x00, 0x3A, 0x00, 0x07, 0x0C,
		0x03, 0x00, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00,
		0x04, 0x00, 0x02, 0x00, 0x01, 0x04, 0x00, 0x02, 0x00, 0x04, 0x04, 0x00, 0x02, 0x00, 0x05,
		0x04, 0x00, 0x02, 0x00, 0x06, 0x04, 0x00, 0x02, 0x00, 0x07, 0x04, 0x00, 0x02, 0x00, 0x08,
		0x04, 0x00, 0x02, 0x00, 0x09, 0x04, 0x00, 0x04, 0x00, 0x01, 0x03, 0x00, 0x05, 0x00, 0x03, 0x00, 0x07, 0x00)
	if got := readFrame(t, hu); !bytes.Equal(got, want) {
		t.Fatalf("reply\n got % X\nwant % X", got, want)
	}
}

// The retry counter of GetDevAuthenticationSignature starts at 1: Rockbox
// (apps/iap/iap-core.c, AUST_CERTDONE) and libiap (src/iap/iap.c,
// send_auth_challenge_sig_cb) send 1, and a 2015 Mini did not answer 0
// (github.com/oandrew/ipod-gadget issue 36). oandrew/ipod sends 0.
func TestSignatureRequestStartsAtRetryOne(t *testing.T) {
	hu := serve(t, playing(t))
	hu.send(hostReport(pkt(0x00, 0x15, 0x02, 0x00, 0x00, 0x00, 0xC1)))
	hu.expect(0x00, 0x16, 0x00) // certificate accepted
	hu.expect(0x0A, 0x02)
	hu.expect(0x00, 0x27, 0x00)
	hu.expectChallenge(0x00, 0x17)
}

// The challenge is fresh for each request and not all zero, as a real
// iPod's (Rockbox apps/iap/iap-core.c, AUST_CERTDONE). oandrew/ipod sends
// 20 zero bytes.
func TestSignatureChallengeIsFresh(t *testing.T) {
	var seen [][]byte
	for range 2 {
		hu := serve(t, playing(t))
		hu.send(hostReport(pkt(0x00, 0x15, 0x02, 0x00, 0x00, 0x00, 0xC1)))
		hu.expect(0x00, 0x16, 0x00)
		hu.expect(0x0A, 0x02)
		hu.expect(0x00, 0x27, 0x00)
		c := hu.expectChallenge(0x00, 0x17)
		if bytes.Equal(c, make([]byte, 20)) {
			t.Fatal("challenge is all zero")
		}
		seen = append(seen, c)
	}
	if bytes.Equal(seen[0], seen[1]) {
		t.Fatalf("two sessions sent the same challenge % X", seen[0])
	}
}

func TestIDPSAccessoryAuthenticationIsLogged(t *testing.T) {
	st := playing(t)
	hu := serve(t, st)
	hu.send(hostReport(pkt(0x00, 0x38, 0x00, 0x01)))
	hu.expect(0x00, 0x02, 0x00, 0x01, 0x00, 0x38)
	hu.send(hostReport(pkt(0x00, 0x3B, 0x00, 0x02, 0x00)))
	hu.expect(0x00, 0x3C, 0x00, 0x02, 0x00)
	hu.expect(0x00, 0x14, 0x00, 0x01)
	if !logged(st, "auth accessory-certificate accessory-to-ipod: requested") {
		t.Fatal("certificate request after EndIDPS not logged")
	}
}

// The facts behind the diagnostics belong to one head unit session: a new
// identification or an unplug starts them over.
func TestSessionFactsStartOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		setUDC(st, "configured")
		hu := serve(t, st)
		facts := func() player.HeadUnit { synctest.Wait(); return st.Snapshot().HeadUnit }
		use := func() {
			t.Helper()
			for _, c := range []byte{0x20, 0x22, 0x24} { // title, artist, album
				hu.send(hostReport(pkt(0x04, 0x00, c, 0, 0, 0, 0)))
				hu.read()
			}
			hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x03)))
			hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
		}
		want := player.HeadUnit{DigitalAudio: player.DigitalAudioNone}
		if got := facts(); got != want {
			t.Fatalf("before any head unit: %+v, want %+v", got, want)
		}

		use()
		want = player.HeadUnit{TextRequests: 3, ControlsOK: 1, LastControl: "next", LastControlOK: true, DigitalAudio: player.DigitalAudioNone}
		if got := facts(); got != want {
			t.Fatalf("after use: %+v, want %+v", got, want)
		}

		// A later failure replaces the earlier success.
		hu.rec.mu.Lock()
		hu.rec.fail = errors.New("no Bluetooth media player")
		hu.rec.mu.Unlock()
		hu.send(hostReport(pkt(0x02, 0x00, 0x10)))
		want.ControlsFailed, want.LastControl, want.LastControlOK = 1, "button previous", false
		if got := facts(); got != want {
			t.Fatalf("after a failed button: %+v, want %+v", got, want)
		}
		hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x05))) // fast forward
		hu.expect(0x04, 0x00, 0x01, 0x02, 0x00, 0x29)
		want.ControlsFailed, want.LastControl = 2, "play control 0x05"
		if got := facts(); got != want {
			t.Fatalf("after fast forward: %+v, want %+v", got, want)
		}

		last := want.Session
		startsOver := func(what string) {
			t.Helper()
			got := facts()
			if got.Session <= last {
				t.Fatalf("%s: session %d after %d", what, got.Session, last)
			}
			last = got.Session
			if got != (player.HeadUnit{Session: last, DigitalAudio: player.DigitalAudioNone}) {
				t.Fatalf("%s: %+v, want nothing from before", what, got)
			}
			hu.rec.mu.Lock()
			hu.rec.fail = nil
			hu.rec.mu.Unlock()
			use()
		}
		hu.send(hostReport(pkt(0x00, 0x13, 0, 0, 0, 0x15, 0, 0, 0, 0, 0, 0, 0, 0)))
		hu.read()
		startsOver("identified again")
		setUDC(st, "not attached")
		time.Sleep(5 * time.Second)
		setUDC(st, "configured")
		startsOver("unplugged")
	})
}

// The gadget device was closed and opened again.
func TestSessionFactsStartOverWhenTheDeviceCloses(t *testing.T) {
	st := playing(t)
	ipodEnd, accEnd := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- iap.Serve(context.Background(), ipodEnd, st, &recorder{st: st}) }()
	accEnd.Write(hostReport(pkt(0x04, 0x00, 0x20, 0, 0, 0, 0)))
	accEnd.Read(make([]byte, 64))
	before := st.Snapshot().HeadUnit
	accEnd.Close()
	<-done
	want := player.HeadUnit{Session: before.Session + 1, DigitalAudio: player.DigitalAudioNone}
	if got := st.Snapshot().HeadUnit; before.TextRequests != 1 || got != want {
		t.Fatalf("facts = %+v, then %+v; want one text request, then %+v", before, got, want)
	}
}

// panickingPhone panics on Play, standing in for a bug in a handler.
type panickingPhone struct{ nopPhone }

func (panickingPhone) Play() error { panic("bug") }

type nopPhone struct{}

func (nopPhone) Play() error     { return nil }
func (nopPhone) Pause() error    { return nil }
func (nopPhone) Next() error     { return nil }
func (nopPhone) Previous() error { return nil }

// A panic in a phone command drops that command, with a log line, and the
// session goes on.
func TestPanicDropsOneCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serveWith(t, st, panickingPhone{})
		hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x0A))) // PlayControl play
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
		hu.expectQuiet()
		synctest.Wait()
		expectLogged(t, st, "play: panic: bug")
	})
}

// Until the head unit starts playback, GetPlayStatus shows a stopped iPod
// with length and position 0, while the track list and the titles are
// reported. The 2014 Jaguar XF sent PlayCurrentSelection after a
// "stopped" status, also while it was told of tracks (car test 3). On
// PlayCurrentSelection the phone is told to play and GetPlayStatus reports
// the phone's state; a new identification starts over.
func TestStoppedUntilTheCarStartsPlayback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.enterExtendedMode()
		stoppedView := func() {
			t.Helper()
			hu.send(hostReport(pkt(0x04, 0x00, 0x1C)))
			hu.expect(0x04, 0x00, 0x1D, 0, 0, 0, 0, 0, 0, 0, 0, 0x00)
			hu.send(hostReport(pkt(0x04, 0x00, 0x35)))
			hu.expect(0x04, 0x00, 0x36, 0, 0, 0x03, 0xE8)
			hu.send(hostReport(pkt(0x04, 0x00, 0x1E)))
			hu.expect(0x04, 0x00, 0x1F, 0, 0, 0x01, 0xF5)
			hu.send(hostReport(pkt(0x04, 0x00, 0x20, 0, 0, 0, 0)))
			hu.expect(0x04, 0x00, 0x21, 'S', 'o', 'n', 'g', 0x00)
		}
		stoppedView()

		hu.send(hostReport(pkt(0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x28)
		if got := hu.rec.Calls(); !slices.Equal(got, []string{"play"}) {
			t.Fatalf("calls = %v, want play", got)
		}
		expectLogged(t, st, "car started playback (0x28)")
		hu.send(hostReport(pkt(0x04, 0x00, 0x1C))) // 200 s, at 30 s, playing
		hu.expect(0x04, 0x00, 0x1D, 0x00, 0x03, 0x0D, 0x40, 0x00, 0x00, 0x75, 0x30, 0x01)

		hu.send(hostReport(pkt(0x00, 0x13, 0, 0, 0, 0x15, 0, 0, 0, 0, 0, 0, 0, 0)))
		hu.expect(0x00, 0x02, 0x00, 0x13)
		stoppedView()
	})
}

// Before playback starts, notifications show a stopped iPod: no position
// ticks while the phone plays. A new track is notified, so the head unit
// reads the new titles. After the start the positions follow.
func TestNotificationsBeforeAndAfterTheStartOfPlayback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.enterExtendedMode()
		hu.send(hostReport(pkt(0x04, 0x00, 0x26, 0x01)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)
		st.SetStatus(player.StatusPlaying)
		hu.expectSilence(5 * time.Second)
		st.SetTrack(player.Track{Title: "Second"})
		hu.expect(0x04, 0x00, 0x27, 0x01, 0x00, 0x00, 0x01, 0xF6) // index 502
		hu.expectSilence(5 * time.Second)

		hu.send(hostReport(pkt(0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x28)
		if f := readFrame(t, hu); !bytes.HasPrefix(f[2:], []byte{0x04, 0x00, 0x27, 0x04}) {
			t.Fatalf("after the start: % X, want a position notification", f)
		}
	})
}

// Before playback has started the iPod shows "stopped", so the head unit's
// play/pause toggle means play, also while the phone plays, and it starts
// playback like PlayCurrentSelection. A second toggle within 1 s is
// answered and ignored.
func TestToggleBeforePlaybackPlays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		st.SetStatus(player.StatusPlaying)
		hu := serve(t, st)
		hu.enterExtendedMode()
		hu.send(hostReport(pkt(0x04, 0x00, 0x26, 0x01)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)
		hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x01)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
		hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x01)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
		if got := hu.rec.Calls(); !slices.Equal(got, []string{"play"}) {
			t.Fatalf("calls = %v, want one play", got)
		}
		expectLogged(t, st, "car started playback (0x29 toggle)")
	})
}

// The Simple Remote play/pause button does the same.
func TestPlayPauseButtonBeforePlaybackPlays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		st.SetStatus(player.StatusPlaying)
		hu := serve(t, st)
		hu.enterExtendedMode()
		hu.send(hostReport(pkt(0x02, 0x00, 0x01)))
		hu.send(hostReport(pkt(0x04, 0x00, 0x1C))) // playing: started
		hu.expect(0x04, 0x00, 0x1D, 0x00, 0x03, 0x0D, 0x40, 0x00, 0x00, 0x75, 0x30, 0x01)
		if got := hu.rec.Calls(); !slices.Equal(got, []string{"play"}) {
			t.Fatalf("calls = %v, want play", got)
		}
		expectLogged(t, st, "car started playback (button play/pause)")
	})
}

// After PlayCurrentSelection the 2014 Jaguar XF sent a burst of toggles,
// 0.9 s later and about 0.19 s apart, for 1.4 s (car test 3). A toggle
// within 1 s of the last toggle or of the start of playback is answered and
// ignored, so the burst does not undo the play. A toggle after 1 s of quiet
// acts.
func TestToggleBurstAfterPlayCurrentSelectionIsIgnored(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.enterExtendedMode()
		hu.send(hostReport(pkt(0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x28)
		toggle := func() {
			t.Helper()
			hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x01)))
			hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
		}
		time.Sleep(900 * time.Millisecond)
		for burst := time.Now(); time.Since(burst) <= 1400*time.Millisecond; {
			toggle()
			time.Sleep(190 * time.Millisecond)
		}
		if got := hu.rec.Calls(); !slices.Equal(got, []string{"play"}) {
			t.Fatalf("calls after the burst = %v, want one play", got)
		}
		time.Sleep(time.Second)
		toggle()
		if got := hu.rec.Calls(); !slices.Equal(got, []string{"play", "pause"}) {
			t.Fatalf("calls = %v, want play, pause", got)
		}
	})
}

// The Jaguar sent PlayCurrentSelection four times within 70 ms; the 1 s
// toggle window starts again with each one (car test 3).
func TestToggleWindowStartsAtTheLastPlayCurrentSelection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.enterExtendedMode()
		for range 4 {
			hu.send(hostReport(pkt(0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF)))
			hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x28)
			time.Sleep(25 * time.Millisecond)
		}
		time.Sleep(950 * time.Millisecond) // 1.05 s after the first, 0.975 s after the last
		hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x01)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
		if got := hu.rec.Calls(); !slices.Equal(got, []string{"play", "play", "play", "play"}) {
			t.Fatalf("calls = %v, want the four plays of PlayCurrentSelection only", got)
		}
	})
}

// A toggle after playback has started, while the phone's media player is
// still missing, is a play that waits for it, answered with success.
func TestToggleWithoutAMediaPlayerWaitsForIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := player.New()
		hu := serve(t, st)
		hu.enterExtendedMode()
		hu.send(hostReport(pkt(0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x28)
		hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x02))) // pause drops the pending play
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
		time.Sleep(2 * time.Second)
		hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x01)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
		if got := hu.rec.Calls(); !slices.Equal(got, []string{"pause"}) {
			t.Fatalf("calls without a media player = %v, want only the pause", got)
		}
		st.SetPlayerConnected(true)
		time.Sleep(time.Second)
		if got := hu.rec.Calls(); !slices.Equal(got, []string{"pause", "play"}) {
			t.Fatalf("calls = %v, want pause, play", got)
		}
	})
}

// The Simple Remote play button starts playback too.
func TestPlayButtonStartsPlayback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.enterExtendedMode()
		hu.send(hostReport(pkt(0x02, 0x00, 0x00, 0x01))) // bit 8: play/resume
		synctest.Wait()                                  // the phone plays
		hu.send(hostReport(pkt(0x04, 0x00, 0x1C)))       // playing: started
		hu.expect(0x04, 0x00, 0x1D, 0x00, 0x03, 0x0D, 0x40, 0x00, 0x00, 0x75, 0x30, 0x01)
		expectLogged(t, st, "car started playback (button play)")
	})
}

// A head unit that starts playback before the phone's media player is there
// gets success and the track view; the phone is told to play once it
// appears, once. A pause from the head unit or a new identification drops
// the pending play.
func TestPlayWaitsForThePhone(t *testing.T) {
	for _, tt := range []struct {
		name   string
		before []byte // sent after PlayCurrentSelection, nil for none
		reply  []byte
		want   []string
	}{
		{"phone appears", nil, nil, []string{"play"}},
		{"paused first", []byte{0x04, 0x00, 0x29, 0x0B}, []byte{0x04, 0x00, 0x01, 0x00, 0x00, 0x29}, []string{"pause"}},
		{"new identification", []byte{0x00, 0x13, 0, 0, 0, 0x15, 0, 0, 0, 0, 0, 0, 0, 0}, []byte{0x00, 0x02, 0x00, 0x13}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := player.New()
				hu := serve(t, st)
				hu.enterExtendedMode()
				hu.send(hostReport(pkt(0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF)))
				hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x28)
				hu.send(hostReport(pkt(0x04, 0x00, 0x35)))
				hu.expect(0x04, 0x00, 0x36, 0, 0, 0x03, 0xE8)
				if tt.before != nil {
					hu.send(hostReport(pkt(tt.before...)))
					hu.expect(tt.reply...)
				}
				time.Sleep(5 * time.Second)
				if got := hu.rec.Calls(); len(got) != 0 && tt.before == nil {
					t.Fatalf("calls without a phone = %v, want none", got)
				}
				st.SetPlayerConnected(true)
				time.Sleep(5 * time.Second)
				if got := hu.rec.Calls(); !slices.Equal(got, tt.want) {
					t.Fatalf("calls = %v, want %v", got, tt.want)
				}
			})
		})
	}
}

// A play command from the head unit shows "playing" at once, as on an iPod,
// even before the phone's media player is there: the position runs from 0
// and repeated plays keep it; the length is the placeholder hour. In car test 5 the Jaguar sent six rounds of
// PlayCurrentSelection in 7 s while it was told "stopped"; the phone's
// player appeared at 32 s. Once the phone is there it is told to play, and
// from then on its own state is shown.
func TestPlayIsShownBeforeThePhoneIsThere(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := player.New()
		hu := serve(t, st)
		hu.enterExtendedMode()
		hu.send(hostReport(pkt(0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x28)
		hu.send(hostReport(pkt(0x04, 0x00, 0x1C)))
		hu.expect(0x04, 0x00, 0x1D, 0, 0x36, 0xEE, 0x80, 0, 0, 0, 0, 0x01) // playing, the placeholder hour, at 0
		time.Sleep(time.Second)
		hu.send(hostReport(pkt(0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x28)
		hu.send(hostReport(pkt(0x04, 0x00, 0x1C)))
		hu.expect(0x04, 0x00, 0x1D, 0, 0x36, 0xEE, 0x80, 0, 0, 0x03, 0xE8, 0x01) // still playing, at 1 s

		st.SetTrack(player.Track{Title: "Song", Duration: 200 * time.Second})
		st.SetPosition(0)
		st.SetPlayerConnected(true) // paused, until the play reaches it
		time.Sleep(time.Second)
		if got := hu.rec.Calls(); !slices.Equal(got, []string{"play"}) {
			t.Fatalf("calls = %v, want one play", got)
		}
		st.SetPosition(10 * time.Second)
		hu.send(hostReport(pkt(0x04, 0x00, 0x1C)))
		hu.expect(0x04, 0x00, 0x1D, 0, 0x03, 0x0D, 0x40, 0, 0, 0x27, 0x10, 0x01) // the phone's track and position

		st.SetStatus(player.StatusPaused) // paused on the phone
		hu.send(hostReport(pkt(0x04, 0x00, 0x1C)))
		hu.expect(0x04, 0x00, 0x1D, 0, 0x03, 0x0D, 0x40, 0, 0, 0x27, 0x10, 0x02)
	})
}

// After the car's play, it is shown playing while the phone has sent no
// track data, whether the phone's player is there yet or appears later
// and does not report playing: the position runs from the play. Once real
// track data come, the phone's own state is shown.
func TestCarsPlayIsShownUntilTheTrackData(t *testing.T) {
	for _, tt := range []struct {
		name        string
		playerFirst bool
	}{{"player appears later", false}, {"player there, not playing", true}} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := player.New()
				st.SetPlayerConnected(tt.playerFirst)
				st.SetStatus(player.StatusPaused)
				rec := &recorder{st: player.New()} // the phone does not report its play
				hu := serveWith(t, st, rec)
				hu.enterExtendedMode()
				hu.send(hostReport(pkt(0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF)))
				hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x28)
				st.SetPlayerConnected(true)
				time.Sleep(time.Second)
				if got := rec.Calls(); !slices.Equal(got, []string{"play"}) {
					t.Fatalf("calls = %v, want one play", got)
				}
				hu.send(hostReport(pkt(0x04, 0x00, 0x1C)))
				hu.expect(0x04, 0x00, 0x1D, 0, 0x36, 0xEE, 0x80, 0, 0, 0x03, 0xE8, 0x01)
				time.Sleep(3 * time.Second) // past toggleHold
				hu.send(hostReport(pkt(0x04, 0x00, 0x1C)))
				hu.expect(0x04, 0x00, 0x1D, 0, 0x36, 0xEE, 0x80, 0, 0, 0x0F, 0xA0, 0x01)
				st.SetTrack(player.Track{Title: "Song", Duration: 200 * time.Second})
				hu.send(hostReport(pkt(0x04, 0x00, 0x1C)))
				hu.expect(0x04, 0x00, 0x1D, 0, 0x03, 0x0D, 0x40, 0, 0, 0, 0, 0x02) // the phone's own state
			})
		})
	}
}

// The head unit is notified of a play before the phone is there: the extended
// status says playing and the position runs from 0.
func TestPlayWithoutThePhoneIsNotified(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := player.New()
		hu := serve(t, st)
		hu.enterExtendedMode()
		hu.send(hostReport(pkt(0x04, 0x00, 0x26, 0x00, 0x00, 0x00, 0x0A))) // extended status, position
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)
		hu.send(hostReport(pkt(0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x28)
		hu.expect(0x04, 0x00, 0x27, 0x06, 0x0A)
		hu.expect(0x04, 0x00, 0x27, 0x04, 0x00, 0x00, 0x01, 0xF4) // at the same tick, 500 ms after the play
	})
}

// Every database category has one record, the tracks 1000 as the track
// list (senyeah/ipod-bridge, bridge/pod.go, 0x18), from the first command
// on, phone or not: JLR head units of the same family showed "Device Error" for an
// iPod with an empty library, and played once it had one song.
func TestEveryDatabaseCategoryHasOneRecord(t *testing.T) {
	for _, phone := range []bool{true, false} {
		t.Run(fmt.Sprintf("phone %v", phone), func(t *testing.T) {
			st := player.New()
			if phone {
				st = playing(t)
			}
			hu := serve(t, st)
			for cat := byte(0x01); cat <= 0x09; cat++ { // playlist ... nested playlist
				hu.send(hostReport(pkt(0x04, 0x00, 0x18, cat)))
				if cat == 0x05 { // tracks: the track list, as GetNumPlayingTracks
					hu.expect(0x04, 0x00, 0x19, 0, 0, 0x03, 0xE8)
					continue
				}
				hu.expect(0x04, 0x00, 0x19, 0, 0, 0, 1)
			}
		})
	}
}

// RetrieveCategorizedDatabaseRecords returns the one record: the current
// track's title, artist or album, or a name when there is none.
func TestDatabaseRecordNamesTheCurrentTrack(t *testing.T) {
	for _, tt := range []struct {
		name  string
		phone bool
		cat   byte
		want  string
	}{
		{"playlist", true, 0x01, "JaguarConnect"},
		{"artist", true, 0x02, "Band"},
		{"album", true, 0x03, "LP"},
		{"genre", true, 0x04, "Bluetooth"},
		{"track", true, 0x05, "Song"},
		{"podcast", true, 0x08, "Bluetooth"},
		{"artist, no phone", false, 0x02, "Bluetooth"},
		{"track, no phone", false, 0x05, "JaguarConnect"},
		{"playlist, no phone", false, 0x01, "JaguarConnect"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			st := player.New()
			if tt.phone {
				st = playing(t)
			}
			hu := serve(t, st)
			hu.send(hostReport(pkt(0x04, 0x00, 0x1A, tt.cat, 0, 0, 0, 0, 0, 0, 0, 1)))
			hu.expect(slices.Concat([]byte{0x04, 0x00, 0x1B, 0, 0, 0, 0}, []byte(tt.want), []byte{0})...)
		})
	}
}

// Without track data from the phone every name is a placeholder, never
// empty, and the track lasts an hour, as in senyeah/ipod-bridge
// (bridge/pod.go): in car test 5 the Jaguar read the titles of indexes 0-7
// from 26.7 s, got empty strings and a track of length 0, and never read
// the audio endpoint; the phone's metadata came at 32 s.
func TestNoTrackDataGivesPlaceholders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := player.New()
		hu := serve(t, st)
		for i := range byte(8) {
			for _, tt := range []struct {
				cmd  byte
				want string
			}{{0x20, "JaguarConnect"}, {0x22, "Bluetooth"}, {0x24, "Bluetooth"}} {
				hu.send(hostReport(pkt(0x04, 0x00, tt.cmd, 0, 0, 0, i)))
				hu.expect(slices.Concat([]byte{0x04, 0x00, tt.cmd + 1}, []byte(tt.want), []byte{0})...)
			}
		}
		hu.send(hostReport(pkt(0x04, 0x00, 0x0C, 0x05, 0, 0, 0, 3, 0, 0))) // genre
		hu.expect(slices.Concat([]byte{0x04, 0x00, 0x0D, 0x05}, []byte("Bluetooth"), []byte{0})...)
		hu.send(hostReport(pkt(0x04, 0x00, 0x0C, 0x00, 0, 0, 0, 3, 0, 0))) // caps: 3600000 ms
		hu.expect(0x04, 0x00, 0x0D, 0x00, 0, 0, 0, 0, 0x00, 0x36, 0xEE, 0x80, 0, 0)
	})
}

// After the first play without track data, the placeholder track plays: an
// hour long, the position running from the play and starting over after
// the hour. The phone's metadata then replaces it, with a track index
// notification.
func TestPlaceholderTrackPlaysUntilTheMetadataComes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := player.New()
		hu := serve(t, st)
		hu.enterExtendedMode()
		hu.send(hostReport(pkt(0x04, 0x00, 0x1C)))
		hu.expect(0x04, 0x00, 0x1D, 0, 0, 0, 0, 0, 0, 0, 0, 0x00) // stopped until the first play
		hu.send(hostReport(pkt(0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x28)
		time.Sleep(2 * time.Second)
		hu.send(hostReport(pkt(0x04, 0x00, 0x1C)))
		hu.expect(0x04, 0x00, 0x1D, 0x00, 0x36, 0xEE, 0x80, 0, 0, 0x07, 0xD0, 0x01) // 1 h, at 2 s, playing
		time.Sleep(time.Hour)
		hu.send(hostReport(pkt(0x04, 0x00, 0x1C)))
		hu.expect(0x04, 0x00, 0x1D, 0x00, 0x36, 0xEE, 0x80, 0, 0, 0x07, 0xD0, 0x01) // over again

		hu.send(hostReport(pkt(0x04, 0x00, 0x26, 0x00, 0x00, 0x00, 0x04))) // track index
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)
		st.SetTrack(player.Track{Title: "Song", Artist: "Band", Album: "LP", Duration: 200 * time.Second})
		hu.expect(0x04, 0x00, 0x27, 0x01, 0, 0, 0x01, 0xF5) // index 501: the placeholder was 500
		hu.send(hostReport(pkt(0x04, 0x00, 0x1E)))
		hu.expect(0x04, 0x00, 0x1F, 0, 0, 0x01, 0xF5)
		hu.send(hostReport(pkt(0x04, 0x00, 0x20, 0, 0, 0x01, 0xF5)))
		hu.expect(slices.Concat([]byte{0x04, 0x00, 0x21}, []byte("Song"), []byte{0})...)
	})
}

// Track records are read at any index of the 1000, each named after the
// current track or its placeholder; a range stops at the end.
func TestTrackRecordsAtAnyIndex(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hu := serve(t, player.New())
		want := func(i uint32) []byte {
			return slices.Concat([]byte{0x04, 0x00, 0x1B}, be32(i), []byte("JaguarConnect\x00"))
		}
		hu.send(hostReport(pkt(slices.Concat([]byte{0x04, 0x00, 0x1A, 0x05}, be32(500), be32(1))...)))
		hu.expect(want(500)...)
		hu.send(hostReport(pkt(slices.Concat([]byte{0x04, 0x00, 0x1A, 0x05}, be32(997), be32(5))...)))
		for i := uint32(997); i < 1000; i++ {
			hu.expect(want(i)...)
		}
		hu.expectSilence(time.Second)
	})
}

// A read of many track records returns at most maxRecords of them, as
// iPico does (ext.c, "don't clog the queue"): the replies go out while the
// session holds its lock, and the head unit's other commands wait.
func TestTrackRecordReadsAreCapped(t *testing.T) {
	for _, count := range []int32{-1, 1000} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				hu := serve(t, player.New())
				hu.send(hostReport(pkt(slices.Concat([]byte{0x04, 0x00, 0x1A, 0x05}, be32(0), be32(uint32(count)))...)))
				for i := range uint32(16) {
					hu.expect(slices.Concat([]byte{0x04, 0x00, 0x1B}, be32(i), []byte("JaguarConnect\x00"))...)
				}
				hu.expectSilence(time.Second)
			})
		})
	}
}

// slowPhone takes 5 s for Play, as long as a BlueZ call may (D-Bus timeout).
type slowPhone struct{ *recorder }

func (p slowPhone) Play() error {
	time.Sleep(5 * time.Second)
	return p.recorder.Play()
}

// A slow phone does not hold up the answers to the head unit.
func TestSlowPhoneDoesNotDelayAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		rec := &recorder{st: st}
		hu := serveWith(t, st, slowPhone{rec})
		start := time.Now()
		hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x0A))) // play
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
		hu.send(hostReport(pkt(0x04, 0x00, 0x1C)))
		hu.read()
		if d := time.Since(start); d != 0 {
			t.Fatalf("answered after %v, want at once", d)
		}
		time.Sleep(6 * time.Second)
		if got := rec.Calls(); !slices.Equal(got, []string{"play"}) {
			t.Fatalf("calls = %v, want play", got)
		}
	})
}

// Every form of play from the head unit ends the stopped view.
func TestEveryPlayCommandStartsPlayback(t *testing.T) {
	for _, tt := range []struct {
		name, log string
		cmd       []byte
		ack       bool
	}{
		{"PlayCurrentSelection", "0x28", []byte{0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF}, true},
		{"PlayControl toggle", "0x29 toggle", []byte{0x04, 0x00, 0x29, 0x01}, true},
		{"PlayControl play", "0x29 play", []byte{0x04, 0x00, 0x29, 0x0A}, true},
		{"SetCurrentPlayingTrack 0", "0x37", []byte{0x04, 0x00, 0x37, 0, 0, 0, 0}, true},
		{"Simple Remote play/pause", "button play/pause", []byte{0x02, 0x00, 0x01}, false},
		{"Simple Remote play", "button play", []byte{0x02, 0x00, 0x00, 0x01}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := playing(t)
				hu := serve(t, st)
				hu.enterExtendedMode()
				hu.send(hostReport(pkt(tt.cmd...)))
				if tt.ack {
					hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, tt.cmd[2])
				}
				synctest.Wait()
				hu.send(hostReport(pkt(0x04, 0x00, 0x1C))) // 200 s, at 30 s, playing
				hu.expect(0x04, 0x00, 0x1D, 0x00, 0x03, 0x0D, 0x40, 0x00, 0x00, 0x75, 0x30, 0x01)
				expectLogged(t, st, "car started playback ("+tt.log+")")
			})
		})
	}
}

// With the phone stuck, commands beyond the queue's room are dropped with a
// log line; the head unit is still answered at once.
func TestCommandsBeyondTheQueueAreDropped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serveWith(t, st, slowPhone{&recorder{st: st}})
		start := time.Now()
		for range 20 {
			hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x0A))) // play
			hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
		}
		hu.send(hostReport(pkt(0x04, 0x00, 0x1C)))
		hu.read()
		if d := time.Since(start); d != 0 {
			t.Fatalf("answered after %v, want at once", d)
		}
		expectLogged(t, st, "play dropped: the phone has 16 commands waiting")
		hu.conn.Close()
		hu.done <- <-hu.done        // the session has ended; for the cleanup
		time.Sleep(5 * time.Second) // the play with the phone ends
	})
}

// When the session ends, the queued phone commands are dropped with a log
// line and the session ends at once, so the device can be opened again.
func TestSessionEndDropsQueuedCommands(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serveWith(t, st, slowPhone{&recorder{st: st}})
		for range 3 {
			hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x0A))) // play
			hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
		}
		synctest.Wait() // the first play is with the phone
		hu.conn.Close()
		closed := time.Now()
		hu.done <- <-hu.done // the session has ended; for the cleanup
		if d := time.Since(closed); d != 0 {
			t.Fatalf("session ended %v after the close, want at once", d)
		}
		time.Sleep(5 * time.Second) // the play with the phone ends
		expectLogged(t, st, "play dropped: the session ended")
	})
}

// A request past record 0, or for no records, still gets one record, at the
// index asked for: no database query goes unanswered.
func TestDatabaseRecordPastTheFirstIsAnswered(t *testing.T) {
	for _, tt := range []struct {
		name          string
		offset, count []byte
	}{
		{"offset 3", []byte{0, 0, 0, 3}, []byte{0, 0, 0, 1}},
		{"count 0", []byte{0, 0, 0, 0}, []byte{0, 0, 0, 0}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			hu := serve(t, playing(t))
			hu.send(hostReport(pkt(slices.Concat([]byte{0x04, 0x00, 0x1A, 0x05}, tt.offset, tt.count)...)))
			hu.expect(slices.Concat([]byte{0x04, 0x00, 0x1B}, tt.offset, []byte("Song\x00"))...)
		})
	}
}
