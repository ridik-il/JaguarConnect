// Package iap answers a head unit's iPod Accessory Protocol requests from
// the shared player state. github.com/oandrew/ipod supplies the HID
// transport, command encoding and message types; this package supplies the
// packet splitter, the Extended Remote and Simple Remote handlers, play
// status notifications and the device loop.
package iap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/oandrew/ipod"
	"github.com/oandrew/ipod/hid"
	audio "github.com/oandrew/ipod/lingo-audio"
	dispremote "github.com/oandrew/ipod/lingo-dispremote"
	extremote "github.com/oandrew/ipod/lingo-extremote"
	general "github.com/oandrew/ipod/lingo-general"
	simpleremote "github.com/oandrew/ipod/lingo-simpleremote"

	"github.com/ridik-il/JaguarConnect/internal/player"
)

// Controller sends playback commands to the phone.
type Controller interface {
	Play() error
	Pause() error
	Next() error
	Previous() error
}

// maxText is the longest string sent to the head unit, in bytes before the
// NUL terminator. [assumed: the Jaguar display limit is unknown; 127 bytes is
// more than a car display shows.]
const maxText = 127

// notifyInterval matches the "approximately every 500 milliseconds" for
// track position notifications in Rockbox apps/iap/iap-lingo4.c.
var notifyInterval = 500 * time.Millisecond

// ACK status for a command or lingo the iPod does not support, as Rockbox
// answers (IAP_ACK_BAD_PARAM).
const ackBadParam = 0x04

// SetPlayStatusChangeNotification mask bits (Rockbox apps/iap/iap-core.c).
const (
	notifyBitBasic      = 1 << 0 // playback stopped
	notifyBitTrackIndex = 1 << 2
	notifyBitPosition   = 1 << 3
	// The one-byte form "enable all" turns on these (Rockbox also sets the
	// chapter bit; chapters are not implemented here).
	notifyAll = notifyBitBasic | notifyBitTrackIndex | notifyBitPosition
)

// PlayStatusChangeNotification codes (Rockbox apps/iap/iap-lingo4.c).
const (
	notifyStopped    = 0x00
	notifyTrackIndex = 0x01
	notifyPositionMs = 0x04
)

var playStatusNotificationID = ipod.NewLingoCmdID(ipod.LingoExtRemoteID, 0x0027)

// playStatusValue is PlayStatusChangeNotification with a 32-bit value.
// oandrew/ipod only defines the one-byte form.
type playStatusValue struct {
	Code  byte
	Value uint32
}

type session struct {
	st  *player.State
	ctl Controller

	mu      sync.Mutex // serialises all writes and guards everything below
	serde   ipod.CommandSerde
	tr      *hid.Transport
	dev     device
	buttons simpleremote.ContextButtonMask
	active  bool // a well-formed command has arrived

	notifyMask uint32
	lastIndex  uint32
	lastPos    uint32
	lastStatus player.Status
}

// readErr remembers the device's read error, so Serve can tell a dead
// device from a malformed report.
type readErr struct {
	r   io.Reader
	err error
}

func (r *readErr) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if err != nil {
		r.err = err
	}
	return n, err
}

// Serve runs one iAP session on rw, an open /dev/iap0 or a test pipe. It
// returns the read error that ends the session. Malformed input is logged
// and dropped.
func Serve(ctx context.Context, rw io.ReadWriter, st *player.State, ctl Controller) error {
	in := &readErr{r: rw}
	s := &session{
		st:  st,
		ctl: ctl,
		tr:  hid.NewTransport(hid.NewReportReader(in), hid.NewReportWriter(rw), hid.DefaultReportDefs),
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { s.notifyLoop(ctx) })
	defer func() {
		cancel()
		wg.Wait()
		st.UpdateLink(func(l *player.Link) { l.IAPActive = false })
	}()

	for {
		frame, err := s.tr.ReadFrame()
		if in.err != nil {
			return in.err
		}
		if err != nil {
			st.Logf("iap", "dropping malformed report: %v", err)
			continue
		}
		s.handleFrame(frame)
	}
}

func (s *session) handleFrame(frame []byte) {
	pkts, err := splitPackets(frame)
	if err != nil {
		s.st.Logf("iap", "dropping malformed packet: %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, pkt := range pkts {
		cmd, err := s.decode(pkt)
		if err != nil {
			s.reject(pkt, cmd, err)
			continue
		}
		if !s.active {
			s.active = true
			s.st.UpdateLink(func(l *player.Link) { l.IAPActive = true })
			s.st.Logf("iap", "iAP communication established")
		}
		var out ipod.CmdBuffer
		s.dispatch(&out, cmd)
		for _, c := range out.Commands {
			s.write(c)
		}
	}
}

// reject handles a packet that did not decode. Unknown commands get the
// "bad parameter" ACK of their lingo where the lingo has one.
func (s *session) reject(pkt []byte, cmd *ipod.Command, err error) {
	s.st.Logf("iap", "dropping command % X: %v", pkt, err)
	if cmd == nil {
		return
	}
	if _, unknown := cmd.Payload.(ipod.UnknownPayload); !unknown {
		return
	}
	var out ipod.CmdBuffer
	switch cmd.ID.LingoID() {
	case ipod.LingoGeneralID:
		ipod.Respond(cmd, &out, &general.ACK{Status: ackBadParam, CmdID: uint8(cmd.ID.CmdID())})
	case ipod.LingoExtRemoteID:
		ipod.Respond(cmd, &out, &extremote.ACK{Status: ackBadParam, CmdID: cmd.ID.CmdID()})
	}
	for _, c := range out.Commands {
		s.write(c)
	}
}

// splitPackets returns the iAP packet payloads in a frame. It replaces
// ipod.PacketReader, which panics when a length byte points past the frame.
// Bytes before a start byte (HID padding) are skipped. Packet layout:
// 0x55, length (1 byte, or 0x00 + 2 bytes), payload, checksum.
func splitPackets(frame []byte) ([][]byte, error) {
	var pkts [][]byte
	for {
		i := bytes.IndexByte(frame, ipod.PacketStartByte)
		if i < 0 {
			return pkts, nil
		}
		frame = frame[i+1:]
		if len(frame) < 1 {
			return pkts, errors.New("truncated header")
		}
		off, n := 1, int(frame[0])
		if frame[0] == 0x00 {
			if len(frame) < 3 {
				return pkts, errors.New("truncated header")
			}
			off, n = 3, int(frame[1])<<8|int(frame[2])
		}
		end := off + n + 1
		if n == 0 || len(frame) < end {
			return pkts, fmt.Errorf("length %d exceeds frame", n)
		}
		if ipod.Checksum(frame[:end]) != 0 {
			return pkts, errors.New("bad checksum")
		}
		pkts = append(pkts, frame[off:off+n])
		frame = frame[end:]
	}
}

// decode unmarshals a packet. Some oandrew/ipod payload decoders panic on
// short input; the panic becomes an error here.
func (s *session) decode(pkt []byte) (cmd *ipod.Command, err error) {
	defer func() {
		if r := recover(); r != nil {
			cmd, err = nil, fmt.Errorf("decoder panic: %v", r)
		}
	}()
	return s.serde.UnmarshalCmd(pkt)
}

// write encodes and sends one command. Callers hold s.mu.
func (s *session) write(cmd *ipod.Command) {
	pkt, err := s.serde.MarshalCmd(cmd)
	if err != nil {
		s.st.Logf("iap", "encode %v: %v", cmd.ID, err)
		return
	}
	pw := ipod.NewPacketWriter()
	if err := pw.WritePacket(pkt); err != nil {
		s.st.Logf("iap", "encode %v: %v", cmd.ID, err)
		return
	}
	if err := s.tr.WriteFrame(pw.Bytes()); err != nil {
		s.st.Logf("iap", "write %v: %v", cmd.ID, err)
	}
}

func (s *session) dispatch(out ipod.CommandWriter, cmd *ipod.Command) {
	switch cmd.ID.LingoID() {
	case ipod.LingoGeneralID:
		s.general(out, cmd)
	case ipod.LingoSimpleRemoteID:
		s.simpleRemote(cmd)
	case ipod.LingoExtRemoteID:
		s.extRemote(out, cmd)
	case ipod.LingoDigitalAudioID:
		s.upstream(audio.HandleAudio(cmd, out, nil))
	case ipod.LingoDisplayRemoteID:
		s.st.Logf("iap", "Display Remote %v not implemented", cmd.ID)
		ipod.Respond(cmd, out, &dispremote.ACK{Status: ackBadParam, CmdID: uint8(cmd.ID.CmdID())})
	default:
		s.st.Logf("iap", "lingo %#02x not implemented (%v)", cmd.ID.LingoID(), cmd.ID)
	}
}

func (s *session) general(out ipod.CommandWriter, cmd *ipod.Command) {
	switch msg := cmd.Payload.(type) {
	case *general.RequestLingoProtocolVersion:
		if _, ok := lingoVersions[msg.Lingo]; !ok {
			ipod.Respond(cmd, out, &general.ACK{Status: ackBadParam, CmdID: uint8(cmd.ID.CmdID())})
			return
		}
	case *general.GetiPodOptionsForLingo:
		if _, ok := lingoVersions[msg.LingoID]; !ok {
			ipod.Respond(cmd, out, &general.ACK{Status: ackBadParam, CmdID: uint8(cmd.ID.CmdID())})
			return
		}
	case *general.IdentifyDeviceLingoes:
		s.st.Logf("iap", "head unit identified (lingoes %#x)", msg.Lingos)
	case *general.StartIDPS:
		s.st.Logf("iap", "head unit started IDPS")
	case *general.EnterRemoteUIMode:
		s.st.Logf("iap", "head unit entered extended mode")
	case *general.ExitRemoteUIMode:
		s.notifyMask = 0
		s.st.Logf("iap", "head unit left extended mode")
	case *general.GetiPodAuthenticationInfo:
		s.refuseIPodAuth(out, cmd, authIPodCertificate)
		return
	case *general.GetiPodAuthenticationSignature:
		s.refuseIPodAuth(out, cmd, authIPodSignature)
		return
	case *general.RetDevAuthenticationInfo:
		// Same trigger as the upstream client. This only sends the Digital
		// Audio sample rate request; it says nothing about PCM flowing.
		if msg.Major < 2 || msg.CertCurrentSection >= msg.CertMaxSection {
			audio.Start(out)
		}
	}
	s.upstream(general.HandleGeneral(cmd, out, &s.dev))
}

func (s *session) simpleRemote(cmd *ipod.Command) {
	msg, ok := cmd.Payload.(*simpleremote.ContextButtonStatus)
	if !ok {
		s.st.Logf("iap", "Simple Remote %v ignored", cmd.ID)
		return
	}
	// Act on the press, not on hold repeats or the release.
	pressed := msg.State &^ s.buttons
	s.buttons = msg.State
	is := func(b simpleremote.ContextButtonBit) bool { return pressed&simpleremote.ContextButtonMask(b) != 0 }
	switch {
	case is(simpleremote.ContextButtonPlayPause):
		s.control("button play/pause", s.toggle)
	case is(simpleremote.ContextButtonPlayResume):
		s.control("button play", s.ctl.Play)
	case is(simpleremote.ContextButtonPause):
		s.control("button pause", s.ctl.Pause)
	case is(simpleremote.ContextButtonNextTrack):
		s.control("button next", s.ctl.Next)
	case is(simpleremote.ContextButtonPreviousTrack):
		s.control("button previous", s.ctl.Previous)
	}
}

// Authentication event names: "auth <stage> <direction>: <result>".
//
// iPod authentication: the head unit asks the iPod for an Apple-signed
// certificate and a signature. We have neither and answer ACK "command
// failed", as Rockbox apps/iap/iap-lingo0.c does (0x1A, 0x1D).
const (
	authIPodCertificate = "ipod-certificate requested-by-host"
	authIPodSignature   = "ipod-signature requested-by-host"
)

func (s *session) refuseIPodAuth(out ipod.CommandWriter, cmd *ipod.Command, stage string) {
	s.st.Logf("iap", "auth %s: unsupported (ACK 0x02)", stage)
	ipod.Respond(cmd, out, &general.ACK{Status: general.ACKStatusFailed, CmdID: uint8(cmd.ID.CmdID())})
}

// upstream logs an error from an oandrew/ipod handler.
func (s *session) upstream(err error) {
	if err != nil {
		s.st.Logf("iap", "upstream handler: %v", err)
	}
}

func (s *session) toggle() error {
	if s.st.Snapshot().Status == player.StatusPlaying {
		return s.ctl.Pause()
	}
	return s.ctl.Play()
}

// control runs a phone command and logs it; it reports whether it worked.
func (s *session) control(what string, f func() error) bool {
	if err := f(); err != nil {
		s.st.Logf("iap", "%s: %v", what, err)
		return false
	}
	s.st.Logf("iap", "%s", what)
	return true
}

// queue returns the play-queue view reported to the head unit: the current
// track index and the number of tracks. With no track the index is -1 and
// the count 0, as an iPod reports when nothing is playing. Otherwise the
// queue is every track seen so far and the current one is the last.
func queue(snap player.Snapshot) (index int32, count uint32) {
	if !snap.PlayerConnected || snap.Index == 0 {
		return -1, 0
	}
	return int32(snap.Index - 1), snap.Index
}

func (s *session) extRemote(out ipod.CommandWriter, req *ipod.Command) {
	snap := s.st.Snapshot()
	index, count := queue(snap)
	ack := func(status extremote.ACKStatus) {
		ipod.Respond(req, out, &extremote.ACK{Status: status, CmdID: req.ID.CmdID()})
	}
	switch msg := req.Payload.(type) {
	case *extremote.GetPlayStatus:
		ipod.Respond(req, out, &extremote.ReturnPlayStatus{
			TrackLength:   ms(snap.Track.Duration),
			TrackPosition: ms(snap.Position),
			State:         playerState(snap.Status),
		})
	case *extremote.GetCurrentPlayingTrackIndex:
		ipod.Respond(req, out, &extremote.ReturnCurrentPlayingTrackIndex{TrackIndex: index})
	case *extremote.GetNumPlayingTracks:
		ipod.Respond(req, out, &extremote.ReturnNumPlayingTracks{NumTracks: count})
	// Title, artist and album answer with the current track whatever index
	// is asked for: the phone only exposes the current track.
	case *extremote.GetIndexedPlayingTrackTitle:
		ipod.Respond(req, out, &extremote.ReturnIndexedPlayingTrackTitle{Title: text(snap.Track.Title)})
	case *extremote.GetIndexedPlayingTrackArtistName:
		ipod.Respond(req, out, &extremote.ReturnIndexedPlayingTrackArtistName{ArtistName: text(snap.Track.Artist)})
	case *extremote.GetIndexedPlayingTrackAlbumName:
		ipod.Respond(req, out, &extremote.ReturnIndexedPlayingTrackAlbumName{AlbumName: text(snap.Track.Album)})
	case *extremote.GetIndexedPlayingTrackInfo:
		if msg.InfoType != extremote.TrackInfoCaps {
			ack(ackBadParam)
			return
		}
		ipod.Respond(req, out, &extremote.ReturnIndexedPlayingTrackInfo{
			InfoType: msg.InfoType,
			Info:     &extremote.TrackCaps{TrackLength: ms(snap.Track.Duration)},
		})
	case *extremote.PlayControl:
		if s.playControl(msg.Cmd) {
			ack(extremote.ACKStatusSuccess)
		} else {
			ack(extremote.ACKStatusFailed)
		}
	case *extremote.SetPlayStatusChangeNotification:
		s.setNotify(msg.EventMask, snap)
		ack(extremote.ACKStatusSuccess)
	case *extremote.SetPlayStatusChangeNotificationShort:
		var mask uint32
		if msg.Enabled {
			mask = notifyAll
		}
		s.setNotify(mask, snap)
		ack(extremote.ACKStatusSuccess)
	default:
		// Library placeholder answers (database browsing, shuffle, repeat,
		// artwork, ...). Listed in ARCHITECTURE.md.
		s.upstream(extremote.HandleExtRemote(req, out, nil))
	}
}

func (s *session) playControl(cmd extremote.PlayControlCmd) bool {
	switch cmd {
	case extremote.PlayControlToggle:
		return s.control("play/pause", s.toggle)
	case extremote.PlayControlPlay:
		return s.control("play", s.ctl.Play)
	case extremote.PlayControlPause, extremote.PlayControlStop:
		return s.control("pause", s.ctl.Pause)
	case extremote.PlayControlNextTrack, extremote.PlayControlNext:
		return s.control("next", s.ctl.Next)
	case extremote.PlayControlPrevTrack, extremote.PlayControlPrev:
		return s.control("previous", s.ctl.Previous)
	default:
		s.st.Logf("iap", "play control %#02x not implemented", byte(cmd))
		return false
	}
}

// setNotify applies a notification mask. As in Rockbox, only changes from
// now on are reported, and the position is reported once.
func (s *session) setNotify(mask uint32, snap player.Snapshot) {
	s.notifyMask = mask
	s.lastIndex = snap.Index
	s.lastPos = ^uint32(0)
	s.lastStatus = snap.Status
	s.st.Logf("iap", "play status notifications mask %#x", mask)
}

func (s *session) notifyLoop(ctx context.Context) {
	t := time.NewTicker(notifyInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.sendNotifications()
		}
	}
}

// sendNotifications pushes play status changes in extended mode, like
// Rockbox's iap_periodic.
func (s *session) sendNotifications() {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := s.st.Snapshot()
	if s.notifyMask == 0 || s.dev.uiMode != general.UIModeExtended {
		return
	}
	if l := snap.Link; l.UDCState != "" && !l.Configured {
		// The host is gone; a new host must enable notifications again.
		s.notifyMask = 0
		return
	}
	send := func(payload any) {
		s.write(&ipod.Command{ID: playStatusNotificationID, Transaction: ipod.TrxNext(), Payload: payload})
	}
	if s.notifyMask&notifyBitBasic != 0 && snap.Status == player.StatusStopped && s.lastStatus != player.StatusStopped {
		send(&extremote.PlayStatusChangeNotification{Status: notifyStopped})
	}
	s.lastStatus = snap.Status
	if s.notifyMask&notifyBitTrackIndex != 0 && snap.Index != s.lastIndex {
		if index, _ := queue(snap); index >= 0 {
			send(&playStatusValue{Code: notifyTrackIndex, Value: uint32(index)})
		}
	}
	s.lastIndex = snap.Index
	if pos := ms(snap.Position); s.notifyMask&notifyBitPosition != 0 && pos != s.lastPos && snap.Status == player.StatusPlaying {
		send(&playStatusValue{Code: notifyPositionMs, Value: pos})
		s.lastPos = pos
	}
}

func ms(d time.Duration) uint32 { return uint32(d.Milliseconds()) }

func playerState(st player.Status) extremote.PlayerState {
	switch st {
	case player.StatusPlaying:
		return extremote.PlayerStatePlaying
	case player.StatusPaused:
		return extremote.PlayerStatePaused
	case player.StatusError:
		return extremote.PlayerStateError
	default:
		return extremote.PlayerStateStopped
	}
}

// text encodes s as a NUL-terminated iAP string of at most maxText bytes,
// cut on a UTF-8 rune boundary. A grapheme cluster (an emoji with
// modifiers) can still be cut between its code points.
func text(s string) []byte {
	if len(s) > maxText {
		cut := maxText
		for !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	return ipod.StringToBytes(s)
}
