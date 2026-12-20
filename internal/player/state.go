// Package player holds the playback state shared by the BlueZ client,
// the iAP session and the web UI.
package player

import (
	"fmt"
	"log"
	"slices"
	"sync"
	"time"
)

// maxEvents bounds the diagnostic event log.
const maxEvents = 100

// Status is the playback status, using BlueZ MediaPlayer1 names.
type Status string

const (
	StatusStopped Status = "stopped"
	StatusPlaying Status = "playing"
	StatusPaused  Status = "paused"
	StatusError   Status = "error"
)

// Track is the metadata of the current track.
type Track struct {
	Title    string        `json:"title"`
	Artist   string        `json:"artist"`
	Album    string        `json:"album"`
	Duration time.Duration `json:"duration"`
	// Number is the AVRCP track number, 0 when the phone does not send it.
	// It tells apart two plays of a song with the same metadata.
	Number uint32 `json:"number"`
}

// Link is the USB side, from the device node up to audio streaming. Each
// stage is observed on its own: an open /dev/iap0 does not mean a head unit
// is there.
type Link struct {
	DeviceExists bool `json:"deviceExists"` // /dev/iap0 present
	DeviceOpen   bool `json:"deviceOpen"`   // we hold it open
	// UDCState is /sys/class/udc/*/state, "" when there is no UDC (sim, VM).
	UDCState      string `json:"udcState"`
	HostConnected bool   `json:"hostConnected"` // UDC state is not "not attached"
	Configured    bool   `json:"configured"`    // UDC state is "configured"
	// HIDActive means the host has sent a HID report since it connected;
	// IAPActive that at least one held a well-formed iAP command.
	HIDActive bool `json:"hidActive"`
	IAPActive bool `json:"iapActive"`
	// AudioStreaming means the iPodUSB PCM is RUNNING and its hardware
	// pointer moves.
	AudioStreaming bool `json:"audioStreaming"`
}

// HeadUnit is what the current iAP session has shown so far. It starts
// over with every identification and every disconnect, so nothing in it can
// come from an earlier one.
type HeadUnit struct {
	Session        int    `json:"session"`      // grows each time the facts start over
	TextRequests   int    `json:"textRequests"` // title, artist and album requests answered
	ControlsOK     int    `json:"controlsOK"`
	ControlsFailed int    `json:"controlsFailed"`
	LastControl    string `json:"lastControl"`
	LastControlOK  bool   `json:"lastControlOK"`
	// DigitalAudio is how far the iAP sample rate negotiation got. It does
	// not mean that audio flows; that is Link.AudioStreaming.
	DigitalAudio DigitalAudio `json:"digitalAudio"`
}

// DigitalAudio is the state of the iAP sample rate negotiation.
type DigitalAudio string

const (
	DigitalAudioNone      DigitalAudio = "none"
	DigitalAudioRequested DigitalAudio = "requested"
	DigitalAudioAccepted  DigitalAudio = "accepted"
	DigitalAudioRefused   DigitalAudio = "refused"
)

// Snapshot is a consistent copy of the state at one moment.
type Snapshot struct {
	Track    Track         `json:"track"`
	Status   Status        `json:"status"`
	Position time.Duration `json:"position"`
	// Index increments on every new track. The iAP session reports it as
	// the play-queue index so the head unit notices track changes.
	Index           uint32   `json:"index"`
	PlayerConnected bool     `json:"playerConnected"`
	Link            Link     `json:"link"`
	HeadUnit        HeadUnit `json:"headUnit"`
}

// Event is one diagnostic log entry.
type Event struct {
	Time    time.Time `json:"time"`
	Source  string    `json:"source"`
	Message string    `json:"message"`
}

// State is safe for concurrent use.
type State struct {
	mu       sync.Mutex
	snap     Snapshot
	baseTime time.Time // when snap.Position was last set
	events   []Event
}

// New returns a stopped, disconnected state.
func New() *State {
	return &State{
		snap:     Snapshot{Status: StatusStopped, HeadUnit: HeadUnit{DigitalAudio: DigitalAudioNone}},
		baseTime: time.Now(),
	}
}

// position returns the extrapolated position. Callers hold s.mu.
func (s *State) position(now time.Time) time.Duration {
	pos := s.snap.Position
	if s.snap.Status == StatusPlaying {
		pos += now.Sub(s.baseTime)
	}
	if d := s.snap.Track.Duration; d > 0 && pos > d {
		pos = d
	}
	return pos
}

// SetTrack replaces the track metadata. A different title, artist, album or
// track number counts as a new track: the position restarts at 0 and Index
// increments. A later Duration for the same track is not a new track.
func (s *State) SetTrack(t Track) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.snap.Track
	if t.Title != old.Title || t.Artist != old.Artist || t.Album != old.Album || t.Number != old.Number {
		s.snap.Index++
		s.snap.Position, s.baseTime = 0, time.Now()
	}
	s.snap.Track = t
}

// SetStatus sets the playback status, keeping the current position.
func (s *State) SetStatus(st Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.snap.Position, s.baseTime = s.position(now), now
	s.snap.Status = st
}

// SetPosition sets the playback position reported by the phone.
func (s *State) SetPosition(p time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snap.Position, s.baseTime = p, time.Now()
}

// SetPlayerConnected records whether a BlueZ media player is available.
// Losing the player clears the track and stops playback.
func (s *State) SetPlayerConnected(c bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snap.PlayerConnected = c
	if !c {
		s.snap.Track = Track{}
		s.snap.Status = StatusStopped
		s.snap.Position, s.baseTime = 0, time.Now()
	}
}

// UpdateLink changes the USB link state under the state lock.
func (s *State) UpdateLink(f func(*Link)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.snap.Link)
}

// UpdateHeadUnit changes the session facts under the state lock.
func (s *State) UpdateHeadUnit(f func(*HeadUnit)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.snap.HeadUnit)
}

// NewHeadUnitSession starts the session facts over.
func (s *State) NewHeadUnitSession() {
	s.UpdateHeadUnit(func(h *HeadUnit) {
		*h = HeadUnit{Session: h.Session + 1, DigitalAudio: DigitalAudioNone}
	})
}

// Logf writes a diagnostic event to the process log and the event log.
func (s *State) Logf(source, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Printf("%s: %s", source, msg)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.events) == maxEvents {
		s.events = append(s.events[:0], s.events[1:]...)
	}
	s.events = append(s.events, Event{Time: time.Now(), Source: source, Message: msg})
}

// Events returns the newest diagnostic events, oldest first.
func (s *State) Events() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.events)
}

// Snapshot returns a copy of the state with the position extrapolated to now.
func (s *State) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := s.snap
	snap.Position = s.position(time.Now())
	return snap
}
