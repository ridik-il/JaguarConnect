// Package iap answers a head unit's iPod Accessory Protocol requests from
// the shared player state. github.com/oandrew/ipod supplies the HID
// transport, command encoding and message types; this package supplies the
// packet splitter, the Extended Remote, Display Remote and Simple Remote
// handlers, notifications and the device loop.
package iap

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/binary"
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

// SetPlayStatusChangeNotification mask bits (Rockbox apps/iap/iap-core.c;
// libiap src/iap/spec/lingoes/extended-interface/play-status-change-notification.h
// for the extended status, which Rockbox lacks).
const (
	notifyBitBasic      = 1 << 0 // playback stopped
	notifyBitExtended   = 1 << 1 // playing, paused, stopped
	notifyBitTrackIndex = 1 << 2
	notifyBitPosition   = 1 << 3
	// The one-byte form "enable all" turns on these (Rockbox also sets the
	// chapter bit; chapters are not implemented here).
	notifyAll = notifyBitBasic | notifyBitTrackIndex | notifyBitPosition
)

// PlayStatusChangeNotification codes, same sources.
const (
	notifyStopped        = 0x00
	notifyTrackIndex     = 0x01
	notifyPositionMs     = 0x04
	notifyExtendedStatus = 0x06
)

var playStatusNotificationID = ipod.NewLingoCmdID(ipod.LingoExtRemoteID, 0x0027)

// playStatusValue is PlayStatusChangeNotification with a 32-bit value.
// oandrew/ipod only defines the one-byte form.
type playStatusValue struct {
	Code  byte
	Value uint32
}

// playStatusExtended is PlayStatusChangeNotification code 0x06.
type playStatusExtended struct {
	Code, State byte
}

// reportDefs are the reports of ipod-gadget's HID descriptor (gadget/ipod.h,
// ipod_hid_report): 1-4 are Input (iPod to head unit), 5-9 Output. It
// replaces hid.DefaultReportDefs, which marks all of them as Input, so that
// frames over 62 bytes (long titles) go out as report 9, which no host
// accepts on the IN endpoint.
var reportDefs = hid.ReportDefs{
	{ID: 0x01, Len: 12, Dir: hid.ReportDirAccIn},
	{ID: 0x02, Len: 14, Dir: hid.ReportDirAccIn},
	{ID: 0x03, Len: 20, Dir: hid.ReportDirAccIn},
	{ID: 0x04, Len: 63, Dir: hid.ReportDirAccIn},
	{ID: 0x05, Len: 8, Dir: hid.ReportDirAccOut},
	{ID: 0x06, Len: 10, Dir: hid.ReportDirAccOut},
	{ID: 0x07, Len: 14, Dir: hid.ReportDirAccOut},
	{ID: 0x08, Len: 20, Dir: hid.ReportDirAccOut},
	{ID: 0x09, Len: 63, Dir: hid.ReportDirAccOut},
}

type session struct {
	st  *player.State
	ctl Controller

	mu    sync.Mutex // serialises all writes and guards everything below
	serde ipod.CommandSerde
	tr    *hid.Transport

	// Since the host connected:
	lastReport time.Time // zero before the first HID report
	active     bool      // a well-formed command has arrived

	// onRates hears whether the head unit offered its sample rates
	// within ratesWait of the Digital Audio protocol version reply: true
	// when RetAccSampleRateCaps arrives, false when the wait ends first.
	onRates func(offered bool)
	// onHostGone hears that the USB host has gone (checkHost).
	onHostGone func()
	// phone carries commands for the phone to phoneLoop, in order.
	phone chan phoneCmd

	hostState
}

// hostState is what one head unit has set up since it identified. The
// zero value is an iPod in standard mode that has just been plugged in.
// /dev/iap0 reports no EOF on a USB disconnect, so one session can see
// several head units come and go.
type hostState struct {
	dev     device
	buttons simpleremote.ContextButtonMask

	lastAuth     authStep
	pastAuth     bool      // lingo setup or a non-General command has arrived
	offeredRates bool      // RetAccSampleRateCaps has arrived
	ratesDue     time.Time // end of the wait for it; zero when none runs
	// rateTimer sends the next TrackNewAudioAttributes; nil when no
	// announcement runs (announceRate).
	rateTimer *time.Timer
	rateSends int // TrackNewAudioAttributes sent by the running announcement

	notifyMask uint32
	lastIndex  uint32
	lastPos    uint32
	lastStatus player.Status

	remote          remoteEvents
	selectionLogged bool
	// started is set by the head unit's first play command; see
	// startPlayback.
	started bool
	// pendingPlay is a play command that waits for the phone; see play.
	pendingPlay bool
	// wantPlay is set by the head unit's play commands and cleared by its
	// pauses; playAt is when it was set. See playShown.
	wantPlay bool
	playAt   time.Time
	toggleAt time.Time // when the last play/pause toggle acted

	// repeat and shuffle are the modes the head unit set; nothing else
	// uses them.
	repeat  extremote.RepeatMode
	shuffle extremote.ShuffleMode

	// toggled is the play state the head unit was shown after a toggle,
	// until the phone reports it too or toggleHold passes; "" when none.
	toggled   player.Status
	toggledAt time.Time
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
	return serve(ctx, rw, st, ctl, func(bool) {}, func() {})
}

// serve is Serve with the session's onRates and onHostGone.
func serve(ctx context.Context, rw io.ReadWriter, st *player.State, ctl Controller, onRates func(offered bool), onHostGone func()) error {
	in := &readErr{r: rw}
	s := &session{
		st:         st,
		ctl:        ctl,
		tr:         hid.NewTransport(hid.NewReportReader(in), hid.NewReportWriter(rw), reportDefs),
		onRates:    onRates,
		onHostGone: onHostGone,
	}
	ctx, cancel := context.WithCancel(ctx)
	s.phone = make(chan phoneCmd, 16)
	var wg sync.WaitGroup
	wg.Go(func() { s.notifyLoop(ctx) })
	// Not waited for: it ends after the phone command it is running, which
	// can take the 5 s D-Bus timeout, and the device is opened again
	// meanwhile.
	go s.phoneLoop(ctx)
	defer func() {
		cancel()
		wg.Wait()
		s.mu.Lock()
		s.stopRate()
		s.mu.Unlock()
		s.dropQueued() // nothing queues any more
		st.UpdateLink(func(l *player.Link) { l.HIDActive, l.IAPActive = false, false })
		st.NewHeadUnitSession()
	}()

	for {
		frame, err := s.tr.ReadFrame()
		if in.err != nil {
			return in.err
		}
		s.reportReceived()
		if err != nil {
			st.Logf("iap", "dropping malformed report: %v", err)
			continue
		}
		s.handleFrame(frame)
	}
}

// reset forgets what the head unit has set up. Callers hold s.mu.
func (s *session) reset() {
	s.hostState = hostState{} // a running announcement's timer finds it gone
	s.st.NewHeadUnitSession()
}

func (s *session) reportReceived() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastReport.IsZero() {
		s.st.UpdateLink(func(l *player.Link) { l.HIDActive = true })
		s.st.Logf("iap", "first HID report from the host")
	}
	s.lastReport = time.Now()
}

func (s *session) handleFrame(frame []byte) {
	pkts, err := splitPackets(frame)
	if err != nil {
		s.st.Logf("iap", "dropping malformed packet: %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, pkt := range pkts {
		s.handlePacket(pkt)
	}
}

// handlePacket answers one packet. A panic drops the packet: the head unit
// gets no answer, the session goes on. Some oandrew/ipod payload decoders
// panic on short input. Callers hold s.mu.
func (s *session) handlePacket(pkt []byte) {
	defer func() {
		if r := recover(); r != nil {
			s.st.Logf("iap", "dropping command % X: panic: %v", pkt, r)
		}
	}()
	cmd, err := s.serde.UnmarshalCmd(pkt)
	if err != nil {
		s.reject(pkt, cmd, err)
		return
	}
	if !s.active {
		s.active = true
		s.st.UpdateLink(func(l *player.Link) { l.IAPActive = true })
		s.st.Logf("iap", "iAP communication established")
	}
	var out ipod.CmdBuffer
	s.dispatch(&out, cmd, pkt)
	s.writeAll(out)
}

// reject handles a packet that did not decode. Unknown commands get the
// "bad parameter" ACK of their lingo where the lingo has one.
func (s *session) reject(pkt []byte, cmd *ipod.Command, err error) {
	if cmd != nil && cmd.ID == ipod.NewLingoCmdID(ipod.LingoGeneralID, 0x28) {
		// RetAccessoryInfo, the answer to afterCertificate's question,
		// which oandrew/ipod cannot decode. It needs no reply.
		s.st.Logf("iap", "head unit sent RetAccessoryInfo % X", pkt)
		return
	}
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
		if cmd.ID.CmdID() == iap2DetectCmd {
			// FF 55 02 00 EE 10, sent by iAP2 hosts until echoed, decodes as
			// General command 0xEE. Anything but the echo means "no iAP2".
			s.st.Logf("iap", "protocol iap2-detect requested-by-host: unsupported (ACK 0x04)")
		}
		ipod.Respond(cmd, &out, &general.ACK{Status: ackBadParam, CmdID: uint8(cmd.ID.CmdID())})
	case ipod.LingoExtRemoteID:
		ipod.Respond(cmd, &out, &extremote.ACK{Status: ackBadParam, CmdID: cmd.ID.CmdID()})
	case ipod.LingoDisplayRemoteID:
		ipod.Respond(cmd, &out, &dispremote.ACK{Status: ackBadParam, CmdID: uint8(cmd.ID.CmdID())})
	default:
		// Rockbox (iap-core.c) drops packets for lingoes it does not handle.
		s.st.Logf("iap", "protocol lingo %#02x cmd %#02x: unsupported (no reply)", cmd.ID.LingoID(), cmd.ID.CmdID())
	}
	s.writeAll(out)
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

// write encodes and sends one command. Callers hold s.mu.
func (s *session) write(cmd *ipod.Command) {
	if sig, ok := cmd.Payload.(*general.GetDevAuthenticationSignatureV2); ok {
		// The retry counter starts at 1 (Rockbox apps/iap/iap-core.c, libiap
		// src/iap/iap.c). Upstream sends 0, which a 2015 Mini did not answer
		// (github.com/oandrew/ipod-gadget issue 36).
		sig.Counter = 1
		// A fresh challenge, as a real iPod sends (Rockbox iap-core.c,
		// AUST_CERTDONE); upstream sends 20 zero bytes. The signature is not
		// checked.
		_, _ = rand.Read(sig.Challenge[:]) // never fails (crypto/rand)
	}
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

func (s *session) writeAll(out ipod.CmdBuffer) {
	for _, c := range out.Commands {
		s.write(c)
	}
}

func (s *session) dispatch(out ipod.CommandWriter, cmd *ipod.Command, pkt []byte) {
	if cmd.ID.LingoID() != ipod.LingoGeneralID {
		s.pastAuth = true
	}
	switch cmd.ID.LingoID() {
	case ipod.LingoGeneralID:
		s.general(out, cmd)
	case ipod.LingoSimpleRemoteID:
		s.simpleRemote(cmd)
	case ipod.LingoExtRemoteID:
		s.extRemote(out, cmd)
	case ipod.LingoDigitalAudioID:
		s.digitalAudio(out, cmd)
	case ipod.LingoDisplayRemoteID:
		s.dispRemote(out, cmd, pkt)
	default:
		s.st.Logf("iap", "protocol lingo %#02x cmd %#02x: unsupported (no reply)", cmd.ID.LingoID(), cmd.ID.CmdID())
	}
}

func (s *session) general(out ipod.CommandWriter, cmd *ipod.Command) {
	switch msg := cmd.Payload.(type) {
	case *general.RequestLingoProtocolVersion:
		s.pastAuth = true
		if _, ok := lingoVersions[msg.Lingo]; !ok {
			ipod.Respond(cmd, out, &general.ACK{Status: ackBadParam, CmdID: uint8(cmd.ID.CmdID())})
			return
		}
		if msg.Lingo == ipod.LingoDigitalAudioID && !s.offeredRates && s.ratesDue.IsZero() {
			s.ratesDue = time.Now().Add(ratesWait)
		}
	case *general.GetiPodOptionsForLingo:
		s.pastAuth = true
		if _, ok := lingoVersions[msg.LingoID]; !ok {
			ipod.Respond(cmd, out, &general.ACK{Status: ackBadParam, CmdID: uint8(cmd.ID.CmdID())})
			return
		}
	case *general.IdentifyDeviceLingoes:
		s.reset()
		s.st.Logf("iap", "head unit identified (lingoes %#x)", msg.Lingos)
		if msg.DeviceID != 0 { // upstream then sends GetDevAuthenticationInfo
			s.auth(authAccessoryCertificate, dirAccessory, "requested")
		} else if msg.Lingos&(1<<ipod.LingoDigitalAudioID) != 0 {
			// No authentication to wait for. [assumed: no capture shows a
			// head unit that lists the lingo and declines authentication]
			s.announceRate()
		}
	case *general.StartIDPS:
		s.reset()
		s.st.Logf("iap", "head unit started IDPS")
	case *general.EnterRemoteUIMode:
		s.pastAuth = true
		s.st.Logf("iap", "head unit entered extended mode")
	case *general.SetUIMode: // upstream acknowledges it without doing it
		s.pastAuth = true
		s.dev.SetUIMode(msg.UIMode)
		s.st.Logf("iap", "head unit set UI mode %d", msg.UIMode)
	case *general.ExitRemoteUIMode:
		s.notifyMask = 0
		s.st.Logf("iap", "head unit left extended mode")
	case *general.GetiPodAuthenticationInfo:
		s.refuseIPodAuth(out, cmd, authIPodCertificate)
		return
	case *general.GetiPodAuthenticationSignature:
		s.refuseIPodAuth(out, cmd, authIPodSignature)
		return
	case *general.AckiPodAuthenticationInfo: // no reply, as in Rockbox
		s.authStatus(authIPodCertificate, msg.Status)
		return
	case *general.AckiPodAuthenticationStatus: // no reply, as in Rockbox
		s.authStatus(authIPodStatus, msg.Status)
		return
	case *general.EndIDPS:
		if msg.AccEndIDPSStatus == general.AccEndIDPSStatusContinue { // upstream then sends GetDevAuthenticationInfo
			s.auth(authAccessoryCertificate, dirAccessory, "requested")
		}
	case *general.RetDevAuthenticationInfo:
		s.auth(authAccessoryCertificate, dirAccessory, "received section %d/%d, version %d.%d",
			msg.CertCurrentSection, msg.CertMaxSection, msg.Major, msg.Minor)
		switch {
		case msg.Major < 2: // upstream asks for no signature
			s.announceRate()
		case msg.CertCurrentSection >= msg.CertMaxSection:
			s.afterCertificate(out, cmd)
			return
		}
	case *general.RetDevAuthenticationSignature:
		s.auth(authAccessorySignature, dirAccessory, "received")
		s.auth(authAccessoryStatus, dirAccessory, "sent passed (not verified)")
		// The Jaguar acknowledges the rate only after it has signed, 56-57 s
		// after the challenge, long after the 40 sends (car test 4): a fresh
		// announcement, unless it was answered.
		if !s.rateAnswered() {
			s.stopRate()
			s.announceRate()
		}
	}
	s.upstream(general.HandleGeneral(cmd, out, &s.dev))
}

// afterCertificate answers the last section of the head unit's certificate
// as a real iPad answered a head unit that identifies as the Jaguar does
// (lingoes 0x419, device ID 0x200; senyeah/ipod-bridge PLAN.md, phase 6):
// AckDevAuthenticationInfo, GetAccSampleRateCaps, GetAccessoryInfo for the
// capabilities and the challenge, then the rate. oandrew/ipod sends only the
// first and the fourth. The certificate is not checked.
func (s *session) afterCertificate(out ipod.CommandWriter, cmd *ipod.Command) {
	ipod.Respond(cmd, out, &general.AckDevAuthenticationInfo{Status: general.DevAuthInfoStatusSupported})
	ipod.Send(out, &audio.GetAccSampleRateCaps{})
	ipod.Send(out, &general.GetAccessoryInfo{InfoType: 0})
	ipod.Respond(cmd, out, &general.GetDevAuthenticationSignatureV2{}) // see write
	s.auth(authAccessorySignature, dirAccessory, "requested")
	s.announceRate()
}

// sampleRate is the only rate the iPodUSB card takes.
const sampleRate = 44100

// The rate goes out rateFirst after the challenge, then every rateEvery
// until the head unit's AccAck, rateTries times at most: what the iPad sent
// (senyeah/ipod-bridge bridge/pod.go, sendAttributes). After the AccAck it is
// not sent again: that head unit acknowledged only the first in each
// connection, and repeats may disturb its audio (PLAN.md, phase 10).
const (
	rateFirst = 20 * time.Millisecond
	rateEvery = 500 * time.Millisecond
	rateTries = 40
)

// announceRate starts sending TrackNewAudioAttributes, unless an
// announcement runs or the head unit has answered one. Callers hold s.mu.
func (s *session) announceRate() {
	if s.rateTimer != nil || s.rateAnswered() {
		return
	}
	s.setDigitalAudio(player.DigitalAudioRequested, "announcing %d Hz", sampleRate)
	s.rateSends = 0
	s.sendRateAfter(rateFirst)
}

// sendRateAfter schedules sendRate. Callers hold s.mu.
func (s *session) sendRateAfter(d time.Duration) {
	var t *time.Timer
	t = time.AfterFunc(d, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.rateTimer == t { // not stopped meanwhile
			s.sendRate()
		}
	})
	s.rateTimer = t
}

// sendRate sends TrackNewAudioAttributes, 44100 Hz, and schedules the next.
// Callers hold s.mu.
func (s *session) sendRate() {
	if s.rateSends == rateTries {
		s.st.Logf("iap", "digital audio: no ACK for %d Hz after %d announcements", sampleRate, rateTries)
		s.rateTimer = nil
		return
	}
	s.rateSends++
	var out ipod.CmdBuffer
	ipod.Send(&out, &audio.TrackNewAudioAttributes{SampleRate: sampleRate})
	s.writeAll(out)
	s.sendRateAfter(rateEvery)
}

// stopRate ends the running announcement, if any. Callers hold s.mu.
func (s *session) stopRate() {
	if s.rateTimer != nil {
		s.rateTimer.Stop()
		s.rateTimer = nil
	}
}

// rateAnswered reports whether the head unit acknowledged or refused the
// rate since it identified.
func (s *session) rateAnswered() bool {
	da := s.st.Snapshot().HeadUnit.DigitalAudio
	return da == player.DigitalAudioAccepted || da == player.DigitalAudioRefused
}

// ratesWait is how long after the reply to RequestLingoProtocolVersion for
// the Digital Audio lingo the head unit may take to offer its sample rates
// unasked. The 2014 Jaguar XF took 22-29 ms when it took the digital audio
// path and never offered them when it did not (car tests 3 and 4).
const ratesWait = 2 * time.Second

// checkRates ends the wait for the head unit's sample rates; see ratesWait.
func (s *session) checkRates() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ratesDue.IsZero() || time.Now().Before(s.ratesDue) {
		return
	}
	s.ratesDue = time.Time{}
	s.st.Logf("iap", "digital audio: no sample rates offered within %v of the protocol version reply", ratesWait)
	s.onRates(false)
}

func (s *session) setDigitalAudio(state player.DigitalAudio, format string, args ...any) {
	s.st.UpdateHeadUnit(func(h *player.HeadUnit) { h.DigitalAudio = state })
	s.st.Logf("iap", "digital audio: "+format, args...)
}

func (s *session) digitalAudio(out ipod.CommandWriter, cmd *ipod.Command) {
	switch msg := cmd.Payload.(type) {
	case *audio.RetAccSampleRateCaps:
		if !s.offeredRates {
			s.offeredRates, s.ratesDue = true, time.Time{}
			s.onRates(true)
		}
		s.st.Logf("iap", "digital audio: head unit offers %d Hz", msg.SampleRates)
		s.announceRate()
	case *audio.AccAck:
		if msg.CmdID != 0x04 { // not TrackNewAudioAttributes
			if msg.Status != audio.ACKStatusSuccess {
				s.st.Logf("iap", "digital audio: status 0x%02X for command 0x%02X", uint8(msg.Status), msg.CmdID)
			}
			return
		}
		if s.rateAnswered() {
			return // the first answer counts
		}
		s.stopRate()
		if msg.Status != audio.ACKStatusSuccess {
			s.setDigitalAudio(player.DigitalAudioRefused, "refused by the head unit (status 0x%02X)", uint8(msg.Status))
			return
		}
		s.setDigitalAudio(player.DigitalAudioAccepted, "head unit acknowledged %d Hz", sampleRate)
	}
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
		s.playPause("button play/pause")
		s.startPlayback("button play/pause")
	case is(simpleremote.ContextButtonPlayResume):
		s.play("button play")
		s.startPlayback("button play")
	case is(simpleremote.ContextButtonPause):
		s.pause("button pause")
	case is(simpleremote.ContextButtonNextTrack):
		s.control("button next", s.ctl.Next)
	case is(simpleremote.ContextButtonPreviousTrack):
		s.control("button previous", s.ctl.Previous)
	}
}

// Authentication log lines: "auth <stage> <direction>: <result>", with the
// stage and direction names of docs/research/authentication.md.
//
// iPod authentication (requested-by-host): the head unit asks the iPod for
// an Apple-signed certificate and a signature. We have neither and answer
// ACK "command failed", as Rockbox apps/iap/iap-lingo0.c does (0x1A, 0x1D).
// The head unit's status replies (0x1C, 0x1F) get no reply, as in Rockbox.
//
// Accessory authentication (accessory-to-ipod): the iPod checks the head
// unit. oandrew/ipod asks for the certificate and signature and answers
// "passed" without checking them; there is no Apple root certificate to
// check against.
const (
	dirHost      = "requested-by-host"
	dirAccessory = "accessory-to-ipod"

	authIPodCertificate      = "ipod-certificate"
	authIPodSignature        = "ipod-signature"
	authIPodStatus           = "ipod-status"
	authAccessoryCertificate = "accessory-certificate"
	authAccessorySignature   = "accessory-signature"
	authAccessoryStatus      = "accessory-status"
)

// iap2DetectCmd is the General command ID that the iAP2 detect sequence
// FF 55 02 00 EE 10 decodes to.
const iap2DetectCmd = 0xEE

// authStep is the last authentication step of a session, kept to tell a
// disconnect after it from a rejection.
type authStep struct {
	name, result string
	at           time.Time
	stallLogged  bool
}

// stallAfter is how long a session may stay at an authentication step
// before it counts as stalled [assumed: 10 s; tune after the car test].
const stallAfter = 10 * time.Second

// hostGoneAfter is how long no report may have arrived before the UDC state
// can mean that the host has gone. usblink polls that state once a second,
// so it can be older than the last report.
const hostGoneAfter = 2 * time.Second

// auth logs an authentication step. Callers hold s.mu.
func (s *session) auth(stage, dir, format string, args ...any) {
	result := fmt.Sprintf(format, args...)
	s.st.Logf("iap", "auth %s %s: %s", stage, dir, result)
	s.lastAuth = authStep{name: stage + " " + dir, result: result, at: time.Now()}
}

// authStatus logs the head unit's verdict on an iPod authentication step.
// Only 0x00 is documented as OK.
func (s *session) authStatus(stage string, status byte) {
	if status != 0 {
		s.auth(stage, dirHost, "rejected (status 0x%02X)", status)
		return
	}
	s.auth(stage, dirHost, "accepted (status 0x00)")
}

func (s *session) refuseIPodAuth(out ipod.CommandWriter, cmd *ipod.Command, stage string) {
	s.auth(stage, dirHost, "unsupported (ACK 0x02)")
	ipod.Respond(cmd, out, &general.ACK{Status: general.ACKStatusFailed, CmdID: uint8(cmd.ID.CmdID())})
}

// checkHost ends the head unit's session when the USB host has gone: the
// next one starts from scratch. It also logs, once, a session that has
// stayed at an authentication step for stallAfter without moving on to
// lingo setup or other lingoes.
func (s *session) checkHost() {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.st.Snapshot().Link
	a := &s.lastAuth
	// A suspended device keeps its configuration, and the host resumes where
	// it left off. In the other states (not attached, attached, powered,
	// default, addressed) it has none, so the HID function is off.
	gone := l.UDCState != "" && l.UDCState != "configured" && l.UDCState != "suspended"
	if gone && !s.lastReport.IsZero() && time.Since(s.lastReport) > hostGoneAfter {
		if a.name != "" {
			// Not to be mistaken for a rejection.
			s.st.Logf("iap", "auth %s: host disconnected %v after %s",
				a.name, time.Since(a.at).Round(100*time.Millisecond), a.result)
		}
		s.st.Logf("iap", "head unit disconnected (UDC state %q)", l.UDCState)
		s.st.UpdateLink(func(l *player.Link) { l.HIDActive, l.IAPActive = false, false })
		s.lastReport, s.active = time.Time{}, false
		s.reset()
		s.onHostGone()
		return
	}
	if a.name != "" && !s.pastAuth && !a.stallLogged && time.Since(a.at) >= stallAfter {
		s.st.Logf("iap", "stall after %s for %v", a.name, stallAfter)
		a.stallLogged = true
	}
}

// upstream logs an error from an oandrew/ipod handler.
func (s *session) upstream(err error) {
	if err != nil {
		s.st.Logf("iap", "upstream handler: %v", err)
	}
}

// toggleHold is how long a toggled play state is shown while the phone has
// not reported it. [assumed: 3 s; BlueZ reported the Jaguar's pause 0.7 s
// after the command (car test 3).]
const toggleHold = 3 * time.Second

// toggle flips the play state the head unit sees and returns the phone
// command for the flipped state, as an iPod toggles its own player (Rockbox
// iap-lingo4.c, 0x0029). Acting on the phone's report instead failed: BlueZ
// lags, and four toggles from the Jaguar in 0.6 s all paused the phone.
// Callers hold s.mu.
func (s *session) toggle() func() error {
	want, cmd := player.StatusPlaying, s.ctl.Play
	if st, _ := s.reported(s.st.Snapshot()); st == player.StatusPlaying {
		want, cmd = player.StatusPaused, s.ctl.Pause
	}
	s.toggled, s.toggledAt = want, time.Now()
	s.wantPlaying(want == player.StatusPlaying)
	return cmd
}

// play and pause send an explicit command. The head unit then sees the
// phone's own report again, not a toggled state. Callers hold s.mu.
// play tells the phone to play. Without a media player it remembers the
// command and reports success; playPending sends it once the player is
// there. Until then the head unit is shown playing, as an iPod plays the
// moment it accepts the command (reported). In the one car session whose
// audio endpoint was read, the Jaguar sent PlayCurrentSelection at 17.8 s;
// the phone connected at 170 s (car test 3). In car test 5 it sent six
// rounds of it in 7 s while it was told "stopped"; the player appeared at
// 32 s.
func (s *session) play(what string) {
	s.toggled = ""
	s.wantPlaying(true)
	if !s.st.Snapshot().PlayerConnected {
		s.pendingPlay = true
		s.st.Logf("iap", "%s: no media player yet, playing when it connects", what)
		return
	}
	s.control(what, s.ctl.Play)
}

// playPending sends a play that waited for the phone's media player. The
// head unit is still shown playing until the phone reports it, for up to
// toggleHold, as after a toggle.
func (s *session) playPending() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.pendingPlay || !s.st.Snapshot().PlayerConnected {
		return
	}
	s.pendingPlay = false
	s.toggled, s.toggledAt = player.StatusPlaying, time.Now()
	s.control("play (waited for the media player)", s.ctl.Play)
}

// toggleGap is the shortest time between two play/pause toggles that act.
const toggleGap = time.Second

// playPause handles the head unit's play/pause toggle. While the iPod
// shows "stopped" (startPlayback), or the phone has no media player, it
// means play. A toggle within toggleGap of the start of playback or of the
// last toggle, acted on or not, is ignored: after PlayCurrentSelection the
// 2014 Jaguar XF sent seven toggles about 0.19 s apart (car test 3).
func (s *session) playPause(what string) {
	since := time.Since(s.toggleAt)
	s.toggleAt = time.Now()
	if since < toggleGap {
		s.st.Logf("iap", "%s ignored: %v after the last one", what, since.Round(time.Millisecond))
		return
	}
	if !s.started || !s.st.Snapshot().PlayerConnected {
		s.play(what)
		return
	}
	s.control(what, s.toggle())
}

func (s *session) pause(what string) {
	s.toggled, s.pendingPlay = "", false
	s.wantPlaying(false)
	s.control(what, s.ctl.Pause)
}

// wantPlaying records whether the head unit last asked for play.
func (s *session) wantPlaying(on bool) {
	if on && !s.wantPlay {
		s.playAt = time.Now()
	}
	s.wantPlay = on
}

// playShown reports whether the head unit is shown its own play instead of
// the phone's state, and the position then: after playback started, while
// the play waits for the phone, or while the head unit wants play and the
// phone has sent no track data. The position runs from the play and starts
// over after the track's length (shownTrack). An iPod plays the moment it
// accepts the command; BlueZ can have a player that does not play, or
// report the play late.
func (s *session) playShown(snap player.Snapshot) (time.Duration, bool) {
	noData := snap.Track.Title == "" && snap.Track.Artist == "" && snap.Track.Album == ""
	if shown := s.pendingPlay || s.wantPlay && noData; !s.started || !shown {
		return 0, false
	}
	return time.Since(s.playAt) % shownTrack(snap.Track).Duration, true
}

// reported is the play state and position the Extended Remote reports:
// stopped at 0 until playback starts (startPlayback); playing while
// playShown; then shownStatus and the phone's position. snap is the
// phone's, without placeholders.
func (s *session) reported(snap player.Snapshot) (player.Status, time.Duration) {
	if !s.started {
		return player.StatusStopped, 0
	}
	if pos, ok := s.playShown(snap); ok {
		return player.StatusPlaying, pos
	}
	return s.shownStatus(snap.Status), snap.Position
}

// shownStatus is the play state reported to the head unit: the phone's, or
// the one a toggle set until the phone reports it. Callers hold s.mu.
func (s *session) shownStatus(phone player.Status) player.Status {
	if s.toggled == "" || phone == s.toggled || time.Since(s.toggledAt) >= toggleHold {
		s.toggled = ""
		return phone
	}
	return s.toggled
}

// control queues a phone command for phoneLoop. The head unit is answered
// with success at once, as by an iPod, whose own player does not fail: a
// BlueZ call can take up to its 5 s D-Bus timeout, and meanwhile the head
// unit's other commands are answered. Callers hold s.mu.
func (s *session) control(what string, f func() error) {
	select {
	case s.phone <- phoneCmd{what, f}:
	default:
		s.st.Logf("iap", "%s dropped: the phone has %d commands waiting", what, cap(s.phone))
	}
}

// dropQueued logs and drops the phone commands still queued. phoneLoop may
// take some meanwhile; it drops them too once the session has ended.
func (s *session) dropQueued() {
	for {
		select {
		case c := <-s.phone:
			s.st.Logf("iap", "%s dropped: the session ended", c.what)
		default:
			return
		}
	}
}

// phoneCmd is a phone command and its name for the log.
type phoneCmd struct {
	what string
	f    func() error
}

// phoneLoop runs the queued phone commands one after the other until the
// session ends; serve logs those left. A panic in one is logged and drops
// it.
func (s *session) phoneLoop(ctx context.Context) {
	run := func(c phoneCmd) {
		defer func() {
			if r := recover(); r != nil {
				s.st.Logf("iap", "%s: panic: %v", c.what, r)
			}
		}()
		s.logControl(c.what, c.f())
	}
	for {
		select {
		case <-ctx.Done():
			return
		case c := <-s.phone:
			if ctx.Err() != nil {
				s.st.Logf("iap", "%s dropped: the session ended", c.what)
				continue
			}
			run(c)
		}
	}
}

// logControl records the outcome of a phone command.
func (s *session) logControl(what string, err error) {
	s.st.UpdateHeadUnit(func(h *player.HeadUnit) {
		if err != nil {
			h.ControlsFailed++
		} else {
			h.ControlsOK++
		}
		h.LastControl, h.LastControlOK = what, err == nil
	})
	if err != nil {
		s.st.Logf("iap", "%s: %v", what, err)
		return
	}
	s.st.Logf("iap", "%s", what)
}

func (s *session) textRequest() {
	s.st.UpdateHeadUnit(func(h *player.HeadUnit) { h.TextRequests++ })
}

// queue returns the play-queue view reported over the Display Remote: the
// current track index and the number of tracks. With no track the index is
// -1 and the count 0, as an iPod reports when nothing is playing. Otherwise
// the queue is every track seen so far and the current one is the last. The
// Extended Remote reports a list of trackCount tracks instead (extRemote).
func queue(snap player.Snapshot) (index int32, count uint32) {
	if !snap.PlayerConnected || snap.Index == 0 {
		return -1, 0
	}
	return int32(snap.Index - 1), snap.Index
}

// The Extended Remote reports a list of trackCount tracks. The current one
// moves to the next index with each new track of the phone, from
// firstTrackIndex, and wraps at the end: without a new index the head unit
// keeps the old titles, and in the middle of a large list the index stays
// away from the end, where a Panasonic head unit that identifies as the
// Jaguar does wraps its "next" to 0 at a count it read earlier
// (senyeah/ipod-bridge bridge/pod.go, virtualCount, syncPhone). Every index
// answers for the current track.
const (
	trackCount      = 1000
	firstTrackIndex = 500
)

// trackIndex is the current track's index in the Extended Remote list:
// firstTrackIndex for the placeholder track before the phone's first one,
// which is the next, so that the head unit reads the titles again.
func trackIndex(snap player.Snapshot) uint32 {
	return (firstTrackIndex + snap.Index) % trackCount
}

func (s *session) extRemote(out ipod.CommandWriter, req *ipod.Command) {
	snap := s.st.Snapshot()
	tr := shownTrack(snap.Track) // what the head unit is told of
	ack := func(status extremote.ACKStatus) {
		ipod.Respond(req, out, &extremote.ACK{Status: status, CmdID: req.ID.CmdID()})
	}
	switch msg := req.Payload.(type) {
	case *extremote.GetPlayStatus:
		if !s.started {
			ipod.Respond(req, out, &extremote.ReturnPlayStatus{State: extremote.PlayerStateStopped})
			return
		}
		status, pos := s.reported(snap)
		ipod.Respond(req, out, &extremote.ReturnPlayStatus{
			TrackLength:   ms(tr.Duration),
			TrackPosition: ms(pos),
			State:         playerState(status),
		})
	case *extremote.GetCurrentPlayingTrackIndex:
		ipod.Respond(req, out, &extremote.ReturnCurrentPlayingTrackIndex{TrackIndex: int32(trackIndex(snap))})
	case *extremote.GetNumPlayingTracks:
		ipod.Respond(req, out, &extremote.ReturnNumPlayingTracks{NumTracks: trackCount})
	case *extremote.GetIndexedPlayingTrackTitle:
		s.textRequest()
		ipod.Respond(req, out, &extremote.ReturnIndexedPlayingTrackTitle{Title: text(tr.Title)})
	case *extremote.GetIndexedPlayingTrackArtistName:
		s.textRequest()
		ipod.Respond(req, out, &extremote.ReturnIndexedPlayingTrackArtistName{ArtistName: text(tr.Artist)})
	case *extremote.GetIndexedPlayingTrackAlbumName:
		s.textRequest()
		ipod.Respond(req, out, &extremote.ReturnIndexedPlayingTrackAlbumName{AlbumName: text(tr.Album)})
	case *extremote.GetIndexedPlayingTrackInfo:
		switch {
		case msg.InfoType == extremote.TrackInfoCaps:
			ipod.Respond(req, out, &extremote.ReturnIndexedPlayingTrackInfo{
				InfoType: msg.InfoType,
				Info:     &extremote.TrackCaps{TrackLength: ms(tr.Duration)},
			})
		case msg.InfoType == extremote.TrackInfoGenre:
			ipod.Respond(req, out, &extremote.ReturnIndexedPlayingTrackInfo{
				InfoType: msg.InfoType,
				Info:     text(placeholderName),
			})
		case msg.InfoType == extremote.TrackInfoReleaseDate: // all zero: unknown
			ipod.Respond(req, out, &extremote.ReturnIndexedPlayingTrackInfo{
				InfoType: msg.InfoType,
				Info:     &extremote.TrackReleaseDate{},
			})
		case msg.InfoType <= extremote.TrackInfoArtworkCount: // empty text, no artwork
			s.upstream(extremote.HandleExtRemote(req, out, nil))
		default:
			ack(ackBadParam)
		}
	case *extremote.PlayControl:
		if s.playControl(msg.Cmd) {
			ack(extremote.ACKStatusSuccess)
		} else {
			ack(extremote.ACKStatusFailed)
		}
		switch msg.Cmd {
		case extremote.PlayControlToggle:
			s.startPlayback("0x29 toggle")
		case extremote.PlayControlPlay:
			s.startPlayback("0x29 play")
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
	case *extremote.PlayCurrentSelection:
		// The only selection the head unit can have made is the current
		// track. OK even when the phone is not there yet, as alexankitty/ipod
		// answers: the Jaguar got "failed" four times right after it
		// identified (car test 2).
		s.play("play current selection")
		ack(extremote.ACKStatusSuccess)
		s.startPlayback("0x28")
		// The Jaguar sent it four times in 70 ms, then toggles from 0.9 s
		// after the last one (car test 3): each one restarts the window.
		s.toggleAt = time.Now()
	case *extremote.SetCurrentPlayingTrack:
		// The index after the current one is the head unit's next button,
		// the one before it previous, as the Panasonic of
		// senyeah/ipod-bridge sends them (bridge/pod.go, 0x37). Any other
		// index is the current track (see trackCount), and so is the one
		// before the phone's first track: the placeholder's, which the head
		// unit may have read.
		switch cur, to := trackIndex(snap), uint32(msg.TrackIndex); {
		case to == (cur+1)%trackCount:
			s.control("next", s.ctl.Next)
		case to == (cur+trackCount-1)%trackCount && snap.Index > 1:
			s.control("previous", s.ctl.Previous)
		default:
			s.play(fmt.Sprintf("play track %d", msg.TrackIndex))
		}
		ack(extremote.ACKStatusSuccess)
		s.startPlayback("0x37")
	// Every category has one record, named after the current track, and
	// the tracks trackCount, as the track list (senyeah/ipod-bridge,
	// bridge/pod.go, 0x18). JLR head units of the same family showed
	// "Device Error" for an iPod with an empty library.
	case *extremote.GetNumberCategorizedDBRecords:
		ipod.Respond(req, out, &extremote.ReturnNumberCategorizedDBRecords{RecordCount: int32(dbRecords(msg.CategoryType))})
	// The records asked for, up to the end of the category and at most
	// maxRecords, each named after the current track; a negative count is
	// all of them. Any request gets at least the record at the index asked
	// for, so none goes unanswered.
	case *extremote.RetrieveCategorizedDatabaseRecords:
		end := min(uint64(dbRecords(msg.CategoryType)), uint64(msg.Offset)+maxRecords)
		if msg.Count >= 0 {
			end = min(end, uint64(msg.Offset)+uint64(msg.Count))
		}
		for i := uint64(msg.Offset); i < max(end, uint64(msg.Offset)+1); i++ {
			_ = out.WriteCommand(&ipod.Command{
				ID:          ipod.NewLingoCmdID(ipod.LingoExtRemoteID, 0x001B),
				Transaction: req.Transaction.Copy(),
				Payload:     &dbRecord{Index: uint32(i), Name: text(recordName(msg.CategoryType, tr))},
			})
		}
	case *extremote.SetShuffle:
		// Accepted and remembered for GetShuffle, without a phone command,
		// as in alexankitty/ipod.
		s.shuffle = msg.Mode
		ack(extremote.ACKStatusSuccess)
	case *extremote.SetRepeat:
		// The same; the Jaguar sends SetRepeat while it sets up.
		s.repeat = msg.Mode
		ack(extremote.ACKStatusSuccess)
	case *extremote.GetShuffle:
		ipod.Respond(req, out, &extremote.ReturnShuffle{Mode: s.shuffle})
	case *extremote.GetRepeat:
		ipod.Respond(req, out, &extremote.ReturnRepeat{Mode: s.repeat})
	case *extremote.SelectDBRecord, *extremote.SelectSortDBRecord:
		// The selection is always the phone's queue; PlayCurrentSelection
		// plays it. Rockbox iap-lingo4.c (select_db_record) answers both
		// with ACK success and sorts nothing.
		if !s.selectionLogged {
			s.st.Logf("iap", "database selection (%v) accepted, nothing done: the selection is the phone's queue", req.ID)
			s.selectionLogged = true
		}
		ack(extremote.ACKStatusSuccess)
	case *extremote.ResetDBSelection, *extremote.ResetDBSelectionHierarchy, *extremote.SetDisplayImage:
		// Nothing to do: there is no selection to clear and no screen for the
		// head unit's logo. Cars send these while setting up. Upstream
		// refuses ResetDBSelectionHierarchy; no database command may fail.
		ack(extremote.ACKStatusSuccess)
	case *extremote.SetCurrentPlayingTrackChapter, *extremote.SetAudiobookSpeed:
		// Rockbox iap-lingo4.c answers these with an ACK carrying the command
		// status. The phone cannot do them over AVRCP here, so: failed.
		s.st.Logf("iap", "%v not supported", req.ID)
		ack(extremote.ACKStatusFailed)
	case *extremote.GetDBiTunesInfo, *extremote.GetUIDTrackInfo,
		*extremote.GetDBTrackInfo, *extremote.GetPBTrackInfo:
		// Not implemented in Rockbox either; its default is "bad parameter".
		s.st.Logf("iap", "%v not supported", req.ID)
		ack(ackBadParam)
	default:
		// Library placeholder answers for read-only queries (chapters,
		// artwork, database records, shuffle and repeat state, display
		// limits). Listed in ARCHITECTURE.md.
		s.upstream(extremote.HandleExtRemote(req, out, nil))
	}
}

// dbRecord is ReturnCategorizedDatabaseRecord (0x1B): the record index and
// a NUL-terminated name. oandrew/ipod's type has a fixed 16-byte name.
type dbRecord struct {
	Index uint32
	Name  []byte
}

func (r *dbRecord) MarshalBinary() ([]byte, error) {
	return append(binary.BigEndian.AppendUint32(nil, r.Index), r.Name...), nil
}

// Placeholders for missing track data. Names are never empty and a track
// lasts an hour, as in senyeah/ipod-bridge (bridge/pod.go "Waiting", 3600 s),
// whose head unit, identified as ours is, showed "Unsupported" without
// them. In car test 5 the Jaguar read empty titles for indexes 0-7 and a
// length of 0 before the phone's metadata came, and never read the audio
// endpoint. The title is the device name the car already shows.
const (
	placeholderTitle  = "JaguarConnect"
	placeholderName   = "Bluetooth" // artist, album, genre
	placeholderLength = time.Hour
)

// shownTrack is the track the head unit is told of: the phone's, with
// placeholders for what it lacks.
func shownTrack(tr player.Track) player.Track {
	tr.Title = cmp.Or(tr.Title, placeholderTitle)
	tr.Artist = cmp.Or(tr.Artist, placeholderName)
	tr.Album = cmp.Or(tr.Album, placeholderName)
	tr.Duration = cmp.Or(tr.Duration, placeholderLength)
	return tr
}

// maxRecords is the most records one RetrieveCategorizedDatabaseRecords
// returns, as in iPico (ext.c, "don't clog the queue"): the replies go out
// while the session holds its lock, and the head unit's other commands
// wait meanwhile.
const maxRecords = 16

// dbRecords is the number of records in a database category.
func dbRecords(cat extremote.DBCategoryType) uint32 {
	if cat == extremote.DbCategoryTrack {
		return trackCount
	}
	return 1
}

// recordName names the records of a database category.
func recordName(cat extremote.DBCategoryType, tr player.Track) string {
	name := ""
	switch cat {
	case extremote.DbCategoryPlaylist, extremote.DbCategoryNestedPlaylist:
		return "JaguarConnect" // an iPod's first playlist is its library, named after it
	case extremote.DbCategoryArtist:
		name = tr.Artist
	case extremote.DbCategoryAlbum:
		name = tr.Album
	case extremote.DbCategoryTrack:
		name = tr.Title
	}
	return cmp.Or(name, placeholderName)
}

// startPlayback ends the stopped view on the head unit's first play
// command: until then GetPlayStatus and the notifications report a stopped
// iPod with length and position 0; the track list and its titles are
// real from the start. The 2014 Jaguar XF sent PlayCurrentSelection, and
// began reading the audio endpoint 0.75 s later, only in the session that
// was told "stopped" after it entered extended mode; told "paused", it did
// neither. Later in that session it sent PlayCurrentSelection again after a
// "stopped" notification while it was told of two tracks (car test 3).
//
// A play command also starts a fresh round of rate announcements if the
// rate was announced and not acknowledged and no round runs (announceRate),
// as senyeah/ipod-bridge restarts the audio attributes on play
// (bridge/pod.go, restartAttributes).
func (s *session) startPlayback(what string) {
	if s.st.Snapshot().HeadUnit.DigitalAudio == player.DigitalAudioRequested {
		s.announceRate()
	}
	if s.started {
		return
	}
	s.started, s.toggleAt = true, time.Now()
	s.st.Logf("iap", "car started playback (%s)", what)
}

// playControl carries out PlayControl; it reports false for the commands
// the phone cannot do.
func (s *session) playControl(cmd extremote.PlayControlCmd) bool {
	switch cmd {
	case extremote.PlayControlToggle:
		s.playPause("play/pause")
	case extremote.PlayControlPlay:
		s.play("play")
	case extremote.PlayControlPause, extremote.PlayControlStop:
		s.pause("pause")
	case extremote.PlayControlNextTrack, extremote.PlayControlNext:
		s.control("next", s.ctl.Next)
	case extremote.PlayControlPrevTrack, extremote.PlayControlPrev:
		s.control("previous", s.ctl.Previous)
	default:
		s.logControl(fmt.Sprintf("play control %#02x", byte(cmd)), errors.New("not implemented"))
		return false
	}
	return true
}

// setNotify applies a notification mask. As in Rockbox, only changes from
// now on are reported, and the position is reported once.
func (s *session) setNotify(mask uint32, snap player.Snapshot) {
	s.notifyMask = mask
	s.lastIndex = snap.Index
	s.lastPos = ^uint32(0)
	s.lastStatus, _ = s.reported(snap)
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
			s.checkHost()
			s.checkRates()
			s.playPending()
			s.sendNotifications()
		}
	}
}

// sendNotifications pushes Display Remote events and, in extended mode,
// play status changes, like Rockbox's iap_periodic.
func (s *session) sendNotifications() {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := s.st.Snapshot()
	s.sendRemoteEvents(s.remoteSnapshot(snap))
	if s.notifyMask == 0 || s.dev.uiMode != general.UIModeExtended {
		return
	}
	send := func(payload any) {
		s.write(&ipod.Command{ID: playStatusNotificationID, Transaction: ipod.TrxNext(), Payload: payload})
	}
	status, position := s.reported(snap) // as GetPlayStatus reports them
	if s.notifyMask&notifyBitBasic != 0 && status == player.StatusStopped && s.lastStatus != player.StatusStopped {
		send(&extremote.PlayStatusChangeNotification{Status: notifyStopped})
	}
	if s.notifyMask&notifyBitExtended != 0 && status != s.lastStatus {
		send(&playStatusExtended{Code: notifyExtendedStatus, State: extendedStatus(status)})
	}
	s.lastStatus = status
	if s.notifyMask&notifyBitTrackIndex != 0 && snap.Index != s.lastIndex {
		send(&playStatusValue{Code: notifyTrackIndex, Value: trackIndex(snap)})
	}
	s.lastIndex = snap.Index
	if pos := ms(position); s.notifyMask&notifyBitPosition != 0 && pos != s.lastPos && status == player.StatusPlaying {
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

func extendedStatus(st player.Status) byte {
	switch st {
	case player.StatusPlaying:
		return 0x0A
	case player.StatusPaused:
		return 0x0B
	default:
		return 0x02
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
