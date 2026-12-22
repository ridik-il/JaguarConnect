package iap

import (
	"cmp"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/oandrew/ipod/trace"

	"github.com/ridik-il/JaguarConnect/internal/player"
)

// phoneWait is the longest the iPod is kept from the head unit while no
// phone media player is connected; see waitForPhone.
var phoneWait = 60 * time.Second

const (
	reopenDelay = time.Second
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

// RunDevice opens the device, serves iAP sessions on it and reopens it after
// it fails, until ctx ends. Each open waits for the phone first (see
// waitForPhone); retries after a failed open do not. With traceDir set, each
// session is recorded in oandrew/ipod's trace format; the directory must
// exist.
func RunDevice(ctx context.Context, open func() (io.ReadWriteCloser, error), traceDir string, st *player.State, ctl Controller) {
	failing := false
	for {
		if !failing {
			waitForPhone(ctx, st)
		}
		rwc, err := open()
		if err != nil {
			if !failing {
				st.Logf("iap", "open device: %v; retrying every %v", err, reopenDelay)
				failing = true
			}
		} else {
			failing = false
			err = serveDevice(ctx, rwc, traceDir, st, ctl)
			if ctx.Err() != nil {
				return
			}
			st.Logf("iap", "session ended: %v; reopening", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(reopenDelay):
		}
	}
}

// waitForPhone returns once the phone's media player is connected, after
// phoneWait, or when ctx ends. Opening /dev/iap0 presents the iPod to the
// head unit (the USB function is activated), and a head unit tries to play
// at once: the 2014 Jaguar XF sent PlayCurrentSelection and play/pause
// right after it identified, which failed while the phone was not yet
// connected, and then did not try again.
func waitForPhone(ctx context.Context, st *player.State) {
	connected := func() bool { return st.Snapshot().PlayerConnected }
	if connected() {
		st.Logf("iap", "presenting the iPod: phone connected")
		return
	}
	st.Logf("iap", "waiting for the phone before presenting the iPod")
	deadline := time.NewTimer(phoneWait)
	defer deadline.Stop()
	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			st.Logf("iap", "presenting the iPod: no phone after %v", phoneWait)
			return
		case <-poll.C:
			if connected() {
				st.Logf("iap", "presenting the iPod: phone connected")
				return
			}
		}
	}
}

func serveDevice(ctx context.Context, rwc io.ReadWriteCloser, traceDir string, st *player.State, ctl Controller) error {
	st.UpdateLink(func(l *player.Link) { l.DeviceOpen = true })
	st.Logf("iap", "device open")
	defer st.UpdateLink(func(l *player.Link) { l.DeviceOpen = false })

	// Closing the device is how a blocked Read is interrupted.
	stop := context.AfterFunc(ctx, func() { _ = rwc.Close() })
	defer func() {
		stop()
		_ = rwc.Close()
	}()

	var rw io.ReadWriter = rwc
	if traceDir != "" {
		tf := &traceFile{dir: traceDir, st: st, left: maxTraceBytes}
		defer tf.Close()
		rw = trace.NewTracer(tf, rwc)
	}
	return Serve(ctx, rw, st, ctl)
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

// traceFile is the trace of one session, created at the first write: the
// first report from the host. A restart loop without a head unit leaves no
// files. After maxTraceBytes, or if the file cannot be created, it drops
// data. The tracer writes from both the read and the write path, so it locks.
//
// Written data reach the card within a second (one fsync per second at
// most): the Pi loses power when the car is switched off or the cable is
// pulled, and unsynced traces were found empty after car tests.
type traceFile struct {
	dir string
	st  *player.State

	mu      sync.Mutex
	f       *os.File
	left    int64
	syncDue bool // a sync is scheduled
}

func (t *traceFile) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if int64(len(p)) > t.left {
		t.left = 0
		return len(p), nil
	}
	t.left -= int64(len(p))
	if t.f == nil {
		f, err := newTraceFile(t.dir)
		if err != nil {
			t.st.Logf("iap", "trace: %v", err)
			t.left = 0
			return 0, err
		}
		t.f = f
	}
	if !t.syncDue {
		t.syncDue = true
		time.AfterFunc(time.Second, t.sync)
	}
	return t.f.Write(p)
}

// sync flushes the trace to the card. The fsync runs without t.mu, so that
// iAP writes do not wait for the SD card; Sync and Close may overlap.
func (t *traceFile) sync() {
	t.mu.Lock()
	t.syncDue = false
	f := t.f
	t.mu.Unlock()
	if f != nil {
		_ = f.Sync()
	}
}

// Close is called after the session's last write.
func (t *traceFile) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.f != nil {
		_ = t.f.Sync()
		_ = t.f.Close()
		t.f = nil
	}
}
