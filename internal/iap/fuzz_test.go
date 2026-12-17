package iap

import (
	"bytes"
	"io"
	"log"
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
		st := player.New()
		s := &session{
			st:  st,
			ctl: nopController{},
			tr:  hid.NewTransport(nil, hid.NewReportWriter(io.Discard), hid.DefaultReportDefs),
		}
		s.handleFrame(frame)
		s.handleFrame(frame) // a second pass with whatever state the first left
	})
}

type nopController struct{}

func (nopController) Play() error     { return nil }
func (nopController) Pause() error    { return nil }
func (nopController) Next() error     { return nil }
func (nopController) Previous() error { return nil }
