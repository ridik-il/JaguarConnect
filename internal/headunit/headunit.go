// Package headunit is a generic iAP host simulator: the accessory side of
// the protocol, as a car head unit speaks it to an iPod. It is built from
// public protocol descriptions, not from a Jaguar capture. Nothing in it is
// verified Jaguar behaviour.
//
// It talks to the bridge only through iAP bytes, and its Display is decoded
// from the iPod's responses, so it shows what a real head unit would see.
package headunit

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/oandrew/ipod"
	"github.com/oandrew/ipod/hid"
	audio "github.com/oandrew/ipod/lingo-audio"
	dispremote "github.com/oandrew/ipod/lingo-dispremote"
	extremote "github.com/oandrew/ipod/lingo-extremote"
	general "github.com/oandrew/ipod/lingo-general"
	simpleremote "github.com/oandrew/ipod/lingo-simpleremote"

	"github.com/ridik-il/JaguarConnect/internal/player"
)

// Display is the head unit's view, decoded from iAP responses.
type Display struct {
	Title         string        `json:"title"`
	Artist        string        `json:"artist"`
	Album         string        `json:"album"`
	Position      time.Duration `json:"position"`
	Duration      time.Duration `json:"duration"`
	State         string        `json:"state"`
	Index         int32         `json:"index"`
	Count         uint32        `json:"count"`
	ExtendedMode  bool          `json:"extendedMode"`
	Notifications int           `json:"notifications"` // received so far
	SampleRate    uint32        `json:"sampleRate"`    // Hz, announced by the iPod; 0 before
}

// HeadUnit drives an iAP session from the accessory side.
type HeadUnit struct {
	// WithholdRates makes the head unit never offer its sample rates, as
	// the Jaguar did in the sessions where it signed late: it then has
	// only the iPod's announcement. Set it before Start and Run.
	WithholdRates bool

	st *player.State
	tr *hid.Transport

	wmu   sync.Mutex // serialises writes
	serde ipod.CommandSerde

	mu   sync.Mutex
	disp Display
}

// reportDefs are the reports of ipod-gadget's HID descriptor (gadget/ipod.h)
// seen from the host: it sends 5-9 and receives 1-4. hid.Encoder only picks
// "AccIn" definitions, so here that means "sent by the head unit".
var reportDefs = hid.ReportDefs{
	{ID: 0x05, Len: 8, Dir: hid.ReportDirAccIn},
	{ID: 0x06, Len: 10, Dir: hid.ReportDirAccIn},
	{ID: 0x07, Len: 14, Dir: hid.ReportDirAccIn},
	{ID: 0x08, Len: 20, Dir: hid.ReportDirAccIn},
	{ID: 0x09, Len: 63, Dir: hid.ReportDirAccIn},
	{ID: 0x01, Len: 12, Dir: hid.ReportDirAccOut},
	{ID: 0x02, Len: 14, Dir: hid.ReportDirAccOut},
	{ID: 0x03, Len: 20, Dir: hid.ReportDirAccOut},
	{ID: 0x04, Len: 63, Dir: hid.ReportDirAccOut},
}

// New returns a head unit talking over rw. Events go to st's log.
func New(rw io.ReadWriter, st *player.State) *HeadUnit {
	return &HeadUnit{
		st: st,
		tr: hid.NewTransport(hid.NewReportReader(rw), hid.NewReportWriter(rw), reportDefs),
	}
}

// Display returns the current decoded view.
func (h *HeadUnit) Display() Display {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.disp
}

func (h *HeadUnit) send(payload any) error {
	cmd, err := ipod.BuildCommand(payload)
	if err != nil {
		return err
	}
	return h.write(cmd)
}

func (h *HeadUnit) write(cmd *ipod.Command) error {
	h.wmu.Lock()
	defer h.wmu.Unlock()
	pkt, err := h.serde.MarshalCmd(cmd)
	if err != nil {
		return err
	}
	pw := ipod.NewPacketWriter()
	if err := pw.WritePacket(pkt); err != nil {
		return err
	}
	return h.tr.WriteFrame(pw.Bytes())
}

// carLingoes are the lingoes the 2014 Jaguar XF identified with in its
// first trace: General, Display Remote, Extended Interface, Digital Audio.
var carLingoes = []uint8{ipod.LingoGeneralID, ipod.LingoDisplayRemoteID, ipod.LingoExtRemoteID, ipod.LingoDigitalAudioID}

// Start identifies, enters extended mode, starts playback and enables play
// status and Display Remote event notifications, the usual start of an
// Extended Interface session. It asks to be authenticated at once, as every
// car in the captures posted to github.com/oandrew/ipod-gadget and the
// Jaguar do; Run answers what the iPod then asks. The Jaguar sent
// PlayCurrentSelection right after it entered extended mode and read a
// stopped iPod (car test 3).
func (h *HeadUnit) Start() error {
	var lingoes general.LingoMask
	for _, l := range carLingoes {
		lingoes |= 1 << l
	}
	for _, p := range []any{
		&general.IdentifyDeviceLingoes{Lingos: lingoes, Options: 0x02, DeviceID: 0x0200},
		&general.EnterRemoteUIMode{},
		&extremote.PlayCurrentSelection{SelectedTrackIndex: -1},
		&extremote.SetPlayStatusChangeNotificationShort{Enabled: true},
		// Track index and play status events.
		&dispremote.SetRemoteEventNotification{EventMask: 1<<0x01 | 1<<0x03},
	} {
		if err := h.send(p); err != nil {
			return err
		}
	}
	return h.Poll()
}

// Poll asks for the queue, play status and the current track's metadata,
// as head units do about once a second. A track index notification updates
// Index, so the next poll asks for the new track.
func (h *HeadUnit) Poll() error {
	i := h.Display().Index
	for _, p := range []any{
		&extremote.GetCurrentPlayingTrackIndex{},
		&extremote.GetNumPlayingTracks{},
		&extremote.GetPlayStatus{},
		&extremote.GetIndexedPlayingTrackTitle{TrackIndex: i},
		&extremote.GetIndexedPlayingTrackArtistName{TrackIndex: i},
		&extremote.GetIndexedPlayingTrackAlbumName{TrackIndex: i},
		&dispremote.GetPlayStatus{},
	} {
		if err := h.send(p); err != nil {
			return err
		}
	}
	return nil
}

func (h *HeadUnit) control(c extremote.PlayControlCmd, name string) error {
	h.st.Logf("headunit", "Extended Remote PlayControl %s (%#02x)", name, byte(c))
	return h.send(&extremote.PlayControl{Cmd: c})
}

// Play, Pause, Next and Previous send Extended Remote PlayControl. Which
// lingo the car uses for its buttons is unknown; Press covers Simple Remote.
func (h *HeadUnit) Play() error     { return h.control(extremote.PlayControlPlay, "play") }
func (h *HeadUnit) Pause() error    { return h.control(extremote.PlayControlPause, "pause") }
func (h *HeadUnit) Next() error     { return h.control(extremote.PlayControlNextTrack, "next") }
func (h *HeadUnit) Previous() error { return h.control(extremote.PlayControlPrevTrack, "previous") }

// Button is a Simple Remote context button.
type Button string

// Buttons a steering wheel is likely to have.
const (
	ButtonPlayPause Button = "play-pause"
	ButtonNext      Button = "next"
	ButtonPrevious  Button = "previous"
)

// ErrUnknownButton is returned by Press for a button it does not know.
var ErrUnknownButton = errors.New("unknown button")

var buttonBits = map[Button]simpleremote.ContextButtonBit{
	ButtonPlayPause: simpleremote.ContextButtonPlayPause,
	ButtonNext:      simpleremote.ContextButtonNextTrack,
	ButtonPrevious:  simpleremote.ContextButtonPreviousTrack,
}

// Press sends a Simple Remote ContextButtonStatus press and release.
func (h *HeadUnit) Press(b Button) error {
	bit, ok := buttonBits[b]
	if !ok {
		return ErrUnknownButton
	}
	h.st.Logf("headunit", "Simple Remote button %s", b)
	if err := h.send(&simpleremote.ContextButtonStatus{State: simpleremote.ContextButtonMask(bit)}); err != nil {
		return err
	}
	return h.send(&simpleremote.ContextButtonStatus{})
}

// simCertificate and simSignature stand in for what an authentication
// coprocessor returns. They are not Apple data, and no iPod would accept
// them; the bridge does not check either.
var (
	simCertificate = []byte("simulated certificate")
	simSignature   = []byte("simulated signature")
)

// simRates are the sample rates the head unit offers.
var simRates = &audio.RetAccSampleRateCaps{SampleRates: []uint32{32000, 44100, 48000}}

// answer replies to the iPod's authentication and sample rate requests.
func (h *HeadUnit) answer(cmd *ipod.Command) error {
	switch m := cmd.Payload.(type) {
	case *general.GetDevAuthenticationInfo: // version 2.0, section 0 of 0
		return h.write(&ipod.Command{
			ID:      ipod.NewLingoCmdID(ipod.LingoGeneralID, 0x15),
			Payload: append([]byte{2, 0, 0, 0}, simCertificate...),
		})
	case *general.GetDevAuthenticationSignatureV2:
		// The Jaguar asked the version of each of its lingoes, in order,
		// and offered its sample rates unasked, before it signed.
		for _, l := range carLingoes {
			if err := h.send(&general.RequestLingoProtocolVersion{Lingo: l}); err != nil {
				return err
			}
		}
		if !h.WithholdRates {
			if err := h.send(simRates); err != nil {
				return err
			}
		}
		return h.write(&ipod.Command{
			ID:      ipod.NewLingoCmdID(ipod.LingoGeneralID, 0x18),
			Payload: simSignature,
		})
	case *audio.GetAccSampleRateCaps:
		if h.WithholdRates {
			return nil
		}
		return h.send(simRates)
	case *audio.TrackNewAudioAttributes:
		h.st.Logf("headunit", "iPod announced %d Hz", m.SampleRate)
		return h.send(&audio.AccAck{Status: audio.ACKStatusSuccess, CmdID: 0x04})
	}
	return nil
}

// Run reads the iPod's responses, updates the display and answers the
// iPod's own requests until reading fails.
func (h *HeadUnit) Run(ctx context.Context) error {
	// Answers go out on their own goroutine: a write here could deadlock
	// with the iPod's, since only this loop reads. The iPod has at most one
	// request open, so the buffer never fills.
	requests := make(chan *ipod.Command, 8)
	var wg sync.WaitGroup
	wg.Go(func() {
		for cmd := range requests {
			if err := h.answer(cmd); err != nil && ctx.Err() == nil {
				h.st.Logf("headunit", "answer %v: %v", cmd.ID, err)
			}
		}
	})
	defer wg.Wait()
	defer close(requests)

	var in ipod.CommandSerde
	for ctx.Err() == nil {
		frame, err := h.tr.ReadFrame()
		if err != nil {
			return err
		}
		pr := ipod.NewPacketReader(frame)
		for {
			pkt, err := pr.ReadPacket()
			if err != nil {
				break
			}
			if bytes.HasPrefix(pkt, []byte{ipod.LingoExtRemoteID, 0x00, 0x27}) {
				h.notification(pkt[3:])
				continue
			}
			if bytes.HasPrefix(pkt, []byte{ipod.LingoDisplayRemoteID, 0x09}) {
				h.remoteEvent(pkt[2:])
				continue
			}
			if cmd, err := in.UnmarshalCmd(pkt); err == nil {
				h.update(cmd)
				switch cmd.Payload.(type) {
				case *general.GetDevAuthenticationInfo, *general.GetDevAuthenticationSignatureV2,
					*audio.GetAccSampleRateCaps, *audio.TrackNewAudioAttributes:
					requests <- cmd
				}
			}
		}
	}
	return ctx.Err()
}

// notification handles PlayStatusChangeNotification: code, then data. It
// must not write: Run is the only reader, so writing here could deadlock.
func (h *HeadUnit) notification(data []byte) {
	if len(data) == 0 {
		return
	}
	h.mu.Lock()
	h.disp.Notifications++
	switch {
	case data[0] == 0x00:
		h.disp.State = "stopped"
	case data[0] == 0x01 && len(data) >= 5:
		h.disp.Index = int32(binary.BigEndian.Uint32(data[1:]))
	case data[0] == 0x04 && len(data) >= 5:
		h.disp.Position = time.Duration(binary.BigEndian.Uint32(data[1:])) * time.Millisecond
	}
	h.mu.Unlock()
}

// remoteEvent handles a Display Remote RemoteEventNotification: event, then
// data. Like notification, it must not write.
func (h *HeadUnit) remoteEvent(data []byte) {
	if len(data) == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.disp.Notifications++
	if data[0] == 0x01 && len(data) >= 5 { // track index
		h.disp.Index = int32(binary.BigEndian.Uint32(data[1:]))
	}
}

func cstring(b []byte) string { return string(bytes.TrimRight(b, "\x00")) }

func (h *HeadUnit) update(cmd *ipod.Command) {
	h.mu.Lock()
	defer h.mu.Unlock()
	d := &h.disp
	switch m := cmd.Payload.(type) {
	case *extremote.ReturnPlayStatus:
		d.Duration = time.Duration(m.TrackLength) * time.Millisecond
		d.Position = time.Duration(m.TrackPosition) * time.Millisecond
		d.State = map[extremote.PlayerState]string{
			extremote.PlayerStateStopped: "stopped", extremote.PlayerStatePlaying: "playing",
			extremote.PlayerStatePaused: "paused", extremote.PlayerStateError: "error",
		}[m.State]
	case *extremote.ReturnIndexedPlayingTrackTitle:
		d.Title = cstring(m.Title)
	case *extremote.ReturnIndexedPlayingTrackArtistName:
		d.Artist = cstring(m.ArtistName)
	case *extremote.ReturnIndexedPlayingTrackAlbumName:
		d.Album = cstring(m.AlbumName)
	case *extremote.ReturnCurrentPlayingTrackIndex:
		d.Index = m.TrackIndex
	case *extremote.ReturnNumPlayingTracks:
		d.Count = m.NumTracks
	case *audio.TrackNewAudioAttributes:
		d.SampleRate = m.SampleRate
	case *general.ReturnLingoProtocolVersion:
		h.st.Logf("headunit", "iPod lingo %#02x version %d.%d", m.Lingo, m.Major, m.Minor)
	case *general.ACK:
		if m.CmdID == 0x05 && m.Status == general.ACKStatusSuccess {
			d.ExtendedMode = true
		}
	}
}
