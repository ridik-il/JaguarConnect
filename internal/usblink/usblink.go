// Package usblink observes the USB side of the bridge that the iAP session
// cannot see: whether /dev/iap0 exists, the USB device controller (UDC)
// state, and whether PCM audio flows to the iPodUSB ALSA card.
package usblink

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ridik-il/JaguarConnect/internal/player"
)

// Paths are the files Watch reads.
type Paths struct {
	Device    string // /dev/iap0
	UDCState  string // glob, /sys/class/udc/*/state
	PCMStatus string // /proc/asound/iPodUSB/pcm0p/sub0/status
}

// DefaultPaths are the locations on Raspberry Pi OS with ipod-gadget.
var DefaultPaths = Paths{
	Device:    "/dev/iap0",
	UDCState:  "/sys/class/udc/*/state",
	PCMStatus: "/proc/asound/iPodUSB/pcm0p/sub0/status",
}

// Watch updates the link state every interval until ctx ends.
func Watch(ctx context.Context, st *player.State, p Paths, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	var lastPtr uint64
	for {
		_, err := os.Stat(p.Device)
		exists := err == nil
		udc := readUDCState(p.UDCState)
		streaming, ptr := pcmStreaming(p.PCMStatus, lastPtr)
		lastPtr = ptr

		var before player.Link
		st.UpdateLink(func(l *player.Link) {
			before = *l
			l.DeviceExists = exists
			l.UDCState = udc
			l.HostConnected = udc != "" && udc != "not attached"
			l.Configured = udc == "configured"
			l.AudioStreaming = streaming
		})
		if before.UDCState != udc {
			st.Logf("usb", "UDC state %q", udc)
		}
		if before.AudioStreaming != streaming {
			st.Logf("usb", "audio streaming %v", streaming)
		}
		if before.DeviceExists != exists {
			st.Logf("usb", "%s exists %v", p.Device, exists)
		}

		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// readUDCState returns the first UDC's state, "" when there is no UDC.
// Kernel states: "not attached", "attached", "powered", "default",
// "addressed", "configured", "suspended" (see usb_state_string).
func readUDCState(glob string) string {
	files, _ := filepath.Glob(glob)
	if len(files) == 0 {
		return ""
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// pcmStreaming reports whether the PCM substream is RUNNING and its hw_ptr
// differs from lastPtr (it wraps at the ALSA boundary). ipod-gadget only
// advances hw_ptr while the host reads the USB audio stream. It returns the
// current hw_ptr (0 if unknown).
func pcmStreaming(path string, lastPtr uint64) (bool, uint64) {
	f, err := os.Open(path)
	if err != nil {
		return false, 0
	}
	defer func() { _ = f.Close() }()
	running := false
	var ptr uint64
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		key, val, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "state":
			running = strings.TrimSpace(val) == "RUNNING"
		case "hw_ptr":
			ptr, _ = strconv.ParseUint(strings.TrimSpace(val), 10, 64)
		}
	}
	return running && ptr != lastPtr, ptr
}
