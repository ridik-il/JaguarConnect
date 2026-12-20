package usblink_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/ridik-il/JaguarConnect/internal/player"
	"github.com/ridik-il/JaguarConnect/internal/usblink"
)

// pcmStatus mimics /proc/asound/card*/pcm0p/sub0/status for a running
// substream (format from sound/core/pcm.c, snd_pcm_substream_proc_status_read).
func pcmStatus(state string, hwPtr int) string {
	if state == "closed" {
		return "closed\n"
	}
	return "state: " + state + "\nowner_pid   : 812\ntrigger_time: 120.5\ntstamp      : 0.0\ndelay       : 1024\navail       : 3072\navail_max   : 4096\n-----\nhw_ptr      : " +
		strconv.Itoa(hwPtr) + "\nappl_ptr    : " + strconv.Itoa(hwPtr+1024) + "\n"
}

type fixture struct {
	dir   string
	paths usblink.Paths
}

func newFixture(t *testing.T) *fixture {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "udc", "3f980000.usb"), 0o755)
	return &fixture{dir: dir, paths: usblink.Paths{
		Device:    filepath.Join(dir, "iap0"),
		UDCState:  filepath.Join(dir, "udc", "*", "state"),
		PCMStatus: filepath.Join(dir, "pcm-status"),
	}}
}

func (f *fixture) write(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestLinkStagesAreSeparate(t *testing.T) {
	f := newFixture(t)
	st := player.New()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		usblink.Watch(ctx, st, f.paths, 5*time.Millisecond)
	}()
	defer func() {
		cancel()
		<-done
	}()
	link := func() player.Link { return st.Snapshot().Link }

	// No device node, no UDC: nothing known.
	time.Sleep(20 * time.Millisecond)
	if link() != (player.Link{}) {
		t.Fatalf("link = %+v, want all unknown", link())
	}

	// Module loaded: the node exists, but no host is attached.
	f.write(t, f.paths.Device, "")
	udc := filepath.Join(f.dir, "udc", "3f980000.usb", "state")
	f.write(t, udc, "not attached\n")
	waitFor(t, "device exists, host absent", func() bool {
		l := link()
		return l.DeviceExists && l.UDCState == "not attached" && !l.HostConnected && !l.Configured
	})

	// Host enumerating: connected but not configured.
	f.write(t, udc, "addressed\n")
	waitFor(t, "host connected", func() bool { l := link(); return l.HostConnected && !l.Configured })

	f.write(t, udc, "configured\n")
	waitFor(t, "configured", func() bool { return link().Configured })

	// Suspended: the host is still there.
	f.write(t, udc, "suspended\n")
	waitFor(t, "suspended", func() bool { l := link(); return l.UDCState == "suspended" && l.HostConnected && !l.Configured })
	f.write(t, udc, "configured\n")
	waitFor(t, "resumed", func() bool { return link().Configured })

	// PCM opened but the head unit is not reading: no streaming.
	f.write(t, f.paths.PCMStatus, pcmStatus("RUNNING", 4096))
	time.Sleep(30 * time.Millisecond)
	f.write(t, f.paths.PCMStatus, pcmStatus("RUNNING", 4096))
	waitFor(t, "stalled hw_ptr is not streaming", func() bool { return !link().AudioStreaming })

	// hw_ptr moving: streaming.
	ptr := 8192
	waitFor(t, "streaming", func() bool {
		ptr += 4096
		f.write(t, f.paths.PCMStatus, pcmStatus("RUNNING", ptr))
		return link().AudioStreaming
	})

	// Head unit unplugged.
	f.write(t, f.paths.PCMStatus, pcmStatus("closed", 0))
	f.write(t, udc, "not attached\n")
	waitFor(t, "unplugged", func() bool {
		l := link()
		return !l.AudioStreaming && !l.HostConnected && !l.Configured && l.DeviceExists
	})
	if link().DeviceOpen || link().IAPActive {
		t.Fatal("Watch must not touch stages owned by the iAP loop")
	}
}
