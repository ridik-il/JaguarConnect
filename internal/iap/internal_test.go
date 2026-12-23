// Tests in package iap: fuzzing and properties that need the unexported
// session and trace writer.
package iap

import (
	"bytes"
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/oandrew/ipod"
	"github.com/oandrew/ipod/hid"
	"github.com/sirupsen/logrus"

	"github.com/ridik-il/JaguarConnect/internal/player"
)

func FuzzSplitPackets(f *testing.F) {
	f.Add([]byte{0x55, 0x03, 0x04, 0x00, 0x1C, 0xDD, 0x00, 0x00})
	f.Add([]byte{0x55, 0xFF, 0x04})
	f.Add([]byte{0x55, 0x00, 0x01, 0x00, 0x04})
	f.Fuzz(func(t *testing.T, frame []byte) {
		pkts, _ := splitPackets(frame)
		for _, p := range pkts {
			if len(p) == 0 || !bytes.Contains(frame, p) {
				t.Fatalf("packet % X not taken from frame % X", p, frame)
			}
		}
	})
}

// FuzzHandleFrame feeds arbitrary frames through decoding and dispatch.
// It must not panic, whatever the head unit sends.
func FuzzHandleFrame(f *testing.F) {
	for _, p := range [][]byte{
		{0x04, 0x00, 0x1C}, {0x00, 0x05}, {0x00, 0x38}, {0x00, 0x64, 0x30},
		{0x02, 0x00, 0x01}, {0x04, 0x00, 0x29, 0x03}, {0x00, 0x13, 0, 0, 0, 0x1D, 0, 0, 0, 0, 0, 0, 0, 0x02},
	} {
		var w ipod.PacketWriter
		w.WritePacket(p)
		f.Add(w.Bytes())
	}
	log.SetOutput(io.Discard)
	logrus.SetOutput(io.Discard)
	f.Fuzz(func(t *testing.T, frame []byte) {
		w := &authGuard{t: t}
		s := testSession(w)
		s.handleFrame(frame)
		s.handleFrame(frame) // a second pass with whatever state the first left
	})
}

// TestNoPathSendsIPodAuthenticationData sends every General lingo command
// with zero, short and challenge-sized payloads, in and out of extended
// mode, and checks that no reply carries iPod certificate or signature data.
func TestNoPathSendsIPodAuthenticationData(t *testing.T) {
	log.SetOutput(io.Discard)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	w := &authGuard{t: t}
	s := testSession(w)
	for _, data := range [][]byte{nil, {0x01}, make([]byte, 21)} {
		for cmd := range 0x100 {
			p := ipod.NewPacketWriter()
			_ = p.WritePacket(append([]byte{0x00, byte(cmd)}, data...))
			s.handleFrame(p.Bytes())
		}
	}
	if w.reports == 0 {
		t.Fatal("no replies seen; the guard checked nothing")
	}
}

func testSession(w io.Writer) *session {
	return &session{ // no phone queue: phone commands are dropped
		st:  player.New(),
		ctl: nopController{},
		tr:  hid.NewTransport(nil, hid.NewReportWriter(w), reportDefs),
	}
}

// authGuard fails the test if a report carries General lingo
// RetiPodAuthenticationInfo (0x1B) or RetiPodAuthenticationSignature (0x1E).
type authGuard struct {
	t       *testing.T
	reports int
}

func (g *authGuard) Write(r []byte) (int, error) {
	g.reports++
	pkts, _ := splitPackets(r[2:]) // skip report ID and link control
	for _, p := range pkts {
		if len(p) >= 2 && p[0] == 0x00 && (p[1] == 0x1B || p[1] == 0x1E) {
			g.t.Fatalf("sent iPod authentication data: % X", p)
		}
	}
	return len(r), nil
}

type nopController struct{}

func (nopController) Play() error     { return nil }
func (nopController) Pause() error    { return nil }
func (nopController) Next() error     { return nil }
func (nopController) Previous() error { return nil }

func TestTraceFileStopsAtCap(t *testing.T) {
	dir := t.TempDir()
	tf := &traceFile{dir: dir, st: player.New(), left: maxTraceBytes}
	chunk := make([]byte, 1<<20)
	for range 17 {
		if n, err := tf.Write(chunk); n != len(chunk) || err != nil {
			t.Fatalf("Write = %d, %v; the session must not see trace errors", n, err)
		}
	}
	tf.Close()
	names, _ := filepath.Glob(filepath.Join(dir, "iap-*.trace"))
	if len(names) != 1 {
		t.Fatalf("trace files %v, want one", names)
	}
	if fi, err := os.Stat(names[0]); err != nil || fi.Size() != maxTraceBytes {
		t.Fatalf("trace = %v, %v; want %d bytes", fi, err, maxTraceBytes)
	}
}

// A trace write does not wait for the card, and the data still reach it.
// The session writes under its lock, so a stalled card held up every
// answer: in the home car rehearsal (2026-12-23) a report reached the car,
// then the Pi sent nothing, not even its 500 ms notifications, for up to
// 2 s. Here the card is a pipe that nobody reads.
func TestTraceWriteDoesNotWaitForTheCard(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	tf := &traceFile{dir: t.TempDir(), st: player.New(), left: maxTraceBytes, f: w}
	done := make(chan struct{})
	go func() {
		defer close(done)
		chunk := make([]byte, 4096)
		for range 64 { // 256 KiB: more than a pipe holds
			_, _ = tf.Write(chunk)
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Write waited for the trace file")
	}
	got := make(chan int64)
	go func() {
		n, _ := io.Copy(io.Discard, r)
		got <- n
	}()
	tf.Close() // closes w
	if n := <-got; n != 64*4096 {
		t.Fatalf("the card got %d bytes, want %d", n, 64*4096)
	}
}
