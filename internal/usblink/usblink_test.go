package usblink_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"testing/synctest"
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

// audioEvents returns the messages logged by WatchAudio.
func audioEvents(st *player.State) []string {
	var out []string
	for _, ev := range st.Events() {
		if ev.Source == "audio" {
			out = append(out, ev.Message)
		}
	}
	return out
}

// While the host has the device configured, WatchAudio logs the driver's
// packet counters and the PCM substream every 5 s, but only when something
// changed, or every 30 s otherwise. A missing file is logged once.
func TestAudioTelemetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t)
		f.paths.PacketsSent = filepath.Join(f.dir, "packets_sent")
		f.paths.PacketsMissed = filepath.Join(f.dir, "packets_missed") // missing
		f.write(t, f.paths.PacketsSent, "10\n")
		f.write(t, f.paths.PCMStatus, pcmStatus("closed", 0))
		st := player.New()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go usblink.WatchAudio(ctx, st, f.paths, 5*time.Second)

		time.Sleep(6 * time.Second) // not configured: nothing
		if got := audioEvents(st); len(got) != 0 {
			t.Fatalf("logged before the host configured the device: %q", got)
		}
		st.UpdateLink(func(l *player.Link) { l.Configured = true })
		time.Sleep(5 * time.Second)
		f.write(t, f.paths.PacketsSent, "1010\n")
		f.write(t, f.paths.PCMStatus, pcmStatus("RUNNING", 4410))
		time.Sleep(5 * time.Second)
		f.write(t, f.paths.PacketsSent, "1500\n")
		f.write(t, f.paths.PCMStatus, pcmStatus("RUNNING", 8820))
		time.Sleep(5 * time.Second)
		time.Sleep(40 * time.Second) // nothing changes: one line at 30 s
		want := []string{
			"cannot read " + f.paths.PacketsMissed + ": open " + f.paths.PacketsMissed + ": no such file or directory",
			"sent +0 missed +0 pcm closed hw_ptr -",
			"packets flowing",
			"sent +1000 missed +0 pcm RUNNING hw_ptr 4410 trigger 120.5",
			"sent +490 missed +0 pcm RUNNING hw_ptr 8820 trigger 120.5",
			"packets stopped",
			"sent +0 missed +0 pcm RUNNING hw_ptr 8820 trigger 120.5", // 30 s after the last line
		}
		if got := audioEvents(st); !slices.Equal(got, want) {
			t.Fatalf("audio log\n got %q\nwant %q", got, want)
		}
	})
}
