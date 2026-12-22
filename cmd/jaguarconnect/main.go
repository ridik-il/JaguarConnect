// Command jaguarconnect bridges a phone's Bluetooth media player (BlueZ
// AVRCP) to a car head unit that expects an iPod on USB (iAP over
// ipod-gadget's /dev/iap0).
//
// Usage:
//
//	jaguarconnect [--iap-device /dev/iap0] [--http 127.0.0.1:8080] [--sim] [--trace-dir DIR]
//	jaguarconnect --version
//
// It logs to stderr and exits non-zero on a fatal error so systemd restarts
// it. Lost BlueZ players and a lost /dev/iap0 are retried internally.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"sync"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/ridik-il/JaguarConnect/internal/bluez"
	"github.com/ridik-il/JaguarConnect/internal/iap"
	"github.com/ridik-il/JaguarConnect/internal/player"
	"github.com/ridik-il/JaguarConnect/internal/sim"
	"github.com/ridik-il/JaguarConnect/internal/usblink"
	"github.com/ridik-il/JaguarConnect/internal/web"
)

func main() {
	device := flag.String("iap-device", "/dev/iap0", "ipod-gadget iAP character device")
	addr := flag.String("http", "127.0.0.1:8080", "address for the diagnostic web UI")
	simulate := flag.Bool("sim", false, "run with a fake BlueZ on a private D-Bus and a simulated head unit")
	traceDir := flag.String("trace-dir", "", "write iAP session traces to this existing directory")
	showVersion := flag.Bool("version", false, "print the build version and exit")
	flag.Parse()
	log.SetFlags(0) // journald adds timestamps

	info, _ := debug.ReadBuildInfo() // always present in a binary built with module support
	if *showVersion {
		fmt.Println(versionLine(info))
		return
	}
	log.Print(versionLine(info))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *device, *addr, *simulate, *traceDir); err != nil {
		log.Printf("fatal: %v", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, device, addr string, simulate bool, traceDir string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	// Deferred calls run in reverse: cancel first, then wait.
	var wg sync.WaitGroup
	defer wg.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	st := player.New()

	var handler http.Handler
	if simulate {
		s, err := sim.Start(ctx, st, traceDir)
		if err != nil {
			return fmt.Errorf("simulator: %w", err)
		}
		wg.Go(func() {
			<-ctx.Done()
			s.Wait()
		})
		handler = web.Handler(st, s.Client, s.HeadUnit)
		st.Logf("main", "simulation: generic iAP host, fake BlueZ on %s", s.Bus.Addr)
	} else {
		client := bluez.NewClient(func() (*dbus.Conn, error) { return dbus.ConnectSystemBus() }, st)
		wg.Go(func() { client.Run(ctx) })
		wg.Go(func() { iap.RunDevice(ctx, iap.OpenFile(device), traceDir, st, client) })
		paths := usblink.DefaultPaths
		paths.Device = device
		wg.Go(func() { usblink.Watch(ctx, st, paths, time.Second) })
		wg.Go(func() { usblink.WatchAudio(ctx, st, paths, 5*time.Second) })
		handler = web.Handler(st, client, nil)
	}

	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	context.AfterFunc(ctx, func() { _ = srv.Close() })
	st.Logf("main", "web UI on http://%s", ln.Addr())
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// versionLine identifies the build: module version and the VCS stamp the
// go command records (vcs.modified=false means a clean commit).
func versionLine(info *debug.BuildInfo) string {
	vcs := map[string]string{"vcs.revision": "unknown", "vcs.time": "unknown", "vcs.modified": "unknown"}
	for _, s := range info.Settings {
		if _, ok := vcs[s.Key]; ok {
			vcs[s.Key] = s.Value
		}
	}
	return fmt.Sprintf("jaguarconnect %s vcs.revision=%s vcs.time=%s vcs.modified=%s",
		info.Main.Version, vcs["vcs.revision"], vcs["vcs.time"], vcs["vcs.modified"])
}
