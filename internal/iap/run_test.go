package iap_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ridik-il/JaguarConnect/internal/iap"
	"github.com/ridik-il/JaguarConnect/internal/player"
)

// noLeaks fails the test if goroutines from package iap are still running
// shortly after the test's work ended.
func noLeaks(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		buf := make([]byte, 1<<20)
		stacks := string(buf[:runtime.Stack(buf, true)])
		if !strings.Contains(stacks, "JaguarConnect/internal/iap.") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("iap goroutines still running:\n%s", stacks)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// withPhone is a state with the phone's media player connected: the iPod is
// presented to the head unit at once.
func withPhone() *player.State {
	st := player.New()
	st.SetPlayerConnected(true)
	return st
}

func TestRunDeviceReopensAfterCloseAndTraces(t *testing.T) {
	st := withPhone()
	dir := t.TempDir()
	heads := make(chan net.Conn, 2)
	opens := 0
	open := func() (io.ReadWriteCloser, error) {
		opens++
		if opens > 2 {
			return nil, errors.New("no more devices")
		}
		ipodEnd, accEnd := net.Pipe()
		heads <- accEnd
		return ipodEnd, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		iap.RunDevice(ctx, open, dir, st, &recorder{st: st})
	}()

	for range 2 {
		acc := <-heads
		waitFor(t, "device open", func() bool { return st.Snapshot().Link.DeviceOpen })
		acc.Write(hostReport(pkt(0x04, 0x00, 0x1E)))
		acc.Read(make([]byte, 64))
		acc.Close() // head unit gone: the session ends and the loop reopens
		waitFor(t, "device closed", func() bool { return !st.Snapshot().Link.DeviceOpen })
	}
	cancel()
	<-done
	noLeaks(t)

	files, _ := filepath.Glob(filepath.Join(dir, "iap-*.trace"))
	if len(files) != 2 {
		t.Fatalf("trace files = %v, want 2", files)
	}
	data, _ := os.ReadFile(files[0])
	if !strings.Contains(string(data), "< 05 00 55 03 04 00 1E") || !strings.Contains(string(data), "> 01 00 55 07 04 00 1F") {
		t.Fatalf("trace does not hold the exchange:\n%s", data)
	}
}

// TestCancelInterruptsBlockedRead uses a FIFO opened through the production
// opener: a real file whose Read blocks, like /dev/iap0 with no head unit.
func TestCancelInterruptsBlockedRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "iap0")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	st := withPhone()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		iap.RunDevice(ctx, iap.OpenFile(path), "", st, &recorder{st: st})
	}()
	waitFor(t, "device open", func() bool { return st.Snapshot().Link.DeviceOpen })

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunDevice still blocked after cancel")
	}
	if st.Snapshot().Link.DeviceOpen {
		t.Fatal("device still marked open")
	}
	noLeaks(t)
}

func TestRunDeviceRetriesMissingDevice(t *testing.T) {
	st := withPhone()
	path := filepath.Join(t.TempDir(), "iap0")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		iap.RunDevice(ctx, iap.OpenFile(path), "", st, &recorder{st: st})
	}()

	waitFor(t, "open failure logged", func() bool { return logged(st, "open device") })
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	waitFor(t, "device open after it appears", func() bool { return st.Snapshot().Link.DeviceOpen })
	cancel()
	<-done
	noLeaks(t)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// traceSession runs one device session with trace directory dir and returns
// the traces left there. With exchange set the host sends one report.
func traceSession(t *testing.T, dir string, exchange bool) []string {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ipodEnd, accEnd := net.Pipe()
	opened := false
	open := func() (io.ReadWriteCloser, error) {
		if opened {
			return nil, errors.New("no more devices")
		}
		opened = true
		return ipodEnd, nil
	}
	st := withPhone()
	done := make(chan struct{})
	go func() {
		defer close(done)
		iap.RunDevice(ctx, open, dir, st, &recorder{st: st})
	}()
	waitFor(t, "device open", func() bool { return st.Snapshot().Link.DeviceOpen })
	if exchange {
		accEnd.Write(hostReport(pkt(0x04, 0x00, 0x1E)))
		accEnd.Read(make([]byte, 64))
	}
	cancel()
	<-done
	files, _ := filepath.Glob(filepath.Join(dir, "iap-*.trace"))
	return files
}

// oldTrace writes a trace of the given size (sparse) from an earlier session.
func oldTrace(t *testing.T, dir, name string, size int64) {
	t.Helper()
	path := filepath.Join(dir, "iap-"+name+".trace")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
}

// The first trace from a car must survive many ignition cycles.
func TestSmallTracesSurviveManySessions(t *testing.T) {
	dir := t.TempDir()
	for i := range 50 {
		oldTrace(t, dir, fmt.Sprintf("20251222T10%02d00.000Z", i), 100<<10)
	}
	if files := traceSession(t, dir, true); len(files) != 51 {
		t.Fatalf("%d traces left, want all 50 old ones and the new one", len(files))
	}
}

// All traces together stay within 64 MiB, the new one at its full 16 MiB
// included. The Pi has no battery-backed clock, so after a power cut the new
// trace can sort before the existing ones; it must still be kept.
func TestTracesStayWithinTotalLimit(t *testing.T) {
	dir := t.TempDir()
	for day := 1; day <= 5; day++ {
		oldTrace(t, dir, fmt.Sprintf("2099010%dT000000.000Z", day), 16<<20)
	}
	files := traceSession(t, dir, true)
	if len(files) != 4 || strings.Contains(files[0], "iap-2099") || !strings.Contains(files[1], "iap-20990103") {
		t.Fatalf("traces = %v, want the new one and the newest three", files)
	}
}

// systemd restarts the app every two seconds when it fails; without a head
// unit such a loop must not fill the directory with empty files.
func TestNoTraceWithoutAHostReport(t *testing.T) {
	if files := traceSession(t, t.TempDir(), false); len(files) != 0 {
		t.Fatalf("traces = %v, want none", files)
	}
}

// Near-empty traces count as the 4 KiB each takes on the card, which bounds
// their number too.
func TestNumberOfTinyTracesIsBounded(t *testing.T) {
	const limit = 48 << 20 / 4096 // next to a new trace's 16 MiB
	dir := t.TempDir()
	for i := range limit + 10 {
		oldTrace(t, dir, fmt.Sprintf("20250101T00%07d.000Z", i), 100)
	}
	if files := traceSession(t, dir, true); len(files) != limit+1 {
		t.Fatalf("%d traces left, want %d", len(files), limit+1)
	}
}

// Opening /dev/iap0 presents the iPod to the head unit. The Jaguar tried to
// play at once, and failed while the phone was not connected yet, so the
// device is opened only once the phone's media player is there, or after
// 60 s without it. The same holds when the device is opened again.
func TestIPodIsPresentedOnceThePhoneIsThere(t *testing.T) {
	for _, tt := range []struct {
		name     string
		phoneAt  time.Duration // 0: never
		openedAt time.Duration
		reason   string
	}{
		{"phone after 10 s", 10 * time.Second, 10 * time.Second, "presenting the iPod: phone connected"},
		{"no phone", 0, 60 * time.Second, "presenting the iPod: no phone after 1m0s"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := player.New()
				start := time.Now()
				var opens []time.Duration
				open := func() (io.ReadWriteCloser, error) {
					opens = append(opens, time.Since(start))
					ipodEnd, accEnd := net.Pipe()
					t.Cleanup(func() { accEnd.Close() })
					return ipodEnd, nil
				}
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() {
					defer close(done)
					iap.RunDevice(ctx, open, "", st, &recorder{st: st})
				}()
				if tt.phoneAt > 0 {
					time.Sleep(tt.phoneAt)
					st.SetPlayerConnected(true)
				}
				time.Sleep(time.Minute + time.Second)
				cancel()
				<-done
				if len(opens) != 1 || opens[0].Round(time.Second) != tt.openedAt {
					t.Fatalf("opened at %v, want once at %v", opens, tt.openedAt)
				}
				expectLogged(t, st, "waiting for the phone before presenting the iPod", tt.reason)
			})
		})
	}
}
