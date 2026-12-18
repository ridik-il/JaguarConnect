package iap_test

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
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

func TestRunDeviceReopensAfterCloseAndTraces(t *testing.T) {
	st := player.New()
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
		acc.Write(report(pkt(0x04, 0x00, 0x1E)))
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
	if !strings.Contains(string(data), "< 01 00 55 03 04 00 1E") || !strings.Contains(string(data), "> 01 00 55 07 04 00 1F") {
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
	st := player.New()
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
	st := player.New()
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

// Traces are bounded to 64 MiB in total: the newest 4 files of at most
// 16 MiB each. Older files are removed when a session starts.
func TestTraceDirectoryKeepsNewestFour(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"20250101T000000.000Z", "20250102T000000.000Z", "20250103T000000.000Z", "20250104T000000.000Z", "20250105T000000.000Z"} {
		if err := os.WriteFile(filepath.Join(dir, "iap-"+name+".trace"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	st := player.New()
	ctx, cancel := context.WithCancel(context.Background())
	opened := make(chan net.Conn, 1)
	open := func() (io.ReadWriteCloser, error) {
		select {
		case <-opened:
			<-ctx.Done()
			return nil, ctx.Err()
		default:
		}
		ipodEnd, accEnd := net.Pipe()
		opened <- accEnd
		return ipodEnd, nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		iap.RunDevice(ctx, open, dir, st, &recorder{st: st})
	}()
	waitFor(t, "device open", func() bool { return st.Snapshot().Link.DeviceOpen })
	cancel()
	<-done

	files, _ := filepath.Glob(filepath.Join(dir, "iap-*.trace"))
	if len(files) != 4 {
		t.Fatalf("trace files = %v, want 4", files)
	}
	if strings.Contains(strings.Join(files, " "), "20250102") {
		t.Fatalf("old traces kept: %v", files)
	}
}
