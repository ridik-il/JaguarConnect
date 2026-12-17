// Package sim runs the whole bridge on a development machine: a fake
// bluetoothd on a private D-Bus, the real BlueZ client and iAP session, and
// a generic iAP host simulator in place of the car (not a Jaguar model).
package sim

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/ridik-il/JaguarConnect/internal/bluez"
	"github.com/ridik-il/JaguarConnect/internal/fakebluez"
	"github.com/ridik-il/JaguarConnect/internal/headunit"
	"github.com/ridik-il/JaguarConnect/internal/iap"
	"github.com/ridik-il/JaguarConnect/internal/player"
)

// Phone is the simulated phone's device path.
const Phone = dbus.ObjectPath("/org/bluez/hci0/dev_00_00_5E_00_53_01")

// Playlist holds Unicode titles so the display path is exercised.
var Playlist = []player.Track{
	{Title: "Bohemian Rhapsody", Artist: "Queen", Album: "A Night at the Opera", Duration: 354 * time.Second, Number: 1},
	{Title: "夜に駆ける", Artist: "YOASOBI", Album: "THE BOOK", Duration: 261 * time.Second, Number: 2},
	{Title: "Happy 😀🎶", Artist: "Pharrell Williams", Album: "G I R L", Duration: 233 * time.Second, Number: 3},
	{Title: "Dynamite 다이너마이트", Artist: "BTS", Album: "BE", Duration: 199 * time.Second, Number: 4},
}

// Sim is a running simulation.
type Sim struct {
	Bus      *fakebluez.Bus
	Fake     *fakebluez.Fake
	Client   *bluez.Client
	HeadUnit *headunit.HeadUnit

	wg sync.WaitGroup
}

// Start launches the simulation; it stops when ctx ends. Call Wait after
// that to release the bus.
func Start(ctx context.Context, st *player.State, traceDir string) (*Sim, error) {
	bus, err := fakebluez.StartBus(ctx)
	if err != nil {
		return nil, err
	}
	conn, fake, err := startPhone(bus.Addr)
	if err != nil {
		_ = bus.Close()
		return nil, err
	}

	s := &Sim{Bus: bus, Fake: fake}
	s.Client = bluez.NewClient(func() (*dbus.Conn, error) { return dbus.Connect(bus.Addr) }, st)
	s.wg.Go(func() { s.Client.Run(ctx) })

	ipodEnd, carEnd := net.Pipe()
	s.HeadUnit = headunit.New(carEnd, st)
	opened := false
	open := func() (io.ReadWriteCloser, error) {
		if opened {
			// The simulated car is wired once; wait for shutdown.
			<-ctx.Done()
			return nil, ctx.Err()
		}
		opened = true
		return ipodEnd, nil
	}
	s.wg.Go(func() { iap.RunDevice(ctx, open, traceDir, st, s.Client) })
	s.wg.Go(func() {
		if err := s.HeadUnit.Run(ctx); ctx.Err() == nil {
			st.Logf("headunit", "stopped: %v", err)
		}
	})
	context.AfterFunc(ctx, func() {
		_ = carEnd.Close()
		_ = conn.Close()
	})
	s.wg.Go(func() {
		if err := s.HeadUnit.Start(); err != nil {
			st.Logf("headunit", "start: %v", err)
			return
		}
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := s.HeadUnit.Poll(); err != nil && ctx.Err() == nil {
					st.Logf("headunit", "poll: %v", err)
				}
			}
		}
	})
	return s, nil
}

// Wait waits for the simulation to stop after ctx ended and stops the bus.
func (s *Sim) Wait() {
	s.wg.Wait()
	_ = s.Bus.Close()
}

// startPhone connects to the bus and creates the fake phone: a connected
// device streaming A2DP, with a paused player.
func startPhone(addr string) (*dbus.Conn, *fakebluez.Fake, error) {
	conn, err := dbus.Connect(addr)
	if err != nil {
		return nil, nil, err
	}
	fake, err := fakebluez.Start(conn)
	if err == nil {
		fake.SetPlaylist(Playlist)
		err = errors.Join(
			fake.AddDevice(Phone, true),
			fake.AddTransport(Phone+"/fd0", Phone, "active"),
			fake.AddPlayer(Phone+"/player0", Playlist[0], player.StatusPaused),
		)
	}
	if err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	return conn, fake, nil
}
