// Tests in package iap: fuzzing and properties that need the unexported
// session and trace writer.
package iap

import (
	"bytes"
	"io"
	"log"
	"os"
	"testing"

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
	done := make(chan struct{})
	close(done) // phone commands are dropped
	return &session{
		st:   player.New(),
		ctl:  nopController{},
		tr:   hid.NewTransport(nil, hid.NewReportWriter(w), reportDefs),
		done: done,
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
	tf := &traceFile{dir: t.TempDir(), st: player.New(), left: maxTraceBytes}
	defer tf.Close()
	chunk := make([]byte, 1<<20)
	for range 17 {
		if n, err := tf.Write(chunk); n != len(chunk) || err != nil {
			t.Fatalf("Write = %d, %v; the session must not see trace errors", n, err)
		}
	}
	if fi, err := tf.f.Stat(); err != nil || fi.Size() != maxTraceBytes {
		t.Fatalf("trace = %v, %v; want %d bytes", fi, err, maxTraceBytes)
	}
}
