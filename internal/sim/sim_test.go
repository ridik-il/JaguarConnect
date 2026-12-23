package sim_test

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ridik-il/JaguarConnect/internal/headunit"
	"github.com/ridik-il/JaguarConnect/internal/player"
	"github.com/ridik-il/JaguarConnect/internal/sim"
)

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestEndToEnd drives the full path: simulated head-unit command -> iAP bytes
// -> iAP session -> BlueZ client -> private D-Bus -> fake MediaPlayer1 ->
// state -> iAP notification and responses -> head unit display decoded
// from bytes.
func TestEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		t.Skip("dbus-daemon not installed")
	}
	st := player.New()
	ctx, cancel := context.WithCancel(t.Context())
	s, err := sim.Start(ctx, st, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		s.Wait()
	}()
	hu := s.HeadUnit
	first, second := sim.Playlist[0], sim.Playlist[1]

	// The head unit starts playback as the Jaguar did, before the phone's
	// player is there; the phone is told to play once it is.
	waitFor(t, "display shows the first track", func() bool {
		d := hu.Display()
		return d.ExtendedMode && d.Title == first.Title && d.Artist == first.Artist && d.Album == first.Album &&
			d.Duration == first.Duration && d.State == "playing"
	})

	// The head unit authenticates and the two agree on the sample rate.
	waitFor(t, "digital audio negotiated", func() bool {
		return hu.Display().SampleRate == 44100 && st.Snapshot().HeadUnit.DigitalAudio == player.DigitalAudioAccepted
	})
	// The simulated head unit answers GetAccSampleRateCaps; then, as the
	// Jaguar did, it asks the version of each of its lingoes and offers its
	// rates unasked before it signs.
	var order []string
	for _, ev := range st.Events() {
		switch {
		case strings.HasPrefix(ev.Message, "iPod lingo "),
			strings.HasPrefix(ev.Message, "auth accessory-status"),
			strings.HasPrefix(ev.Message, "digital audio: requested"),
			strings.HasPrefix(ev.Message, "digital audio: head unit offers"):
			order = append(order, ev.Message)
		}
	}
	wantOrder := []string{
		"digital audio: head unit offers [32000 44100 48000] Hz",
		"iPod lingo 0x00 version 1.9", "iPod lingo 0x03 version 1.5",
		"iPod lingo 0x04 version 1.12", "iPod lingo 0x0a version 1.2",
		"digital audio: head unit offers [32000 44100 48000] Hz",
		"auth accessory-status accessory-to-ipod: sent passed (not verified)",
	}
	if !slices.Equal(order, wantOrder) {
		t.Errorf("events\n got %q\nwant %q", order, wantOrder)
	}

	if err := hu.Play(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "display shows playing", func() bool { return hu.Display().State == "playing" })
	waitFor(t, "position notifications arrive", func() bool {
		d := hu.Display()
		return d.Notifications > 0 && d.Position > 0
	})

	if err := hu.Next(); err != nil {
		t.Fatal(err)
	}
	// The Extended Remote list has 1000 tracks; each new one is at the next
	// index, from 500 for the phone's first.
	waitFor(t, "display shows the next track in CJK", func() bool {
		d := hu.Display()
		return d.Title == second.Title && d.Artist == second.Artist && d.Count == 1000 &&
			d.Index == int32((500+st.Snapshot().Index)%1000)
	})
	// Once acknowledged, the rate is not sent again, also not for a new track.
	announced := 0
	for _, ev := range st.Events() {
		if ev.Message == "iPod announced 44100 Hz" {
			announced++
		}
	}
	if announced != 1 {
		t.Errorf("rate announced %d times, want once", announced)
	}
	// The state the bridge holds and the head unit's view agree.
	if got := st.Snapshot().Track; got != second {
		t.Fatalf("player state track = %+v, want %+v", got, second)
	}

	if err := hu.Previous(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "back to the first track", func() bool { return hu.Display().Title == first.Title })
	if err := hu.Pause(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "paused", func() bool { return hu.Display().State == "paused" })

	// The same through Simple Remote button presses: which lingo the car's
	// steering-wheel buttons use is not known.
	press := func(b headunit.Button) {
		t.Helper()
		if err := hu.Press(b); err != nil {
			t.Fatal(err)
		}
	}
	press(headunit.ButtonPlayPause)
	waitFor(t, "button: playing", func() bool { return hu.Display().State == "playing" })
	press(headunit.ButtonNext)
	waitFor(t, "button: next track", func() bool { return hu.Display().Title == second.Title })
	press(headunit.ButtonPrevious)
	waitFor(t, "button: previous track", func() bool { return hu.Display().Title == first.Title })
	time.Sleep(time.Second) // a second toggle within 1 s is ignored
	press(headunit.ButtonPlayPause)
	waitFor(t, "button: paused", func() bool { return hu.Display().State == "paused" })

	calls := s.Fake.Calls()
	want := []string{"Play", "Play", "Next", "Previous", "Pause", "Play", "Next", "Previous", "Pause"}
	for i, c := range calls {
		calls[i] = c[len(c)-len(want[min(i, len(want)-1)]):]
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("phone got %v, want %v", s.Fake.Calls(), want)
	}
	if l := st.Snapshot().Link; !l.DeviceOpen || !l.IAPActive {
		t.Fatalf("link = %+v, want device open and iAP active", l)
	}
}
