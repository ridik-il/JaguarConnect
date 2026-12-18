package iap

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/oandrew/ipod/trace"

	"github.com/ridik-il/JaguarConnect/internal/player"
)

const (
	reopenDelay = time.Second
	// Trace limits keep the SD card from filling: at most maxTraceBytes per
	// session file and the newest maxTraceFiles files, 64 MiB in total.
	maxTraceBytes = 16 << 20
	maxTraceFiles = 4
)

// OpenFile returns an opener for a character device such as /dev/iap0.
// ipod-gadget implements poll for /dev/iap0, so the file goes through Go's
// poller and Close unblocks a pending Read.
func OpenFile(path string) func() (io.ReadWriteCloser, error) {
	return func() (io.ReadWriteCloser, error) {
		return os.OpenFile(path, os.O_RDWR, 0)
	}
}

// RunDevice opens the device, serves iAP sessions on it and reopens it after
// it fails, until ctx ends. With traceDir set, each session is recorded in
// oandrew/ipod's trace format; the directory must exist.
func RunDevice(ctx context.Context, open func() (io.ReadWriteCloser, error), traceDir string, st *player.State, ctl Controller) {
	failing := false
	for {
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
		f, err := newTraceFile(traceDir)
		if err != nil {
			st.Logf("iap", "trace: %v", err)
		} else {
			defer func() { _ = f.Close() }()
			rw = trace.NewTracer(&capped{w: f, left: maxTraceBytes}, rwc)
		}
	}
	return Serve(ctx, rw, st, ctl)
}

// newTraceFile creates a trace file named by UTC time and removes the
// oldest ones beyond maxTraceFiles.
func newTraceFile(dir string) (*os.File, error) {
	name := filepath.Join(dir, "iap-"+time.Now().UTC().Format("20060102T150405.000Z")+".trace")
	f, err := os.Create(name)
	if err != nil {
		return nil, err
	}
	old, _ := filepath.Glob(filepath.Join(dir, "iap-*.trace"))
	slices.Sort(old) // names sort by time
	for len(old) > maxTraceFiles {
		_ = os.Remove(old[0])
		old = old[1:]
	}
	return f, nil
}

// capped writes until its budget is spent, then drops data. The tracer
// writes from both the read and the write path, so it locks.
type capped struct {
	mu   sync.Mutex
	w    io.Writer
	left int64
}

func (c *capped) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if int64(len(p)) > c.left {
		c.left = 0
		return len(p), nil
	}
	c.left -= int64(len(p))
	return c.w.Write(p)
}
