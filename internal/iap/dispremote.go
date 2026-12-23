package iap

import (
	"encoding/binary"
	"time"

	"github.com/oandrew/ipod"
	dispremote "github.com/oandrew/ipod/lingo-dispremote"

	"github.com/ridik-il/JaguarConnect/internal/player"
)

// Display Remote lingo (0x03), version 1.5, answered as Rockbox
// apps/iap/iap-lingo3.c does, from the player state. oandrew/ipod supplies
// the request types; its handler only returns placeholder data, and some of
// its reply types do not encode (strings, lists), so replies are built here
// byte by byte, as Rockbox does. Rockbox refuses most commands before
// accessory authentication; here they are always answered, as the Extended
// Remote ones are.

// dispRemote answers a Display Remote command. pkt is the packet, which
// SetiPodStateInfo needs: its upstream type keeps one data byte.
func (s *session) dispRemote(out ipod.CommandWriter, req *ipod.Command, pkt []byte) {
	snap := s.remoteSnapshot(s.st.Snapshot())
	index, _ := queue(snap)
	reply := func(cmdID byte, data ...byte) {
		_ = out.WriteCommand(&ipod.Command{
			ID:          ipod.NewLingoCmdID(ipod.LingoDisplayRemoteID, uint16(cmdID)),
			Transaction: req.Transaction.Copy(),
			Payload:     data,
		})
	}
	ack := func(status byte) { reply(0x00, status, byte(req.ID.CmdID())) }
	u32 := binary.BigEndian.AppendUint32
	switch msg := req.Payload.(type) {
	case *dispremote.GetCurrentEQProfileIndex:
		reply(0x02, 0, 0, 0, 0)
	case *dispremote.SetCurrentEQProfileIndex:
		ack(okIf(msg.CurrentEQIndex == 0, ackBadParam))
	case *dispremote.GetNumEQProfiles:
		reply(0x05, 0, 0, 0, 1)
	case *dispremote.GetIndexedEQProfileName:
		if msg.EQProfileIndex != 0 {
			ack(ackBadParam)
			return
		}
		reply(0x07, text("Default")...)
	case *dispremote.SetRemoteEventNotification:
		s.remote = remoteEvents{
			mask:  msg.EventMask,
			index: snap.Index,
			pos:   ms(snap.Position),
			state: remotePlayState(snap.Status),
		}
		s.st.Logf("iap", "Display Remote event notifications mask %#x", msg.EventMask)
		ack(ackOK)
	case *dispremote.GetRemoteEventStatus:
		reply(0x0B, u32(nil, s.remote.changed)...)
		s.remote.changed = 0
	case *dispremote.GetiPodStateInfo:
		data, ok := stateInfo(snap, byte(msg.InfoType))
		if !ok {
			ack(ackBadParam)
			return
		}
		reply(0x0D, append([]byte{byte(msg.InfoType)}, data...)...)
	case *dispremote.SetiPodStateInfo:
		// After lingo, command and transaction ID. Without IDPS, a 4-byte
		// value passes upstream's size check for 2 bytes with a transaction
		// ID, so req.Transaction alone cannot tell.
		data := pkt[2:]
		if req.Transaction != nil && s.serde.TrxEnabled {
			data = data[2:]
		}
		ack(s.setStateInfo(data, snap))
	case *dispremote.SetCurrentPlayingTrack:
		ack(s.selectTrack(msg.TrackIndex, snap))
	case *dispremote.GetPlayStatus:
		state := remotePlayState(snap.Status)
		if state == 0 { // stopped: all zero
			reply(0x10, make([]byte, 13)...)
			return
		}
		// Before the phone's first track, the car's play is at index 0.
		reply(0x10, u32(u32(u32([]byte{state}, uint32(max(index, 0))), ms(snap.Track.Duration)), ms(snap.Position))...)
	case *dispremote.GetIndexedPlayingTrackInfo:
		// Whatever track is asked for, the answer is the current one: the
		// phone only exposes that, with placeholders for what it lacks.
		tr := shownTrack(snap.Track)
		data := []byte{byte(msg.InfoType)}
		switch msg.InfoType {
		case dispremote.TrackInfoTypeCaps: // no capabilities, no chapters
			data = binary.BigEndian.AppendUint16(u32(u32(data, 0), ms(tr.Duration)), 0)
		case dispremote.TrackInfoTypeChapterTimeName: // no chapter: length 0, no name
			data = append(u32(data, 0), 0x00)
		case dispremote.TrackInfoTypeArtist:
			s.textRequest()
			data = append(data, text(tr.Artist)...)
		case dispremote.TrackInfoTypeAlbum:
			s.textRequest()
			data = append(data, text(tr.Album)...)
		case dispremote.TrackInfoTypeTrack:
			s.textRequest()
			data = append(data, text(tr.Title)...)
		case dispremote.TrackInfoTypeGenre:
			data = append(data, text(placeholderName)...)
		case dispremote.TrackInfoTypeComposer:
			data = append(data, 0x00)
		case dispremote.TrackInfoTypeLyrics: // one packet, empty
			data = append(data, 0x00, 0x00, 0x00, 0x00)
		case dispremote.TrackInfoTypeArtworkCount: // no artwork: the type alone
		default:
			ack(ackBadParam)
			return
		}
		reply(0x13, data...)
	case *dispremote.GetNumPlayingTracks:
		_, count := queue(snap)
		reply(0x15, u32(nil, count)...)
	case *dispremote.GetArtworkFormats: // none
		reply(0x17)
	case *dispremote.GetTrackArtworkTimes:
		if _, count := queue(snap); msg.TrackIndex >= count {
			ack(ackBadParam)
			return
		}
		reply(0x20) // none
	case *dispremote.GetPowerBatteryState:
		reply(0x1B, powerState...)
	case *dispremote.GetSoundCheckState:
		reply(0x1D, 0x00) // off
	case *dispremote.SetSoundCheckState: // not supported: only "off" works
		ack(okIf(!msg.Enabled, ackFailed))
	default: // GetTrackArtworkData included: no artwork
		ack(ackBadParam)
	}
}

// setStateInfo carries out SetiPodStateInfo (data: info type, then its
// value) and returns the ACK status, as Rockbox iap-lingo3.c does where the
// phone can follow: play, pause and track changes. The phone cannot seek,
// shuffle, repeat or change settings over AVRCP here, so those fail.
func (s *session) setStateInfo(data []byte, snap player.Snapshot) byte {
	switch data[0] {
	case 0x01: // track index
		if len(data) < 5 {
			return ackBadParam
		}
		return s.selectTrack(binary.BigEndian.Uint32(data[1:]), snap)
	case 0x03: // play status
		switch data[1] {
		case 0x00, 0x02: // stopped, paused
			s.pause("pause")
			return ackOK
		case 0x01:
			s.play("play")
			return ackOK
		case 0x05: // end of fast forward or rewind, which never started
			return ackOK
		}
		return ackFailed
	case 0x04, 0x10: // volume: the phone's own; accepted without effect [assumed]
		s.st.Logf("iap", "Display Remote volume ignored")
		return ackOK
	case 0x06: // equalizer: only profile 0
		if len(data) < 5 {
			return ackBadParam
		}
		return okIf(binary.BigEndian.Uint32(data[1:]) == 0, ackBadParam)
	case 0x00, 0x02, 0x07, 0x08, 0x09, 0x0A, 0x0B, 0x0D, 0x0E, 0x0F:
		s.st.Logf("iap", "Display Remote state %#02x not supported", data[0])
		return ackFailed
	}
	return ackBadParam
}

// selectTrack moves to a track of the queue (see queue): the current one, the
// next or the previous are within the phone's reach.
func (s *session) selectTrack(target uint32, snap player.Snapshot) byte {
	index, _ := queue(snap)
	cur := uint32(index)
	switch {
	case index < 0:
		return ackBadParam
	case target == cur:
		return ackOK
	case target == cur+1:
		s.control("next", s.ctl.Next)
		return ackOK
	case target+1 == cur:
		s.control("previous", s.ctl.Previous)
		return ackOK
	case target < cur:
		return ackFailed
	}
	return ackBadParam
}

// remotePlayState is the Display Remote play status: 0 stopped, 1 playing,
// 2 paused.
func remotePlayState(st player.Status) byte {
	switch st {
	case player.StatusPlaying:
		return 0x01
	case player.StatusPaused:
		return 0x02
	default:
		return 0x00
	}
}

// ACK status codes (Rockbox apps/iap/iap-core.h).
const (
	ackOK     = 0x00
	ackFailed = 0x02
)

// okIf returns ackOK if ok, else status.
func okIf(ok bool, status byte) byte {
	if ok {
		return ackOK
	}
	return status
}

// powerState is "external power, battery level 0", what Rockbox reports on a
// charger (iap-core.c, iap_fill_power_state): the Pi runs on the car's USB
// power and has no battery.
var powerState = []byte{0x04, 0x00}

// fullVolume is the UI volume reported: the phone's volume is not known
// here [assumed: full scale, as upstream reports, so that no head unit
// takes the iPod for muted].
const fullVolume = 0xFF

// stateInfo is the data of RetiPodStateInfo for an info type, as Rockbox
// iap-lingo3.c answers GetiPodStateInfo. Settings this bridge does not
// have (equalizer, shuffle, repeat, alarm, backlight, hold, sound check,
// audiobook speed) report off or normal.
func stateInfo(snap player.Snapshot, infoType byte) ([]byte, bool) {
	index, _ := queue(snap)
	pos := ms(snap.Position)
	switch infoType {
	case 0x00:
		return binary.BigEndian.AppendUint32(nil, pos), true
	case 0x01:
		return binary.BigEndian.AppendUint32(nil, uint32(index)), true
	case 0x02: // track, chapter count 0, chapter 0xFFFF: no chapters
		return append(binary.BigEndian.AppendUint32(nil, uint32(index)), 0, 0, 0xFF, 0xFF), true
	case 0x03:
		return []byte{remotePlayState(snap.Status)}, true
	case 0x04: // not muted, UI volume
		return []byte{0x00, fullVolume}, true
	case 0x05:
		return powerState, true
	case 0x06:
		return []byte{0, 0, 0, 0}, true
	case 0x09:
		now := time.Now()
		return append(binary.BigEndian.AppendUint16(nil, uint16(now.Year())),
			byte(now.Month()), byte(now.Day()), byte(now.Hour()), byte(now.Minute())), true
	case 0x0A:
		return []byte{0, 0, 0}, true
	case 0x07, 0x08, 0x0B, 0x0C, 0x0D, 0x0E:
		return []byte{0x00}, true
	case 0x0F:
		return binary.BigEndian.AppendUint16(nil, uint16(pos/1000)), true
	case 0x10: // not muted, UI volume, absolute volume
		return []byte{0x00, fullVolume, fullVolume}, true
	}
	return nil, false
}

// remoteSnapshot is the phone's state as the Display Remote reports it:
// with the head unit's play shown as the Extended Remote shows it
// (playShown), and the track length a placeholder if missing.
func (s *session) remoteSnapshot(snap player.Snapshot) player.Snapshot {
	if pos, ok := s.playShown(snap); ok {
		snap.Status, snap.Position = player.StatusPlaying, pos
		snap.Track.Duration = shownTrack(snap.Track).Duration
	}
	return snap
}

// remoteEvents is what SetRemoteEventNotification set up, and the values
// last reported. As in Rockbox, only changes are reported.
type remoteEvents struct {
	mask    uint32
	changed uint32 // events sent since GetRemoteEventStatus
	index   uint32 // player.Snapshot.Index
	pos     uint32 // ms
	state   byte   // remotePlayState
}

// RemoteEventNotification events with data here (Rockbox iap-core.c,
// iap_periodic). The others report settings this bridge does not have,
// which never change.
const (
	eventPositionMs = 0x00
	eventTrackIndex = 0x01
	eventPlayStatus = 0x03
	eventPositionS  = 0x0F
)

// sendRemoteEvents sends RemoteEventNotification for what has changed.
// Callers hold s.mu.
func (s *session) sendRemoteEvents(snap player.Snapshot) {
	r := &s.remote
	send := func(event byte, data ...byte) {
		if r.mask&(1<<event) == 0 {
			return
		}
		s.write(&ipod.Command{
			ID:          ipod.NewLingoCmdID(ipod.LingoDisplayRemoteID, 0x09),
			Transaction: ipod.TrxNext(),
			Payload:     append([]byte{event}, data...),
		})
		r.changed |= 1 << event
	}
	if pos := ms(snap.Position); pos != r.pos {
		send(eventPositionMs, binary.BigEndian.AppendUint32(nil, pos)...)
		if pos/1000 != r.pos/1000 {
			send(eventPositionS, binary.BigEndian.AppendUint16(nil, uint16(pos/1000))...)
		}
		r.pos = pos
	}
	if index, _ := queue(snap); snap.Index != r.index && index >= 0 {
		send(eventTrackIndex, binary.BigEndian.AppendUint32(nil, uint32(index))...)
	}
	r.index = snap.Index
	if state := remotePlayState(snap.Status); state != r.state {
		send(eventPlayStatus, state)
		r.state = state
	}
}
