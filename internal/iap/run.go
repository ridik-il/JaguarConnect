package iap

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/oandrew/ipod/trace"
	"golang.org/x/sys/unix"

	"github.com/ridik-il/JaguarConnect/internal/player"
)

const (
	reopenDelay = time.Second
	// presentAt is the earliest time after boot at which the iPod is
	// presented. The 2014 Jaguar XF offered its sample rates unasked, and so
	// took the digital audio path, only when the iPod appeared 14.9-15.5 s
	// after boot; at 10.9-11.1 s and 20.9-29.5 s it did not (car tests 3 and
	// 4, twelve boots). [assumed: the window holds around 15.0 s.]
	presentAt = 15 * time.Second
	// Trace limits keep the SD card from filling: at most maxTraceBytes per
	// session file and maxTraceTotal for all of them.
	maxTraceBytes = 16 << 20
	maxTraceTotal = 64 << 20
)

// OpenFile returns an opener for a character device such as /dev/iap0.
// ipod-gadget implements poll for /dev/iap0, so the file goes through Go's
// poller and Close unblocks a pending Read.
func OpenFile(path string) func() (io.ReadWriteCloser, error) {
	return func() (io.ReadWriteCloser, error) {
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			return nil, err
		}
		rc, err := f.SyscallConn()
		if err != nil {
			return nil, err
		}
		return &gadgetFile{File: f, rc: rc}, nil
	}
}

// gadgetFile keeps read and write system calls on /dev/iap0 from
// overlapping. The driver takes one mutex for both and, in the non-blocking
// mode Go's poller uses, answers EAGAIN when the mutex is taken
// (ipod_hid.c, ipod_mutex_lock). Nothing wakes the poller after that, so a
// notification that met a read would wait, holding up every answer, until
// the head unit sent something else.
type gadgetFile struct {
	*os.File
	rc syscall.RawConn
	mu sync.Mutex
}

func (g *gadgetFile) Read(p []byte) (n int, err error) {
	cerr := g.rc.Read(func(fd uintptr) bool {
		g.mu.Lock()
		defer g.mu.Unlock()
		n, err = syscall.Read(int(fd), p)
		return err != syscall.EAGAIN
	})
	if err = cmp.Or(cerr, err); err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

// Write sends one report. The driver takes all of it or none.
func (g *gadgetFile) Write(p []byte) (n int, err error) {
	cerr := g.rc.Write(func(fd uintptr) bool {
		g.mu.Lock()
		defer g.mu.Unlock()
		n, err = syscall.Write(int(fd), p)
		return err != syscall.EAGAIN
	})
	if err = cmp.Or(cerr, err); err != nil {
		return 0, err
	}
	return n, nil
}

// representGaps are how long the device stays closed each time the head
// unit takes the slow path: one sweep per run, then the iPod stays
// presented. Closing /dev/iap0 drops the USB pull-up
// (ipod_hid_dev_release), so the head unit sees an unplug, and the reopen
// a new plug-in. [assumed: the head unit times the iPod from the port's
// return, as it seems to from its own power-up of the port; the gaps are
// a guess around the 15 s that worked after boot.]
var representGaps = []time.Duration{15 * time.Second, 30 * time.Second, 45 * time.Second}

// sinceBoot returns CLOCK_BOOTTIME, the clock of the kernel log's
// timestamps on a Pi, which never suspends.
var sinceBoot = func() time.Duration {
	var ts unix.Timespec
	_ = unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts) // fails only for an unknown clock
	return time.Duration(ts.Nano())
}

// RunDevice opens the device, serves iAP sessions on it and reopens it after
// it fails, until ctx ends. Opening presents the iPod to the head unit, so
// the first open waits until presentAt after boot, phone or not; after a
// restart past that it happens at once. With traceDir set, each session is
// recorded in oandrew/ipod's trace format; the directory must exist.
func RunDevice(ctx context.Context, open func() (io.ReadWriteCloser, error), traceDir string, st *player.State, ctl Controller) {
	if wait := presentAt - sinceBoot(); wait > 0 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
	failing := false
	attempt := 0           // re-presentations so far
	stay := false          // the head unit took the digital audio path
	var closedAt time.Time // when the device was closed for the last re-presentation
	sweep := len(representGaps)
	// decide hears whether the head unit offered its sample rates and says
	// whether to present the iPod again.
	decide := func(offered bool) bool {
		if attempt > 0 {
			what := "no sample rates followed"
			if offered {
				what = "sample rates followed"
			}
			st.Logf("iap", "re-present attempt %d of %d: %s", attempt, sweep, what)
		}
		snap := st.Snapshot()
		if offered || snap.HeadUnit.DigitalAudio == player.DigitalAudioAccepted || snap.Link.AudioStreaming {
			stay = true
		}
		return !stay && attempt < sweep
	}
	for {
		delay := reopenDelay
		rwc, err := open()
		if err != nil {
			if !failing {
				st.Logf("iap", "open device: %v; retrying every %v", err, reopenDelay)
				failing = true
			}
		} else {
			failing = false
			if !closedAt.IsZero() {
				st.Logf("iap", "re-present attempt %d of %d: gap planned %.0f s, measured %.2f s",
					attempt, sweep, representGaps[attempt-1].Seconds(), time.Since(closedAt).Seconds())
				closedAt = time.Time{}
			}
			err = serveDevice(ctx, rwc, traceDir, st, ctl, decide)
			switch {
			case ctx.Err() != nil:
				return
			case errors.Is(err, errHostGone):
				// A new car session: it gets the whole sweep again.
				attempt, stay = 0, false
				st.Logf("iap", "session ended: %v; reopening", err)
			case errors.Is(err, errSlowPath):
				delay = representGaps[attempt]
				attempt++
				closedAt = time.Now()
				st.Logf("iap", "re-present attempt %d of %d: closed for %.0f s: %v", attempt, sweep, delay.Seconds(), err)
			default:
				st.Logf("iap", "session ended: %v; reopening", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

var (
	errSlowPath = errors.New("the head unit offered no sample rates after the protocol version reply")
	errHostGone = errors.New("the head unit disconnected")
)

// serveDevice serves one presentation of the iPod. It ends with errSlowPath
// when decide, told whether the head unit offered its sample rates, says to
// present the iPod again, and with errHostGone when the USB host has gone.
func serveDevice(ctx context.Context, rwc io.ReadWriteCloser, traceDir string, st *player.State, ctl Controller, decide func(offered bool) bool) error {
	st.UpdateLink(func(l *player.Link) { l.DeviceOpen = true })
	st.Logf("iap", "device open, presenting at %.2f s after boot", sinceBoot().Seconds())
	defer st.UpdateLink(func(l *player.Link) { l.DeviceOpen = false })

	// Closing the device is how a blocked Read is interrupted.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(ctx, func() { _ = rwc.Close() })
	defer func() {
		stop()
		_ = rwc.Close()
	}()
	onRates := func(offered bool) {
		if decide(offered) {
			cancel(errSlowPath)
		}
	}

	var rw io.ReadWriter = rwc
	if traceDir != "" {
		tf := &traceFile{dir: traceDir, st: st, left: maxTraceBytes}
		defer tf.Close()
		rw = trace.NewTracer(tf, rwc)
	}
	err := serve(ctx, rw, st, ctl, onRates, func() { cancel(errHostGone) })
	if cause := context.Cause(ctx); errors.Is(cause, errSlowPath) || errors.Is(cause, errHostGone) {
		return cause
	}
	return err
}

// newTraceFile creates a trace file named by UTC time. It first removes the
// oldest traces until the new one can grow to maxTraceBytes without the
// total passing maxTraceTotal. Files count in whole 4 KiB blocks, as on the
// SD card, so tiny ones cannot pile up without limit.
func newTraceFile(dir string) (*os.File, error) {
	old, _ := filepath.Glob(filepath.Join(dir, "iap-*.trace"))
	slices.Sort(old) // names sort by time
	free := int64(maxTraceTotal - maxTraceBytes)
	for _, name := range slices.Backward(old) {
		if fi, err := os.Stat(name); err == nil {
			free -= (fi.Size() + 4095) &^ 4095
		}
		if free < 0 {
			_ = os.Remove(name)
		}
	}
	return os.Create(filepath.Join(dir, "iap-"+time.Now().UTC().Format("20060102T150405.000Z")+".trace"))
}

// traceFile is the trace of one session. Write only appends to memory: the
// session writes under its lock, and a write to the SD card can stall for a
// second or more, which held up every answer (home car rehearsal,
// 2026-12-23). The file is written and synced within a second (one flush a
// second at most): the Pi loses power when the car is switched off or the
// cable is pulled, and unsynced traces were found empty after car tests. It
// is created at the first flush, so a restart loop without a head unit
// leaves no files. After maxTraceBytes, or if the file cannot be created, it
// drops data. The tracer writes from both the read and the write path.
type traceFile struct {
	dir string
	st  *player.State

	mu       sync.Mutex // guards buf, left and flushDue; never held for file I/O
	buf      []byte
	left     int64
	flushDue bool // a flush is scheduled

	fileMu sync.Mutex // guards f and serializes flushes
	f      *os.File
}

func (t *traceFile) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if int64(len(p)) > t.left {
		t.left = 0
		return len(p), nil
	}
	t.left -= int64(len(p))
	t.buf = append(t.buf, p...)
	if !t.flushDue {
		t.flushDue = true
		time.AfterFunc(time.Second, t.flush)
	}
	return len(p), nil
}

// flush writes the buffered trace to the card and syncs it.
func (t *traceFile) flush() {
	t.fileMu.Lock()
	defer t.fileMu.Unlock()
	t.mu.Lock()
	p := t.buf
	t.buf, t.flushDue = nil, false
	t.mu.Unlock()
	if len(p) == 0 {
		return
	}
	if t.f == nil {
		f, err := newTraceFile(t.dir)
		if err != nil {
			t.st.Logf("iap", "trace: %v", err)
			t.mu.Lock()
			t.left, t.buf = 0, nil
			t.mu.Unlock()
			return
		}
		t.f = f
	}
	_, _ = t.f.Write(p)
	_ = t.f.Sync()
}

// Close is called after the session's last write.
func (t *traceFile) Close() {
	t.flush()
	t.fileMu.Lock()
	defer t.fileMu.Unlock()
	if t.f != nil {
		_ = t.f.Close()
		t.f = nil
	}
}
