// Package iap answers a head unit's iPod Accessory Protocol requests from
// the shared player state. github.com/oandrew/ipod supplies the HID
// transport, command encoding and message types; this package supplies the
// packet splitter, the Extended Remote, Display Remote and Simple Remote
// handlers, notifications and the device loop.
package iap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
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

	hostState
}

// hostState is what one head unit has set up since it identified. The
// zero value is an iPod in standard mode that has just been plugged in.
// /dev/iap0 reports no EOF on a USB disconnect, so one session can see
// several head units come and go.
type hostState struct {
	dev     device
	buttons simpleremote.ContextButtonMask

	lastAuth  authStep
	pastAuth  bool   // lingo setup or a non-General command has arrived
	announced uint32 // index of the last track sent with TrackNewAudioAttributes
	// askRatesAt is when to ask for the sample rates if the head unit has
	// not offered them by then; zero when nothing is pending.
	askRatesAt time.Time

	notifyMask uint32
	lastIndex  uint32
	lastPos    uint32
	lastStatus player.Status

	remote          remoteEvents
	selectionLogged bool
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
		tr:  hid.NewTransport(hid.NewReportReader(in), hid.NewReportWriter(rw), reportDefs),
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { s.notifyLoop(ctx) })
	defer func() {
		cancel()
		wg.Wait()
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
	s.hostState = hostState{}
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
		if msg.Major >= 2 && msg.CertCurrentSection >= msg.CertMaxSection { // upstream then sends GetDevAuthenticationSignature
			s.auth(authAccessorySignature, dirAccessory, "requested")
		}
	case *general.RetDevAuthenticationSignature:
		s.auth(authAccessorySignature, dirAccessory, "received")
		s.auth(authAccessoryStatus, dirAccessory, "sent passed (not verified)")
	}
	s.upstream(general.HandleGeneral(cmd, out, &s.dev))
	if s.wantsDigitalAudio(cmd) {
		s.askRatesAt = time.Now().Add(rateWait)
	}
}

// wantsDigitalAudio reports whether cmd is the point from which the head
// unit may be asked for its sample rates, after rateWait: once accessory
// authentication is complete, or at once if the head unit declined it. ARCHITECTURE.md, "Digital audio
// negotiation", has the evidence.
func (s *session) wantsDigitalAudio(cmd *ipod.Command) bool {
	switch msg := cmd.Payload.(type) {
	case *general.RetDevAuthenticationSignature:
		return true
	case *general.RetDevAuthenticationInfo:
		return msg.Major < 2 // upstream asks for no signature
	case *general.IdentifyDeviceLingoes:
		// [assumed: no capture shows a head unit that lists the lingo and
		// declines authentication]
		return msg.DeviceID == 0 && msg.Lingos&(1<<ipod.LingoDigitalAudioID) != 0
	}
	return false
}

// rateWait is how long the iPod waits for the head unit to offer its sample
// rates before it asks. [assumed: 3 s. The 2014 Jaguar XF offers them
// unasked; in the two sessions where it was asked right after 0x19 it sent
// nothing more, in the one where it was not it went on.]
var rateWait = 3 * time.Second

// sampleRate is the only rate the iPodUSB card takes.
const sampleRate = 44100

// requestDigitalAudio asks for the head unit's sample rates, unless it has
// accepted ours already.
func (s *session) requestDigitalAudio(out ipod.CommandWriter) {
	if s.digitalAudioAccepted() {
		return
	}
	audio.Start(out)
	s.setDigitalAudio(player.DigitalAudioRequested, "requested")
}

func (s *session) digitalAudioAccepted() bool {
	return s.st.Snapshot().HeadUnit.DigitalAudio == player.DigitalAudioAccepted
}

func (s *session) setDigitalAudio(state player.DigitalAudio, format string, args ...any) {
	s.st.UpdateHeadUnit(func(h *player.HeadUnit) { h.DigitalAudio = state })
	s.st.Logf("iap", "digital audio: "+format, args...)
}

func (s *session) digitalAudio(out ipod.CommandWriter, cmd *ipod.Command) {
	switch msg := cmd.Payload.(type) {
	case *audio.RetAccSampleRateCaps:
		s.askRatesAt = time.Time{}
		if s.digitalAudioAccepted() {
			return // answered again: the first usable answer counts
		}
		s.st.Logf("iap", "digital audio: head unit offers %d Hz", msg.SampleRates)
		if !slices.Contains(msg.SampleRates, sampleRate) {
			s.setDigitalAudio(player.DigitalAudioRefused, "refused: head unit does not offer %d Hz", sampleRate)
			// iPodAck, which has the layout of AccAck.
			_ = out.WriteCommand(&ipod.Command{
				ID:          ipod.NewLingoCmdID(ipod.LingoDigitalAudioID, 0x01),
				Transaction: cmd.Transaction.Copy(),
				Payload:     &audio.AccAck{Status: ackBadParam, CmdID: uint8(cmd.ID.CmdID())},
			})
			return
		}
		s.setDigitalAudio(player.DigitalAudioAccepted, "head unit accepts %d Hz", sampleRate)
		s.announced = s.st.Snapshot().Index
		s.upstream(audio.HandleAudio(cmd, out, nil)) // TrackNewAudioAttributes, 44100 Hz
	case *audio.AccAck:
		if msg.Status != audio.ACKStatusSuccess {
			s.setDigitalAudio(player.DigitalAudioRefused, "refused by the head unit (status 0x%02X for command 0x%02X)", uint8(msg.Status), msg.CmdID)
			return
		}
		if msg.CmdID == 0x04 { // TrackNewAudioAttributes
			s.st.Logf("iap", "digital audio: head unit acknowledged %d Hz", sampleRate)
		}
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
		return
	}
	if a.name != "" && !s.pastAuth && !a.stallLogged && time.Since(a.at) >= stallAfter {
		s.st.Logf("iap", "stall after %s for %v", a.name, stallAfter)
		a.stallLogged = true
	}
}

// checkRates asks for the sample rates once rateWait has passed without the
// head unit offering them.
func (s *session) checkRates() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.askRatesAt.IsZero() || time.Now().Before(s.askRatesAt) {
		return
	}
	s.askRatesAt = time.Time{}
	var out ipod.CmdBuffer
	s.requestDigitalAudio(&out)
	s.writeAll(out)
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
	err := f()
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
		return false
	}
	s.st.Logf("iap", "%s", what)
	return true
}

func (s *session) textRequest() {
	s.st.UpdateHeadUnit(func(h *player.HeadUnit) { h.TextRequests++ })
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
		s.textRequest()
		ipod.Respond(req, out, &extremote.ReturnIndexedPlayingTrackTitle{Title: text(snap.Track.Title)})
	case *extremote.GetIndexedPlayingTrackArtistName:
		s.textRequest()
		ipod.Respond(req, out, &extremote.ReturnIndexedPlayingTrackArtistName{ArtistName: text(snap.Track.Artist)})
	case *extremote.GetIndexedPlayingTrackAlbumName:
		s.textRequest()
		ipod.Respond(req, out, &extremote.ReturnIndexedPlayingTrackAlbumName{AlbumName: text(snap.Track.Album)})
	case *extremote.GetIndexedPlayingTrackInfo:
		switch {
		case msg.InfoType == extremote.TrackInfoCaps:
			ipod.Respond(req, out, &extremote.ReturnIndexedPlayingTrackInfo{
				InfoType: msg.InfoType,
				Info:     &extremote.TrackCaps{TrackLength: ms(snap.Track.Duration)},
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
		// The only selection the head unit can have made is the current track.
		if s.control("play current selection", s.ctl.Play) {
			ack(extremote.ACKStatusSuccess)
		} else {
			ack(extremote.ACKStatusFailed)
		}
	case *extremote.SelectDBRecord, *extremote.SelectSortDBRecord:
		// The selection is always the phone's queue; PlayCurrentSelection
		// plays it. Rockbox iap-lingo4.c (select_db_record) answers both
		// with ACK success and sorts nothing.
		if !s.selectionLogged {
			s.st.Logf("iap", "database selection (%v) accepted, nothing done: the selection is the phone's queue", req.ID)
			s.selectionLogged = true
		}
		ack(extremote.ACKStatusSuccess)
	case *extremote.ResetDBSelection, *extremote.SetDisplayImage:
		// Nothing to do: there is no selection to clear and no screen for the
		// head unit's logo. Cars send both while setting up.
		ack(extremote.ACKStatusSuccess)
	case *extremote.SetCurrentPlayingTrackChapter, *extremote.SetAudiobookSpeed,
		*extremote.SetShuffle, *extremote.SetRepeat, *extremote.SetCurrentPlayingTrack:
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
		return s.control(fmt.Sprintf("play control %#02x", byte(cmd)), func() error { return errors.New("not implemented") })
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
			s.checkHost()
			s.checkRates()
			s.sendNotifications()
		}
	}
}

// announceTrack repeats the sample rate for each new track, as Digital Audio
// 1.01 and later require. Only the phone's track index triggers it: no
// command of the head unit may, or the two could answer each other for ever.
// It is not resent if the head unit does not acknowledge it; see
// ARCHITECTURE.md.
func (s *session) announceTrack(snap player.Snapshot) {
	index, _ := queue(snap)
	if index < 0 || snap.Index == s.announced || snap.HeadUnit.DigitalAudio != player.DigitalAudioAccepted {
		return
	}
	s.announced = snap.Index
	var out ipod.CmdBuffer
	ipod.Send(&out, &audio.TrackNewAudioAttributes{SampleRate: sampleRate})
	s.writeAll(out)
}

// sendNotifications pushes Display Remote events and, in extended mode,
// play status changes, like Rockbox's iap_periodic.
func (s *session) sendNotifications() {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := s.st.Snapshot()
	s.announceTrack(snap)
	s.sendRemoteEvents(snap)
	if s.notifyMask == 0 || s.dev.uiMode != general.UIModeExtended {
		return
	}
	send := func(payload any) {
		s.write(&ipod.Command{ID: playStatusNotificationID, Transaction: ipod.TrxNext(), Payload: payload})
	}
	if s.notifyMask&notifyBitBasic != 0 && snap.Status == player.StatusStopped && s.lastStatus != player.StatusStopped {
		send(&extremote.PlayStatusChangeNotification{Status: notifyStopped})
	}
	if s.notifyMask&notifyBitExtended != 0 && snap.Status != s.lastStatus {
		send(&playStatusExtended{Code: notifyExtendedStatus, State: extendedStatus(snap.Status)})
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
