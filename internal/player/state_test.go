package player_test

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/ridik-il/JaguarConnect/internal/player"
)

func TestPositionFollowsPlayback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := player.New()
		st.SetTrack(player.Track{Title: "Song", Duration: 10 * time.Second})
		st.SetPosition(2 * time.Second)
		st.SetStatus(player.StatusPlaying)

		time.Sleep(3 * time.Second)
		if got := st.Snapshot().Position; got != 5*time.Second {
			t.Fatalf("playing: position = %v, want 5s", got)
		}

		st.SetStatus(player.StatusPaused)
		time.Sleep(4 * time.Second)
		if got := st.Snapshot().Position; got != 5*time.Second {
			t.Fatalf("paused: position = %v, want 5s", got)
		}

		st.SetStatus(player.StatusPlaying)
		time.Sleep(time.Minute)
		if got := st.Snapshot().Position; got != 10*time.Second {
			t.Fatalf("past end: position = %v, want capped at 10s", got)
		}
	})
}

func TestNewTrackResetsPositionAndBumpsIndex(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := player.New()
		st.SetTrack(player.Track{Title: "A", Artist: "X"})
		st.SetStatus(player.StatusPlaying)
		time.Sleep(30 * time.Second)
		first := st.Snapshot().Index

		// Duration arriving later for the same song is not a new track.
		st.SetTrack(player.Track{Title: "A", Artist: "X", Duration: time.Minute})
		if s := st.Snapshot(); s.Index != first || s.Position != 30*time.Second {
			t.Fatalf("duration update: index=%d pos=%v, want index=%d pos=30s", s.Index, s.Position, first)
		}

		st.SetTrack(player.Track{Title: "B", Artist: "X"})
		if s := st.Snapshot(); s.Index != first+1 || s.Position != 0 {
			t.Fatalf("new track: index=%d pos=%v, want index=%d pos=0", s.Index, s.Position, first+1)
		}
	})
}

func TestPlayerDisconnectClearsPlayback(t *testing.T) {
	st := player.New()
	st.SetPlayerConnected(true)
	st.SetTrack(player.Track{Title: "A", Duration: time.Minute})
	st.SetStatus(player.StatusPlaying)

	st.SetPlayerConnected(false)

	s := st.Snapshot()
	if s.PlayerConnected || s.Track != (player.Track{}) || s.Status != player.StatusStopped || s.Position != 0 {
		t.Fatalf("after disconnect: %+v, want empty stopped state", s)
	}
}

func TestEventLogKeepsNewestEvents(t *testing.T) {
	st := player.New()
	for i := range 150 {
		st.Logf("test", "event %d", i)
	}
	ev := st.Events()
	if len(ev) != 100 {
		t.Fatalf("len(events) = %d, want 100", len(ev))
	}
	if ev[0].Message != "event 50" || ev[99].Message != "event 149" || ev[99].Source != "test" {
		t.Fatalf("events = %q .. %q, want event 50 .. event 149", ev[0].Message, ev[99].Message)
	}
}

func TestSameMetadataWithNewTrackNumberIsNewTrack(t *testing.T) {
	st := player.New()
	st.SetTrack(player.Track{Title: "Loop", Number: 3})
	first := st.Snapshot().Index
	st.SetTrack(player.Track{Title: "Loop", Number: 4})
	if got := st.Snapshot().Index; got != first+1 {
		t.Fatalf("index = %d, want %d", got, first+1)
	}
}
