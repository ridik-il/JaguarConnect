package bluez_test

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/ridik-il/JaguarConnect/internal/bluez"
	"github.com/ridik-il/JaguarConnect/internal/fakebluez"
	"github.com/ridik-il/JaguarConnect/internal/player"
)

const playerPath = dbus.ObjectPath("/org/bluez/hci0/dev_00_11_22_33_44_55/player0")

var song = player.Track{Title: "Bohemian Rhapsody", Artist: "Queen", Album: "A Night at the Opera", Duration: 354 * time.Second}

// env is a private bus with a fake bluetoothd on it.
type env struct {
	bus  *fakebluez.Bus
	fake *fakebluez.Fake
}

func newEnv(t *testing.T) *env {
	t.Helper()
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		t.Skip("dbus-daemon not installed")
	}
	bus, err := fakebluez.StartBus(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bus.Close() })
	return &env{bus: bus, fake: startFake(t, bus.Addr)}
}

func startFake(t *testing.T, addr string) *fakebluez.Fake {
	t.Helper()
	conn, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	fake, err := fakebluez.Start(conn)
	if err != nil {
		t.Fatal(err)
	}
	return fake
}

// runClient starts a client on a fresh state and stops it when the test ends.
func (e *env) runClient(t *testing.T) (*bluez.Client, *player.State) {
	t.Helper()
	st := player.New()
	c := bluez.NewClient(func() (*dbus.Conn, error) { return dbus.Connect(e.bus.Addr) }, st)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return c, st
}

// eventually fails the test if cond does not hold within two seconds.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	waitFor(t, 2*time.Second, what, cond)
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestClientSyncsExistingPlayerOnStart(t *testing.T) {
	e := newEnv(t)
	if err := e.fake.AddPlayer(playerPath, song, player.StatusPlaying); err != nil {
		t.Fatal(err)
	}

	_, st := e.runClient(t)

	eventually(t, "initial sync", func() bool {
		s := st.Snapshot()
		return s.PlayerConnected && s.Track == song && s.Status == player.StatusPlaying
	})
}

func TestClientFollowsPropertyChanges(t *testing.T) {
	e := newEnv(t)
	if err := e.fake.AddPlayer(playerPath, song, player.StatusPaused); err != nil {
		t.Fatal(err)
	}
	_, st := e.runClient(t)
	eventually(t, "initial sync", func() bool { return st.Snapshot().Track == song })

	tests := []struct {
		name  string
		track player.Track
	}{
		{"emoji", player.Track{Title: "Happy 😀🎶", Artist: "Pharrell 👨🏾‍🎤", Album: "G I R L", Duration: 233 * time.Second}},
		{"cjk", player.Track{Title: "夜に駆ける", Artist: "YOASOBI", Album: "THE BOOK", Duration: 261 * time.Second}},
		{"hangul and accents", player.Track{Title: "Dynamite 다이너마이트", Artist: "BTS", Album: "Beyoncé — Café"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := e.fake.SetProperty(playerPath, "Track", fakebluez.TrackDict(tt.track)); err != nil {
				t.Fatal(err)
			}
			eventually(t, "track "+tt.track.Title, func() bool { return st.Snapshot().Track == tt.track })
		})
	}

	e.fake.SetProperty(playerPath, "Position", uint32(90_000))
	e.fake.SetProperty(playerPath, "Status", "paused")
	eventually(t, "position 90s", func() bool { return st.Snapshot().Position == 90*time.Second })

	e.fake.SetProperty(playerPath, "Status", "forward-seek")
	eventually(t, "seek counts as playing", func() bool { return st.Snapshot().Status == player.StatusPlaying })
}

func TestClientSkipsMalformedValues(t *testing.T) {
	e := newEnv(t)
	if err := e.fake.AddPlayer(playerPath, song, player.StatusPlaying); err != nil {
		t.Fatal(err)
	}
	_, st := e.runClient(t)
	eventually(t, "initial sync", func() bool { return st.Snapshot().Track == song })

	// Wrong types for whole properties are ignored.
	e.fake.SetProperty(playerPath, "Track", "not a dict")
	e.fake.SetProperty(playerPath, "Status", uint32(7))
	e.fake.SetProperty(playerPath, "Status", "warp-speed")
	e.fake.SetProperty(playerPath, "Position", "ten seconds")

	// In a Track dict, bad fields are dropped and good ones kept.
	e.fake.SetProperty(playerPath, "Track", map[string]dbus.Variant{
		"Title":    dbus.MakeVariant("Good title"),
		"Artist":   dbus.MakeVariant(int32(42)),
		"Album":    dbus.MakeVariant([]byte("bytes")),
		"Duration": dbus.MakeVariant("long"),
	})
	want := player.Track{Title: "Good title"}
	eventually(t, "partial track", func() bool { return st.Snapshot().Track == want })

	s := st.Snapshot()
	if s.Status != player.StatusPlaying || !s.PlayerConnected {
		t.Fatalf("state after malformed values = %+v, want still playing and connected", s)
	}
	var logged int
	for _, ev := range st.Events() {
		if strings.HasPrefix(ev.Message, "ignoring ") {
			logged++
		}
	}
	if logged != 7 {
		t.Fatalf("logged %d ignored values, want 7", logged)
	}
}

func TestClientFollowsPlayerLifecycle(t *testing.T) {
	e := newEnv(t)
	if err := e.fake.AddPlayer(playerPath, song, player.StatusPlaying); err != nil {
		t.Fatal(err)
	}
	_, st := e.runClient(t)
	eventually(t, "initial sync", func() bool { return st.Snapshot().PlayerConnected })

	e.fake.Remove(playerPath)
	eventually(t, "player gone", func() bool {
		s := st.Snapshot()
		return !s.PlayerConnected && s.Track == (player.Track{})
	})

	// The phone reconnects with a new player object.
	other := dbus.ObjectPath("/org/bluez/hci0/dev_00_11_22_33_44_55/player1")
	e.fake.AddPlayer(other, song, player.StatusPaused)
	eventually(t, "player back", func() bool {
		s := st.Snapshot()
		return s.PlayerConnected && s.Track == song && s.Status == player.StatusPaused
	})

	// bluetoothd exits, then a new instance comes up with the player.
	e.fake.Close()
	eventually(t, "bluetoothd gone", func() bool { return !st.Snapshot().PlayerConnected })
	fake2 := startFake(t, e.bus.Addr)
	fake2.AddPlayer(playerPath, song, player.StatusPlaying)
	eventually(t, "bluetoothd back", func() bool {
		s := st.Snapshot()
		return s.PlayerConnected && s.Status == player.StatusPlaying
	})
}

func TestClientCommandsReachPhone(t *testing.T) {
	e := newEnv(t)
	c, st := e.runClient(t)

	if err := c.Play(); !errors.Is(err, bluez.ErrNoPlayer) {
		t.Fatalf("Play without player: err = %v, want ErrNoPlayer", err)
	}

	next := player.Track{Title: "Next song", Artist: "Somebody"}
	e.fake.SetPlaylist([]player.Track{song, next})
	e.fake.AddPlayer(playerPath, song, player.StatusPaused)
	eventually(t, "player", func() bool { return st.Snapshot().PlayerConnected })

	for _, cmd := range []func() error{c.Play, c.Pause, c.Next, c.Previous} {
		if err := cmd(); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"Play", "Pause", "Next", "Previous"}
	got := e.fake.Calls()
	if len(got) != len(want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != string(playerPath)+"."+want[i] {
			t.Fatalf("call %d = %s, want %s", i, got[i], want[i])
		}
	}

	// The fake phone changes track on Next; the change comes back as state.
	c.Next()
	eventually(t, "next track in state", func() bool { return st.Snapshot().Track == next })
}

func TestClientRedialsAfterBusLoss(t *testing.T) {
	e := newEnv(t)
	e.fake.AddPlayer(playerPath, song, player.StatusPlaying)

	var mu sync.Mutex
	addr := e.bus.Addr
	st := player.New()
	c := bluez.NewClient(func() (*dbus.Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		return dbus.Connect(addr)
	}, st)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	eventually(t, "initial sync", func() bool { return st.Snapshot().PlayerConnected })

	e.bus.Close()
	eventually(t, "disconnect seen", func() bool { return !st.Snapshot().PlayerConnected })

	e2 := newEnv(t)
	e2.fake.AddPlayer(playerPath, song, player.StatusPaused)
	mu.Lock()
	addr = e2.bus.Addr
	mu.Unlock()
	waitFor(t, 5*time.Second, "resync on new bus", func() bool {
		s := st.Snapshot()
		return s.PlayerConnected && s.Status == player.StatusPaused
	})
}

func TestClientRestartRestoresState(t *testing.T) {
	e := newEnv(t)
	e.fake.AddPlayer(playerPath, song, player.StatusPlaying)
	e.fake.SetProperty(playerPath, "Position", uint32(60_000))

	// First run, then a fresh process: new client, new state.
	_, st1 := e.runClient(t)
	eventually(t, "first run", func() bool { return st1.Snapshot().Track == song })
	_, st2 := e.runClient(t)
	eventually(t, "second run", func() bool {
		s := st2.Snapshot()
		return s.Track == song && s.Status == player.StatusPlaying && s.Position >= 60*time.Second
	})
}

const (
	phoneA = dbus.ObjectPath("/org/bluez/hci0/dev_AA_AA_AA_AA_AA_AA")
	phoneB = dbus.ObjectPath("/org/bluez/hci0/dev_BB_BB_BB_BB_BB_BB")
)

var (
	songA = player.Track{Title: "From A", Artist: "Phone A"}
	songB = player.Track{Title: "From B", Artist: "Phone B"}
)

func TestClientFollowsActiveA2DPSource(t *testing.T) {
	e := newEnv(t)
	e.fake.AddDevice(phoneA, true)
	e.fake.AddDevice(phoneB, true)
	e.fake.AddTransport(phoneA+"/fd0", phoneA, "idle")
	e.fake.AddTransport(phoneB+"/fd0", phoneB, "active")
	// A claims to be playing, but B is the device streaming audio.
	e.fake.AddPlayer(phoneA+"/player0", songA, player.StatusPlaying)
	e.fake.AddPlayer(phoneB+"/player0", songB, player.StatusPaused)
	_, st := e.runClient(t)
	eventually(t, "follows streaming source B", func() bool { return st.Snapshot().Track == songB })

	// Audio moves to A.
	e.fake.Set(phoneB+"/fd0", fakebluez.TransportIface, "State", "idle")
	e.fake.Set(phoneA+"/fd0", fakebluez.TransportIface, "State", "active")
	eventually(t, "follows A", func() bool { return st.Snapshot().Track == songA })
}

func TestStalePlayerCannotOverwriteState(t *testing.T) {
	e := newEnv(t)
	e.fake.AddDevice(phoneA, true)
	e.fake.AddDevice(phoneB, true)
	e.fake.AddTransport(phoneB+"/fd0", phoneB, "active")
	e.fake.AddPlayer(phoneA+"/player0", songA, player.StatusPaused)
	e.fake.AddPlayer(phoneB+"/player0", songB, player.StatusPlaying)
	_, st := e.runClient(t)
	eventually(t, "follows B", func() bool { return st.Snapshot().Track == songB })

	// The old player keeps talking; then the current one changes. Signals
	// arrive in order, so once B's change is seen, A's has been handled.
	e.fake.SetProperty(phoneA+"/player0", "Track", fakebluez.TrackDict(player.Track{Title: "stale"}))
	e.fake.SetProperty(phoneA+"/player0", "Status", "stopped")
	marker := player.Track{Title: "B again"}
	e.fake.SetProperty(phoneB+"/player0", "Track", fakebluez.TrackDict(marker))
	eventually(t, "B's change", func() bool { return st.Snapshot().Track == marker })
	if s := st.Snapshot(); s.Status != player.StatusPlaying {
		t.Fatalf("status = %s; the stale player overwrote it", s.Status)
	}

	// B is replaced by a new player object; a late signal from the removed
	// object must not land either.
	e.fake.Remove(phoneB + "/player0")
	e.fake.AddPlayer(phoneB+"/player1", songB, player.StatusPlaying)
	eventually(t, "new player", func() bool { return st.Snapshot().Track == songB })
	e.fake.SetProperty(phoneB+"/player0", "Track", fakebluez.TrackDict(player.Track{Title: "ghost"}))
	e.fake.SetProperty(phoneB+"/player1", "Position", uint32(5000))
	eventually(t, "position from new player", func() bool { return st.Snapshot().Position >= 5*time.Second })
	if got := st.Snapshot().Track; got != songB {
		t.Fatalf("track = %+v, want %+v", got, songB)
	}
}

func TestInvalidatedTrackIsReRead(t *testing.T) {
	e := newEnv(t)
	e.fake.AddPlayer(playerPath, song, player.StatusPlaying)
	_, st := e.runClient(t)
	eventually(t, "initial sync", func() bool { return st.Snapshot().Track == song })

	e.fake.Invalidate(playerPath, "Track")
	eventually(t, "track cleared", func() bool { return st.Snapshot().Track == player.Track{} })
}

func TestRepeatedSongWithNewTrackNumberIsNewTrack(t *testing.T) {
	e := newEnv(t)
	first := player.Track{Title: "Loop", Artist: "X", Number: 3}
	e.fake.AddPlayer(playerPath, first, player.StatusPlaying)
	_, st := e.runClient(t)
	eventually(t, "initial sync", func() bool { return st.Snapshot().Track == first })
	index := st.Snapshot().Index

	again := player.Track{Title: "Loop", Artist: "X", Number: 4}
	e.fake.SetProperty(playerPath, "Track", fakebluez.TrackDict(again))
	eventually(t, "new track", func() bool { return st.Snapshot().Index == index+1 })
}

// TestPhoneReconnect covers the phone going away and coming back while the
// D-Bus connection stays up (bus loss is TestClientRedialsAfterBusLoss).
func TestPhoneReconnect(t *testing.T) {
	e := newEnv(t)
	e.fake.AddDevice(phoneA, true)
	e.fake.AddPlayer(phoneA+"/player0", songA, player.StatusPlaying)
	_, st := e.runClient(t)
	eventually(t, "connected", func() bool { return st.Snapshot().PlayerConnected })

	// Out of range: BlueZ marks the device disconnected and drops the player.
	e.fake.SetDeviceConnected(phoneA, false)
	e.fake.Remove(phoneA + "/player0")
	eventually(t, "disconnected", func() bool {
		s := st.Snapshot()
		return !s.PlayerConnected && s.Track == player.Track{}
	})

	e.fake.SetDeviceConnected(phoneA, true)
	e.fake.AddPlayer(phoneA+"/player0", songA, player.StatusPlaying)
	eventually(t, "reconnected", func() bool {
		s := st.Snapshot()
		return s.PlayerConnected && s.Track == songA && s.Status == player.StatusPlaying
	})
}

func TestMediaControlFallbackWithoutPlayer(t *testing.T) {
	e := newEnv(t)
	e.fake.AddDevice(phoneA, true)
	c, st := e.runClient(t)

	waitFor(t, 2*time.Second, "fallback ready", func() bool { return c.Next() == nil })
	if st.Snapshot().PlayerConnected {
		t.Fatal("a MediaControl1 is not a player")
	}
	if got := e.fake.Calls(); len(got) == 0 || got[len(got)-1] != string(phoneA)+".Next" {
		t.Fatalf("calls = %v, want MediaControl1 Next on %s", got, phoneA)
	}

	e.fake.SetDeviceConnected(phoneA, false)
	waitFor(t, 2*time.Second, "no fallback", func() bool { return errors.Is(c.Play(), bluez.ErrNoPlayer) })
}

// The phone switched apps: BlueZ 5.66 adds a second MediaPlayer1 for the
// same device, points MediaControl1.Player at it and never updates the old
// one again (profiles/audio/avrcp.c, avrcp_addressed_player_changed).
func TestClientFollowsAddressedPlayer(t *testing.T) {
	e := newEnv(t)
	e.fake.AddDevice(phoneA, true)
	e.fake.AddTransport(phoneA+"/fd0", phoneA, "active")
	e.fake.AddPlayer(phoneA+"/player0", songA, player.StatusPlaying)
	e.fake.Set(phoneA, fakebluez.ControlIface, "Player", phoneA+"/player0")
	_, st := e.runClient(t)
	eventually(t, "follows player0", func() bool { return st.Snapshot().Track == songA })

	e.fake.AddPlayer(phoneA+"/player1", songB, player.StatusPaused)
	e.fake.Set(phoneA, fakebluez.ControlIface, "Player", phoneA+"/player1")
	eventually(t, "follows player1", func() bool { return st.Snapshot().Track == songB })

	// Back to a player that already exists: only the Player property changes.
	e.fake.Set(phoneA, fakebluez.ControlIface, "Player", phoneA+"/player0")
	eventually(t, "follows player0 again", func() bool { return st.Snapshot().Track == songA })
}

// AVRCP sends 0xFFFFFFFF for a song length or position it does not know,
// and BlueZ 5.66 passes both on unchanged (avrcp_get_play_status_rsp,
// avrcp_playback_pos_changed).
func TestUnknownDurationAndPosition(t *testing.T) {
	e := newEnv(t)
	e.fake.AddPlayer(playerPath, song, player.StatusPaused)
	e.fake.SetProperty(playerPath, "Position", uint32(7000))
	_, st := e.runClient(t)
	eventually(t, "initial sync", func() bool { return st.Snapshot().Position == 7*time.Second })

	e.fake.SetProperty(playerPath, "Position", uint32(0xFFFFFFFF))
	live := fakebluez.TrackDict(player.Track{Title: "Live"})
	live["Duration"] = dbus.MakeVariant(uint32(0xFFFFFFFF))
	e.fake.SetProperty(playerPath, "Position", uint32(0xFFFFFFFF))
	e.fake.SetProperty(playerPath, "Track", live)
	e.fake.SetProperty(playerPath, "Position", uint32(0xFFFFFFFF))
	e.fake.SetProperty(playerPath, "Status", "stopped") // marks the end of the changes
	eventually(t, "all changes applied", func() bool { return st.Snapshot().Status == player.StatusStopped })
	if s := st.Snapshot(); s.Track != (player.Track{Title: "Live"}) || s.Position != 0 {
		t.Fatalf("track %+v at %v, want Live with unknown duration at 0", s.Track, s.Position)
	}
}

// A bluetoothd that owns its name but does not answer must not keep the
// client from stopping.
func TestClientStopsWhileBluetoothdHangs(t *testing.T) {
	if _, err := exec.LookPath("dbus-daemon"); err != nil {
		t.Skip("dbus-daemon not installed")
	}
	bus, err := fakebluez.StartBus(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bus.Close() })
	hung, err := dbus.Connect(bus.Addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hung.Close() })
	called := make(chan struct{}, 1)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	if err := hung.ExportMethodTable(map[string]any{
		"GetManagedObjects": func() *dbus.Error {
			called <- struct{}{}
			<-release
			return nil
		},
	}, "/", "org.freedesktop.DBus.ObjectManager"); err != nil {
		t.Fatal(err)
	}
	if _, err := hung.RequestName("org.bluez", dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}

	c := bluez.NewClient(func() (*dbus.Conn, error) { return dbus.Connect(bus.Addr) }, player.New())
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx)
	}()
	<-called
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run still blocked 2 s after cancel")
	}
}
