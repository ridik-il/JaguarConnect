package iap_test

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ridik-il/JaguarConnect/internal/player"
)

// Display Remote lingo (0x03) bytes follow the telegram tables in Rockbox
// apps/iap/iap-lingo3.c.

// identifyJaguar is how the 2014 Jaguar XF identified in its first trace:
// IdentifyDeviceLingoes with General, Display Remote, Extended Interface and
// Digital Audio (0x00000419). The options and device ID are those of
// identifyWithAuth [assumed: the trace's first bytes were not kept].
var identifyJaguar = []byte{0x00, 0x13, 0, 0, 0x04, 0x19, 0, 0, 0, 0x02, 0, 0, 0x02, 0x00}

// jaguarAuthentication identifies and sends the certificate as the Jaguar
// does, in sections 0 to 7 (version 2.0), up to the first rate
// announcement. The data are placeholders: the car's certificate stays out
// of the repository.
func (h *headUnit) jaguarAuthentication() {
	h.t.Helper()
	h.send(hostReport(pkt(identifyJaguar...)))
	h.expect(0x00, 0x02, 0x00, 0x13)
	h.expect(0x00, 0x14)
	for section := range byte(8) {
		h.send(hostReport(pkt(0x00, 0x15, 0x02, 0x00, section, 0x07, 0xC1, 0xC2)))
		if section < 7 {
			h.expect(0x00, 0x02, 0x00, 0x15)
		}
	}
	h.expect(0x00, 0x16, 0x00)
	h.expect(0x0A, 0x02)
	h.expect(0x00, 0x27, 0x00)
	h.expectChallenge(0x00, 0x17)
	h.expect(announcement...)
}

// TestJaguarFirstTrace replays the Jaguar's side of its first trace: it
// asked the versions of its lingoes one by one while it signed, and went
// silent. Meanwhile the rate is repeated; after the signature nothing more
// goes out.
func TestJaguarFirstTrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.jaguarAuthentication()
		for _, v := range [][3]byte{{0x00, 1, 9}, {0x03, 1, 5}, {0x04, 1, 12}, {0x0A, 1, 2}} {
			hu.send(hostReport(pkt(0x00, 0x0F, v[0])))
			hu.expect(0x00, 0x10, v[0], v[1], v[2])
		}
		hu.expect(announcement...)
		hu.send(hostReport(pkt(rateAck...)))
		hu.expectSilence(time.Minute)
		hu.send(hostReport(pkt(signature...)))
		hu.expect(0x00, 0x19, 0x00)
		hu.expectSilence(time.Minute)
	})
}

func TestDisplayRemoteGolden(t *testing.T) {
	tests := []struct {
		name string
		req  []byte
		want []byte
	}{
		// Paused, track 0, length 200000 ms, position 30000 ms.
		{"play status", []byte{0x03, 0x0F}, []byte{0x03, 0x10, 0x02, 0, 0, 0, 0, 0x00, 0x03, 0x0D, 0x40, 0x00, 0x00, 0x75, 0x30}},
		{"track count", []byte{0x03, 0x14}, []byte{0x03, 0x15, 0, 0, 0, 1}},

		// GetiPodStateInfo: type, then the data.
		{"state position ms", []byte{0x03, 0x0C, 0x00}, []byte{0x03, 0x0D, 0x00, 0x00, 0x00, 0x75, 0x30}},
		{"state track index", []byte{0x03, 0x0C, 0x01}, []byte{0x03, 0x0D, 0x01, 0, 0, 0, 0}},
		{"state chapter: none", []byte{0x03, 0x0C, 0x02}, []byte{0x03, 0x0D, 0x02, 0, 0, 0, 0, 0, 0, 0xFF, 0xFF}},
		{"state play status", []byte{0x03, 0x0C, 0x03}, []byte{0x03, 0x0D, 0x03, 0x02}},
		{"state volume", []byte{0x03, 0x0C, 0x04}, []byte{0x03, 0x0D, 0x04, 0x00, 0xFF}},
		{"state power: external", []byte{0x03, 0x0C, 0x05}, []byte{0x03, 0x0D, 0x05, 0x04, 0x00}},
		{"state equalizer", []byte{0x03, 0x0C, 0x06}, []byte{0x03, 0x0D, 0x06, 0, 0, 0, 0}},
		{"state shuffle", []byte{0x03, 0x0C, 0x07}, []byte{0x03, 0x0D, 0x07, 0x00}},
		{"state repeat", []byte{0x03, 0x0C, 0x08}, []byte{0x03, 0x0D, 0x08, 0x00}},
		{"state alarm", []byte{0x03, 0x0C, 0x0A}, []byte{0x03, 0x0D, 0x0A, 0, 0, 0}},
		{"state backlight", []byte{0x03, 0x0C, 0x0B}, []byte{0x03, 0x0D, 0x0B, 0x00}},
		{"state hold", []byte{0x03, 0x0C, 0x0C}, []byte{0x03, 0x0D, 0x0C, 0x00}},
		{"state sound check", []byte{0x03, 0x0C, 0x0D}, []byte{0x03, 0x0D, 0x0D, 0x00}},
		{"state audiobook speed", []byte{0x03, 0x0C, 0x0E}, []byte{0x03, 0x0D, 0x0E, 0x00}},
		{"state position s", []byte{0x03, 0x0C, 0x0F}, []byte{0x03, 0x0D, 0x0F, 0x00, 0x1E}},
		{"state absolute volume", []byte{0x03, 0x0C, 0x10}, []byte{0x03, 0x0D, 0x10, 0x00, 0xFF, 0xFF}},
		{"state unknown", []byte{0x03, 0x0C, 0x11}, []byte{0x03, 0x00, 0x04, 0x0C}},

		// GetIndexedPlayingTrackInfo: type, track 0, chapter 0.
		{"track caps", []byte{0x03, 0x12, 0x00, 0, 0, 0, 0, 0, 0},
			[]byte{0x03, 0x13, 0x00, 0, 0, 0, 0, 0x00, 0x03, 0x0D, 0x40, 0, 0}},
		{"chapter", []byte{0x03, 0x12, 0x01, 0, 0, 0, 0, 0, 0}, []byte{0x03, 0x13, 0x01, 0, 0, 0, 0, 0x00}},
		{"artist", []byte{0x03, 0x12, 0x02, 0, 0, 0, 0, 0, 0}, []byte{0x03, 0x13, 0x02, 'B', 'a', 'n', 'd', 0x00}},
		{"album", []byte{0x03, 0x12, 0x03, 0, 0, 0, 0, 0, 0}, []byte{0x03, 0x13, 0x03, 'L', 'P', 0x00}},
		{"genre", []byte{0x03, 0x12, 0x04, 0, 0, 0, 0, 0, 0}, []byte("\x03\x13\x04Bluetooth\x00")},
		{"title", []byte{0x03, 0x12, 0x05, 0, 0, 0, 0, 0, 0}, []byte{0x03, 0x13, 0x05, 'S', 'o', 'n', 'g', 0x00}},
		{"composer", []byte{0x03, 0x12, 0x06, 0, 0, 0, 0, 0, 0}, []byte{0x03, 0x13, 0x06, 0x00}},
		{"lyrics", []byte{0x03, 0x12, 0x07, 0, 0, 0, 0, 0, 0}, []byte{0x03, 0x13, 0x07, 0x00, 0x00, 0x00, 0x00}},
		{"artwork count: none", []byte{0x03, 0x12, 0x08, 0, 0, 0, 0, 0, 0}, []byte{0x03, 0x13, 0x08}},
		{"track info unknown", []byte{0x03, 0x12, 0x09, 0, 0, 0, 0, 0, 0}, []byte{0x03, 0x00, 0x04, 0x12}},

		// Equalizer: only profile 0, "Default".
		{"equalizer index", []byte{0x03, 0x01}, []byte{0x03, 0x02, 0, 0, 0, 0}},
		{"set equalizer 0", []byte{0x03, 0x03, 0, 0, 0, 0, 0x00}, []byte{0x03, 0x00, 0x00, 0x03}},
		{"set equalizer 1", []byte{0x03, 0x03, 0, 0, 0, 1, 0x00}, []byte{0x03, 0x00, 0x04, 0x03}},
		{"equalizer count", []byte{0x03, 0x04}, []byte{0x03, 0x05, 0, 0, 0, 1}},
		{"equalizer name", []byte{0x03, 0x06, 0, 0, 0, 0}, []byte{0x03, 0x07, 'D', 'e', 'f', 'a', 'u', 'l', 't', 0x00}},
		{"equalizer name 1", []byte{0x03, 0x06, 0, 0, 0, 1}, []byte{0x03, 0x00, 0x04, 0x06}},

		{"event status", []byte{0x03, 0x0A}, []byte{0x03, 0x0B, 0, 0, 0, 0}},
		{"artwork formats: none", []byte{0x03, 0x16}, []byte{0x03, 0x17}},
		{"artwork data", []byte{0x03, 0x18, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, []byte{0x03, 0x00, 0x04, 0x18}},
		{"artwork times: none", []byte{0x03, 0x1F, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}, []byte{0x03, 0x20}},
		{"artwork times past the queue", []byte{0x03, 0x1F, 0, 0, 0, 1, 0, 0, 0, 0, 0, 1}, []byte{0x03, 0x00, 0x04, 0x1F}},
		{"battery: external power", []byte{0x03, 0x1A}, []byte{0x03, 0x1B, 0x04, 0x00}},
		{"sound check", []byte{0x03, 0x1C}, []byte{0x03, 0x1D, 0x00}},
		{"sound check off", []byte{0x03, 0x1E, 0x00, 0x00}, []byte{0x03, 0x00, 0x00, 0x1E}},
		{"sound check on", []byte{0x03, 0x1E, 0x01, 0x00}, []byte{0x03, 0x00, 0x02, 0x1E}},
		{"unknown command", []byte{0x03, 0x21}, []byte{0x03, 0x00, 0x04, 0x21}},
	}
	st := playing(t)
	hu := serve(t, st)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hu.t = t
			hu.send(hostReport(pkt(tt.req...)))
			hu.expect(tt.want...)
		})
	}
	if got := st.Snapshot().HeadUnit.TextRequests; got != 3 {
		t.Errorf("text requests = %d, want 3 (title, artist, album)", got)
	}
	// Outside a bubble (t.Run): no wait for queued commands, but getters
	// queue none.
	hu.rec.mu.Lock()
	defer hu.rec.mu.Unlock()
	if got := hu.rec.calls; len(got) != 0 {
		t.Errorf("phone commands = %v, want none", got)
	}
}

// SetiPodStateInfo and SetCurrentPlayingTrack carry out what the phone can
// do over AVRCP, ACK success for it and ACK failure for the rest, as
// Rockbox iap-lingo3.c does. The queue
// is every track seen so far with the current one last (two tracks here,
// current index 1); the next index is "next".
func TestDisplayRemoteControls(t *testing.T) {
	tests := []struct {
		name   string
		req    []byte
		status byte
		calls  []string
	}{
		{"play", []byte{0x03, 0x0E, 0x03, 0x01}, 0x00, []string{"play"}},
		{"pause", []byte{0x03, 0x0E, 0x03, 0x02}, 0x00, []string{"pause"}},
		{"stop pauses", []byte{0x03, 0x0E, 0x03, 0x00}, 0x00, []string{"pause"}},
		{"fast forward", []byte{0x03, 0x0E, 0x03, 0x03}, 0x02, nil},
		{"end fast forward", []byte{0x03, 0x0E, 0x03, 0x05}, 0x00, nil},
		{"next track", []byte{0x03, 0x0E, 0x01, 0, 0, 0, 2}, 0x00, []string{"next"}},
		{"previous track", []byte{0x03, 0x0E, 0x01, 0, 0, 0, 0}, 0x00, []string{"previous"}},
		{"current track", []byte{0x03, 0x0E, 0x01, 0, 0, 0, 1}, 0x00, nil},
		{"track out of reach", []byte{0x03, 0x0E, 0x01, 0, 0, 0, 3}, 0x04, nil},
		{"seek ms", []byte{0x03, 0x0E, 0x00, 0, 0, 0x10, 0}, 0x02, nil},
		{"seek s", []byte{0x03, 0x0E, 0x0F, 0, 0x10}, 0x02, nil},
		{"chapter", []byte{0x03, 0x0E, 0x02, 0, 0, 0, 0, 0, 1}, 0x02, nil},
		{"volume", []byte{0x03, 0x0E, 0x04, 0x00, 0x80}, 0x00, nil},
		{"volume, restore on exit", []byte{0x03, 0x0E, 0x04, 0x00, 0x80, 0x01}, 0x00, nil},
		{"absolute volume", []byte{0x03, 0x0E, 0x10, 0x00, 0x80, 0x80}, 0x00, nil},
		{"equalizer 0", []byte{0x03, 0x0E, 0x06, 0, 0, 0, 0, 0x00}, 0x00, nil},
		{"equalizer 1", []byte{0x03, 0x0E, 0x06, 0, 0, 0, 1, 0x00}, 0x04, nil},
		{"shuffle", []byte{0x03, 0x0E, 0x07, 0x01, 0x00}, 0x02, nil},
		{"repeat", []byte{0x03, 0x0E, 0x08, 0x01, 0x00}, 0x02, nil},
		{"date", []byte{0x03, 0x0E, 0x09, 0x07, 0xEA, 12, 22, 19, 30}, 0x02, nil},
		{"sound check", []byte{0x03, 0x0E, 0x0D, 0x01, 0x00}, 0x02, nil},
		{"unknown state", []byte{0x03, 0x0E, 0x11, 0x00}, 0x04, nil},
		{"select next track", []byte{0x03, 0x11, 0, 0, 0, 2}, 0x00, []string{"next"}},
		{"select previous track", []byte{0x03, 0x11, 0, 0, 0, 0}, 0x00, []string{"previous"}},
		{"select track out of reach", []byte{0x03, 0x11, 0, 0, 0, 3}, 0x04, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := playing(t)
				st.SetTrack(player.Track{Title: "Second"})
				hu := serve(t, st)
				hu.send(hostReport(pkt(tt.req...)))
				hu.expect(0x03, 0x00, tt.status, tt.req[1])
				if got := hu.rec.Calls(); !slices.Equal(got, tt.calls) {
					t.Errorf("phone commands = %v, want %v", got, tt.calls)
				}
			})
		})
	}
}

// A phone command is answered with success at once and runs after the
// answer (see TestSlowPhoneDoesNotDelayAnswers); a failure is counted.
func TestDisplayRemoteControlFailureIsCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.rec.fail = errors.New("no phone")
		hu.send(hostReport(pkt(0x03, 0x0E, 0x03, 0x01)))
		hu.expect(0x03, 0x00, 0x00, 0x0E)
		synctest.Wait()
		if h := st.Snapshot().HeadUnit; h.ControlsFailed != 1 || h.LastControl != "play" {
			t.Errorf("session facts = %+v, want one failed play", h)
		}
	})
}

// After IDPS every packet carries a transaction ID, and the answer repeats it.
func TestDisplayRemoteWithTransactionIDs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hu := serve(t, playing(t))
		hu.send(hostReport(pkt(0x00, 0x38, 0x00, 0x00)))
		hu.expect(0x00, 0x02, 0x00, 0x00, 0x00, 0x38)
		hu.send(hostReport(pkt(trx(5, 0x03, 0x0E, 0x03, 0x01)...)))
		hu.expect(trx(5, 0x03, 0x00, 0x00, 0x0E)...)
		hu.send(hostReport(pkt(trx(6, 0x03, 0x0E, 0x04, 0x00, 0x80, 0x01)...)))
		hu.expect(trx(6, 0x03, 0x00, 0x00, 0x0E)...)
		hu.send(hostReport(pkt(trx(7, 0x03, 0x12, 0x05, 0, 0, 0, 0, 0, 0)...)))
		hu.expect(trx(7, 0x03, 0x13, 0x05, 'S', 'o', 'n', 'g', 0x00)...)
		if got := hu.rec.Calls(); !slices.Equal(got, []string{"play"}) {
			t.Errorf("phone commands = %v, want [play]", got)
		}
	})
}

// RemoteEventNotification (0x09) reports changes from the moment the head
// unit asks, every 500 ms, as Rockbox iap-core.c (iap_periodic) does:
// position in ms (event 0x00) and s (0x0F), track index (0x01), play status
// (0x03). GetRemoteEventStatus returns the events sent since it was last
// asked.
func TestDisplayRemoteEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.send(hostReport(pkt(0x03, 0x08, 0x00, 0x00, 0x80, 0x0B)))
		hu.expect(0x03, 0x00, 0x00, 0x08)

		// Paused until now, so the first event is the position at 500 ms.
		st.SetStatus(player.StatusPlaying)
		hu.expect(0x03, 0x09, 0x00, 0x00, 0x00, 0x77, 0x24) // 30500 ms
		hu.expect(0x03, 0x09, 0x03, 0x01)                   // playing
		hu.expect(0x03, 0x09, 0x00, 0x00, 0x00, 0x79, 0x18) // 31000 ms
		hu.expect(0x03, 0x09, 0x0F, 0x00, 0x1F)             // 31 s
		hu.send(hostReport(pkt(0x03, 0x0A)))
		hu.expect(0x03, 0x0B, 0x00, 0x00, 0x80, 0x09)

		st.SetStatus(player.StatusPaused)
		hu.expect(0x03, 0x09, 0x03, 0x02)
		st.SetTrack(player.Track{Title: "Next"})
		hu.expect(0x03, 0x09, 0x00, 0, 0, 0, 0)
		hu.expect(0x03, 0x09, 0x0F, 0, 0)
		hu.expect(0x03, 0x09, 0x01, 0, 0, 0, 1)

		hu.send(hostReport(pkt(0x03, 0x08, 0, 0, 0, 0)))
		hu.expect(0x03, 0x00, 0x00, 0x08)
		st.SetStatus(player.StatusPlaying)
		hu.expectSilence(2 * time.Second)
	})
}

// In car tests 2 to 4 the Jaguar sent its sample rates after the challenge
// and 56 s before its signature. They get no reply and start no second
// announcement; the running one goes on until the AccAck, and no new track
// is announced after it.
func TestJaguarUnaskedSampleRates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.jaguarAuthentication()
		hu.send(hostReport(pkt(append([]byte{0x0A, 0x03}, rates...)...)))
		hu.expectSilence(499 * time.Millisecond)
		hu.expect(announcement...)
		hu.send(hostReport(pkt(rateAck...)))
		time.Sleep(56 * time.Second)
		hu.send(hostReport(pkt(signature...)))
		hu.expect(0x00, 0x19, 0x00)
		if got := digitalAudio(st); got != "accepted" {
			t.Fatalf("digital audio = %q, want accepted", got)
		}
		st.SetTrack(player.Track{Title: "Second"})
		hu.expectSilence(time.Minute)
	})
}

// Display Remote play waits for the phone's media player like the Extended
// Remote's, and its pause drops a waiting play.
func TestDisplayRemotePlayWaitsForThePhone(t *testing.T) {
	for _, tt := range []struct {
		name          string
		reqs          [][]byte
		before, after []string // calls before and after the player connects
	}{
		{"play", [][]byte{{0x03, 0x0E, 0x03, 0x01}}, nil, []string{"play"}},
		{"play, then pause", [][]byte{{0x03, 0x0E, 0x03, 0x01}, {0x03, 0x0E, 0x03, 0x02}}, []string{"pause"}, []string{"pause"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := player.New()
				hu := serve(t, st)
				for _, req := range tt.reqs {
					hu.send(hostReport(pkt(req...)))
					hu.expect(0x03, 0x00, 0x00, 0x0E)
				}
				if got := hu.rec.Calls(); !slices.Equal(got, tt.before) {
					t.Fatalf("calls without a media player = %v, want %v", got, tt.before)
				}
				st.SetPlayerConnected(true)
				time.Sleep(time.Second)
				if got := hu.rec.Calls(); !slices.Equal(got, tt.after) {
					t.Fatalf("calls = %v, want %v", got, tt.after)
				}
			})
		})
	}
}

// Display Remote track names without track data are placeholders too (see
// TestNoTrackDataGivesPlaceholders).
func TestDisplayRemoteNamesWithoutTrackData(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hu := serve(t, player.New())
		for _, tt := range []struct {
			infoType byte
			want     []byte
		}{
			{0x00, []byte{0, 0, 0, 0, 0x00, 0x36, 0xEE, 0x80, 0, 0}}, // caps: an hour
			{0x02, []byte("Bluetooth\x00")},
			{0x03, []byte("Bluetooth\x00")},
			{0x04, []byte("Bluetooth\x00")},
			{0x05, []byte("JaguarConnect\x00")},
		} {
			hu.send(hostReport(pkt(0x03, 0x12, tt.infoType, 0, 0, 0, 0, 0, 0)))
			hu.expect(slices.Concat([]byte{0x03, 0x13, tt.infoType}, tt.want)...)
		}
	})
}

// The Display Remote shows the car's play as the Extended Remote does
// (TestPlayIsShownBeforeThePhoneIsThere): playing, the placeholder hour,
// the position from the play, at index 0, and a play status event.
func TestDisplayRemoteShowsTheCarsPlay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hu := serve(t, player.New())
		hu.send(hostReport(pkt(0x03, 0x08, 0x00, 0x00, 0x00, 0x08))) // play status events
		hu.expect(0x03, 0x00, 0x00, 0x08)
		hu.send(hostReport(pkt(0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x28)
		hu.expect(0x03, 0x09, 0x03, 0x01) // playing
		time.Sleep(1500 * time.Millisecond)
		hu.send(hostReport(pkt(0x03, 0x0F)))
		hu.expect(0x03, 0x10, 0x01, 0, 0, 0, 0, 0x00, 0x36, 0xEE, 0x80, 0, 0, 0x07, 0xD0)
	})
}
