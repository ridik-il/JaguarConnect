package iap_test

import (
	"bytes"
	"context"
	"errors"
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

func (r *recorder) Calls() []string {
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
	ipodEnd, accEnd := net.Pipe()
	hu := &headUnit{t: t, conn: accEnd, rec: &recorder{st: st}, done: make(chan error, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { hu.done <- iap.Serve(ctx, ipodEnd, st, hu.rec) }()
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

// enterExtendedMode sends EnterRemoteUIMode and checks the pending ACK
// (300 ms) and the success ACK.
func (h *headUnit) enterExtendedMode() {
	h.t.Helper()
	h.send(report(pkt(0x00, 0x05)))
	h.expect(0x00, 0x02, 0x06, 0x05, 0x00, 0x00, 0x01, 0x2C)
	h.expect(0x00, 0x02, 0x00, 0x05)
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
	hu := serve(t, playing(t))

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
		{"current index", []byte{0x04, 0x00, 0x1E}, []byte{0x04, 0x00, 0x1F, 0, 0, 0, 0}},
		{"track count", []byte{0x04, 0x00, 0x35}, []byte{0x04, 0x00, 0x36, 0, 0, 0, 1}},
		{"track caps", []byte{0x04, 0x00, 0x0C, 0x00, 0, 0, 0, 0, 0, 0},
			[]byte{0x04, 0x00, 0x0D, 0x00, 0, 0, 0, 0, 0x00, 0x03, 0x0D, 0x40, 0, 0}},
		{"track genre not implemented", []byte{0x04, 0x00, 0x0C, 0x05, 0, 0, 0, 0, 0, 0}, []byte{0x04, 0x00, 0x01, 0x04, 0x00, 0x0C}},
		{"play control next", []byte{0x04, 0x00, 0x29, 0x03}, []byte{0x04, 0x00, 0x01, 0x00, 0x00, 0x29}},
		{"play control fast forward not implemented", []byte{0x04, 0x00, 0x29, 0x05}, []byte{0x04, 0x00, 0x01, 0x02, 0x00, 0x29}},
		{"notifications on", []byte{0x04, 0x00, 0x26, 0x01}, []byte{0x04, 0x00, 0x01, 0x00, 0x00, 0x26}},
		{"unknown extended command", []byte{0x04, 0x00, 0x7F}, []byte{0x04, 0x00, 0x01, 0x04, 0x00, 0x7F}},
		{"extended remote version", []byte{0x00, 0x0F, 0x04}, []byte{0x00, 0x10, 0x04, 0x01, 0x0C}},
		{"display remote not advertised", []byte{0x00, 0x0F, 0x03}, []byte{0x00, 0x02, 0x04, 0x0F}},
		{"no lingo options", []byte{0x00, 0x4B, 0x00}, []byte{0x00, 0x4C, 0x00, 0, 0, 0, 0, 0, 0, 0, 0}},
		{"display remote command refused", []byte{0x03, 0x01}, []byte{0x03, 0x00, 0x04, 0x01}},
	}
	hu := serve(t, playing(t))
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hu.t = t
			hu.send(report(pkt(tt.req...)))
			hu.expect(tt.want...)
		})
	}
}

func TestQueueIsEmptyWithoutPlayer(t *testing.T) {
	hu := serve(t, player.New())
	hu.send(report(pkt(0x04, 0x00, 0x1E)))
	hu.expect(0x04, 0x00, 0x1F, 0xFF, 0xFF, 0xFF, 0xFF)
	hu.send(report(pkt(0x04, 0x00, 0x35)))
	hu.expect(0x04, 0x00, 0x36, 0, 0, 0, 0)
}

func TestIndexAndCountFollowTrackChanges(t *testing.T) {
	st := playing(t)
	hu := serve(t, st)
	st.SetTrack(player.Track{Title: "Second"})
	st.SetTrack(player.Track{Title: "Third"})

	hu.send(report(pkt(0x04, 0x00, 0x1E)))
	hu.expect(0x04, 0x00, 0x1F, 0, 0, 0, 2)
	hu.send(report(pkt(0x04, 0x00, 0x35)))
	hu.expect(0x04, 0x00, 0x36, 0, 0, 0, 3)
	hu.send(report(pkt(0x04, 0x00, 0x20, 0, 0, 0, 2)))
	hu.expect(0x04, 0x00, 0x21, 'T', 'h', 'i', 'r', 'd', 0x00)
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
			hu.send(report(pkt(0x04, 0x00, 0x20, 0, 0, 0, 0)))
			frame := readFrame(t, hu)
			got := string(frame[5 : len(frame)-2]) // after 55 len 04 00 21, before NUL and checksum
			if got != tt.want {
				t.Fatalf("title = %q (%d bytes), want %q", got, len(got), tt.want)
			}
		})
	}
}

// readFrame reads reports until a frame is complete and returns it without
// padding. Link control bit 0x02 means more reports follow.
func readFrame(t *testing.T, hu *headUnit) []byte {
	t.Helper()
	var frame []byte
	for {
		r := hu.read()
		frame = append(frame, r[2:]...)
		if r[1]&0x02 == 0 {
			break
		}
	}
	n := int(frame[1])
	return frame[:n+3]
}

func TestPlayControlsReachPhone(t *testing.T) {
	st := playing(t)
	hu := serve(t, st)
	for _, c := range []byte{0x01, 0x01, 0x03, 0x04, 0x0A, 0x0B, 0x08, 0x09, 0x02} {
		hu.send(report(pkt(0x04, 0x00, 0x29, c)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
	}
	want := []string{"play", "pause", "next", "previous", "play", "pause", "next", "previous", "pause"}
	if got := hu.rec.Calls(); !slices.Equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

func TestFailedCommandIsNacked(t *testing.T) {
	hu := serve(t, playing(t))
	hu.rec.mu.Lock()
	hu.rec.fail = errors.New("no Bluetooth media player")
	hu.rec.mu.Unlock()
	hu.send(report(pkt(0x04, 0x00, 0x29, 0x03)))
	hu.expect(0x04, 0x00, 0x01, 0x02, 0x00, 0x29)
}

func TestSteeringWheelButtonsActOnPress(t *testing.T) {
	st := playing(t)
	hu := serve(t, st)
	// Simple Remote ContextButtonStatus (0x02 0x00) with a little-endian
	// button mask: 0x01 play/pause, 0x08 next, 0x10 previous; 0x00 release.
	for _, mask := range []byte{0x01, 0x01, 0x00, 0x08, 0x00, 0x10, 0x00, 0x01, 0x00} {
		hu.send(report(pkt(0x02, 0x00, mask)))
	}
	// Simple Remote has no response; a round trip makes sure all buttons
	// were handled.
	hu.send(report(pkt(0x04, 0x00, 0x1E)))
	hu.read()
	want := []string{"play", "next", "previous", "pause"}
	if got := hu.rec.Calls(); !slices.Equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

func TestFragmentedReportsAndSeveralPacketsPerFrame(t *testing.T) {
	hu := serve(t, playing(t))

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
	hu.send(report(append(pkt(0x04, 0x00, 0x1E), pkt(0x04, 0x00, 0x35)...)))
	hu.expect(0x04, 0x00, 0x1F, 0, 0, 0, 0)
	hu.expect(0x04, 0x00, 0x36, 0, 0, 0, 1)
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
			hu.send(report(pkt(0x04, 0x00, 0x1E)))
			hu.expect(0x04, 0x00, 0x1F, 0, 0, 0, 0)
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
		hu.send(report(pkt(0x04, 0x00, 0x26, 0x01)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)

		// Paused: nothing to report. Playing: position in ms (code 0x04),
		// at the next 500 ms tick.
		st.SetStatus(player.StatusPlaying)
		hu.expect(0x04, 0x00, 0x27, 0x04, 0x00, 0x00, 0x77, 0x24) // 30500 ms

		// New track: track index (code 0x01), then the position from 0.
		st.SetTrack(player.Track{Title: "Next", Duration: time.Minute})
		hu.expect(0x04, 0x00, 0x27, 0x01, 0x00, 0x00, 0x00, 0x01)
		hu.expect(0x04, 0x00, 0x27, 0x04, 0x00, 0x00, 0x01, 0xF4) // 500 ms

		// Stopped (code 0x00, no data).
		st.SetStatus(player.StatusStopped)
		hu.expect(0x04, 0x00, 0x27, 0x00)

		// Disabled: no more notifications; the next report is the answer
		// to GetCurrentPlayingTrackIndex.
		hu.send(report(pkt(0x04, 0x00, 0x26, 0x00)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)
		st.SetStatus(player.StatusPlaying)
		time.Sleep(2 * time.Second)
		hu.send(report(pkt(0x04, 0x00, 0x1E)))
		hu.expect(0x04, 0x00, 0x1F, 0, 0, 0, 1)
	})
}

func TestNoNotificationsOutsideExtendedMode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		st.SetStatus(player.StatusPlaying)
		hu := serve(t, st)
		hu.send(report(pkt(0x04, 0x00, 0x26, 0x01)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)
		time.Sleep(3 * time.Second)
		hu.send(report(pkt(0x04, 0x00, 0x1E)))
		hu.expect(0x04, 0x00, 0x1F, 0, 0, 0, 0)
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
	hu.send(report(pkt(0x04, 0x00, 0x26, 0x01)))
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
		hu.send(report(pkt(0x04, 0x00, 0x1E)))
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
			hu.send(report(pkt(tt.req...)))
			hu.expect(0x00, 0x02, 0x02, tt.req[1])
			if !logged(st, tt.event) {
				t.Fatalf("event %q not logged", tt.event)
			}
		})
	}
}
