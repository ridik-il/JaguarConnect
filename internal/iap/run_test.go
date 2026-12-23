package iap_test

import (
	"bytes"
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
	st := player.New()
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

// Opening /dev/iap0 presents the iPod to the head unit. The first open waits
// until 15 s after boot, phone or not: the 2014 Jaguar XF offered its sample
// rates unasked only when the iPod appeared 14.9-15.5 s after boot, not at
// 10.9-11.1 s or 20.9-29.5 s (car tests 3 and 4). After a restart past 15 s
// it opens at once.
func TestDeviceIsPresentedFifteenSecondsAfterBoot(t *testing.T) {
	for _, tt := range []struct {
		name   string
		boot   time.Duration // time since boot when RunDevice starts
		wantAt time.Duration
	}{
		{"early start waits", 10 * time.Second, 5 * time.Second},
		{"restart after 15 s opens at once", time.Minute, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := player.New()
				start := time.Now()
				defer iap.SetSinceBoot(func() time.Duration { return tt.boot + time.Since(start) })()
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
				time.Sleep(time.Minute)
				cancel()
				<-done
				if len(opens) != 1 || opens[0] != tt.wantAt {
					t.Fatalf("opened at %v, want once at %v", opens, tt.wantAt)
				}
				want := fmt.Sprintf("device open, presenting at %.2f s after boot", (tt.boot + tt.wantAt).Seconds())
				if !logged(st, want) {
					t.Errorf("%q not logged", want)
				}
			})
		})
	}
}

// runDevice runs RunDevice on pipes, past the wait after boot. Each open
// sends a head unit for the new pipe on the returned channel.
func runDevice(t *testing.T, st *player.State) <-chan *headUnit {
	t.Helper()
	t.Cleanup(iap.SetSinceBoot(func() time.Duration { return time.Minute }))
	heads := make(chan *headUnit, 8)
	open := func() (io.ReadWriteCloser, error) {
		ipodEnd, accEnd := net.Pipe()
		heads <- &headUnit{t: t, conn: accEnd}
		return ipodEnd, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		iap.RunDevice(ctx, open, "", st, &recorder{st: st})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return heads
}

// requestDigitalAudioVersion sends RequestLingoProtocolVersion for the
// Digital Audio lingo and checks the reply, version 1.02. The Jaguar decides
// right after this reply: it offers its rates 22-29 ms later or not at all.
func (h *headUnit) requestDigitalAudioVersion() {
	h.t.Helper()
	h.send(hostReport(pkt(0x00, 0x0F, 0x0A)))
	h.expect(0x00, 0x10, 0x0A, 0x01, 0x02)
}

// slowPath plays the start of the Jaguar's slow path (car tests 3 and 4):
// identification, the challenge, the protocol version, and no rates and no
// AccAck.
func (h *headUnit) slowPath() {
	h.t.Helper()
	h.identify()
	h.requestDigitalAudioVersion()
}

// fastPath plays the start of the fast path: the AccAck, and the rates
// follow the reply.
func (h *headUnit) fastPath() {
	h.t.Helper()
	h.identify()
	h.send(hostReport(pkt(rateAck...)))
	h.requestDigitalAudioVersion()
	h.send(hostReport(pkt(append([]byte{0x0A, 0x03}, rates...)...)))
	h.expectQuiet() // the rates are taken in, without a reply
}

// skipAnnouncements reads the unacknowledged rate announcements until the
// iPod has been quiet for a second or closed the device.
func (h *headUnit) skipAnnouncements() {
	h.t.Helper()
	want := report(pkt(announcement...))
	buf := make([]byte, 1024)
	for {
		h.conn.SetReadDeadline(time.Now().Add(time.Second))
		n, err := h.conn.Read(buf)
		if err != nil {
			return
		}
		if !bytes.Equal(buf[:n], want) {
			h.t.Fatalf("got % X, want only rate announcements", buf[:n])
		}
	}
}

// expectClosed checks that the iPod closes the device within d. Rate
// announcements before that are skipped.
func (h *headUnit) expectClosed(d time.Duration) {
	h.t.Helper()
	h.conn.SetReadDeadline(time.Now().Add(d))
	want := report(pkt(announcement...))
	buf := make([]byte, 1024)
	for {
		n, err := h.conn.Read(buf)
		if err == io.EOF {
			return
		}
		if err != nil || !bytes.Equal(buf[:n], want) {
			h.t.Fatalf("read % X, %v; want the device closed (EOF)", buf[:n], err)
		}
	}
}

// expectNoOpen checks that the device is not opened again for d.
func expectNoOpen(t *testing.T, heads <-chan *headUnit, d time.Duration) {
	t.Helper()
	select {
	case <-heads:
		t.Fatal("device opened again")
	case <-time.After(d):
	}
}

// When the car has not offered its sample rates 2 s after the Digital Audio
// protocol version reply, it has taken the slow path. Closing /dev/iap0
// drops the USB pull-up (ipod_hid_dev_release), so the car sees the iPod
// unplugged; the reopen plugs it in again. One sweep of three gaps, then the
// iPod stays presented.
func TestSlowPathPresentsTheIPodAgainThreeTimes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		heads := runDevice(t, st)
		hu := <-heads
		for i, gap := range []int{15, 30, 45} {
			hu.slowPath()
			replied := time.Now()
			hu.expectClosed(3 * time.Second)
			if d := time.Since(replied); d < 2*time.Second || d > 2500*time.Millisecond {
				t.Fatalf("attempt %d: closed %v after the reply, want 2-2.5s", i+1, d)
			}
			closed := time.Now()
			hu = <-heads
			if d := time.Since(closed); d != time.Duration(gap)*time.Second {
				t.Fatalf("attempt %d: opened again after %v, want %ds", i+1, d, gap)
			}
			synctest.Wait() // RunDevice logs the gap after the open
			expectLogged(t, st, fmt.Sprintf("re-present attempt %d of 3: gap planned %d s, measured %d.00 s", i+1, gap, gap))
		}
		hu.slowPath()
		hu.skipAnnouncements()
		expectNoOpen(t, heads, 5*time.Minute)
		hu.expectQuiet()
		expectLogged(t, st, "re-present attempt 3 of 3: no sample rates followed")
	})
}

// The log tells whether the car offered its rates after a re-presentation.
// After that the iPod stays presented.
func TestRatesAfterARepresentationAreLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		heads := runDevice(t, st)
		hu := <-heads
		hu.slowPath()
		hu.expectClosed(3 * time.Second)
		hu = <-heads
		hu.fastPath()
		expectLogged(t, st, "re-present attempt 1 of 3: sample rates followed")
		hu.requestDigitalAudioVersion() // asked again, no rates this time
		expectNoOpen(t, heads, 5*time.Minute)
		hu.expectQuiet()
	})
}

// A car that offered its sample rates took the digital audio path. The iPod
// is not presented again, also when the car asks for the protocol version
// again without offering them.
func TestNoRepresentationAfterTheCarOfferedItsRates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		heads := runDevice(t, st)
		hu := <-heads
		hu.fastPath()
		expectNoOpen(t, heads, time.Minute)
		hu.requestDigitalAudioVersion()
		expectNoOpen(t, heads, time.Minute)
		hu.expectQuiet() // still the same session
	})
}

// Once the iPodUSB card streams, the iPod stays presented.
func TestNoRepresentationWhileAudioStreams(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		st.UpdateLink(func(l *player.Link) { l.AudioStreaming = true })
		heads := runDevice(t, st)
		hu := <-heads
		hu.slowPath()
		hu.skipAnnouncements()
		expectNoOpen(t, heads, time.Minute)
		hu.expectQuiet()
	})
}

// A head unit that identifies again starts over: the wait for its rates
// runs again.
func TestIdentifyingAgainWaitsForTheRatesAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.fastPath()
		hu.slowPath()
		hu.skipAnnouncements() // 20 s, past the 2 s wait
		expectLogged(t, st, "digital audio: no sample rates offered within 2s of the protocol version reply")
	})
}

// When the car's USB host goes away, the session ends and the device is
// opened again after a second: the next car session gets the rates wait and
// the re-present sweep from the start.
func TestHeadUnitDisconnectStartsAFreshPresentation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		setUDC(st, "configured")
		heads := runDevice(t, st)
		hu := <-heads
		hu.fastPath()
		setUDC(st, "not attached")
		hu.expectClosed(5 * time.Second)
		closed := time.Now()
		hu = <-heads
		if d := time.Since(closed); d != time.Second {
			t.Fatalf("opened again after %v, want 1s", d)
		}
		setUDC(st, "configured")
		hu.slowPath()
		hu.expectClosed(3 * time.Second) // presented again: a new sweep
		synctest.Wait()                  // RunDevice logs after the close
		expectLogged(t, st, "session ended: the head unit disconnected; reopening",
			"re-present attempt 1 of 3: closed for 15 s")
	})
}
