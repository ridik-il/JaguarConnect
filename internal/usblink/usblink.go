// Package usblink observes the USB side of the bridge that the iAP session
// cannot see: whether /dev/iap0 exists, the USB device controller (UDC)
// state, and whether PCM audio flows to the iPodUSB ALSA card.
package usblink

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ridik-il/JaguarConnect/internal/player"
)

// Paths are the files Watch and WatchAudio read.
type Paths struct {
	Device    string // /dev/iap0
	UDCState  string // glob, /sys/class/udc/*/state
	PCMStatus string // /proc/asound/iPodUSB/pcm0p/sub0/status
	// Packet counters of the patched g_ipod_audio module
	// (deploy/kernel/patches/0008).
	PacketsSent   string
	PacketsMissed string
}

// DefaultPaths are the locations on Raspberry Pi OS with ipod-gadget.
var DefaultPaths = Paths{
	Device:        "/dev/iap0",
	UDCState:      "/sys/class/udc/*/state",
	PCMStatus:     "/proc/asound/iPodUSB/pcm0p/sub0/status",
	PacketsSent:   "/sys/module/g_ipod_audio/parameters/packets_sent",
	PacketsMissed: "/sys/module/g_ipod_audio/parameters/packets_missed",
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
	state, _, hwPtr, _ := pcmStatus(path)
	ptr, _ := strconv.ParseUint(hwPtr, 10, 64)
	return state == "RUNNING" && ptr != lastPtr, ptr
}

// audioHeartbeat is how often WatchAudio logs when nothing changes.
const audioHeartbeat = 30 * time.Second

// audioSample is what WatchAudio reads.
type audioSample struct {
	sent, missed   uint64
	state, trigger string // PCM substream; state "closed" when not open
	hwPtr          string // "-" when unknown
}

// WatchAudio logs, every interval while the host has the device configured,
// whether the host reads the USB audio stream: the driver's packet
// counters and the PCM substream's state and hardware pointer. A line goes
// out when a value changed, or every audioHeartbeat otherwise; the moments
// the sent counter starts and stops growing get their own line. This is for
// car tests, where the journal is the only record.
func WatchAudio(ctx context.Context, st *player.State, p Paths, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	unreadable := map[string]bool{} // logged once each
	var last audioSample
	var have, flowing bool
	var lastLog time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if !st.Snapshot().Link.Configured {
			have, flowing = false, false
			continue
		}
		failed := func(path string, err error) {
			if err != nil && !unreadable[path] {
				st.Logf("audio", "cannot read %s: %v", path, err)
				unreadable[path] = true
			}
		}
		read := func(path string) uint64 {
			b, err := os.ReadFile(path)
			failed(path, err)
			n, _ := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
			return n
		}
		cur := audioSample{sent: read(p.PacketsSent), missed: read(p.PacketsMissed)}
		var err error
		cur.state, cur.trigger, cur.hwPtr, err = pcmStatus(p.PCMStatus)
		failed(p.PCMStatus, err)
		var dSent, dMissed uint64
		if have {
			dSent, dMissed = delta(last.sent, cur.sent), delta(last.missed, cur.missed)
			if grows := dSent > 0; grows != flowing {
				flowing = grows
				if grows {
					st.Logf("audio", "packets flowing")
				} else {
					st.Logf("audio", "packets stopped")
				}
			}
		}
		changed := !have || dSent != 0 || dMissed != 0 || cur.state != last.state || cur.hwPtr != last.hwPtr
		if changed || time.Since(lastLog) >= audioHeartbeat {
			line := fmt.Sprintf("sent +%d missed +%d pcm %s hw_ptr %s", dSent, dMissed, cur.state, cur.hwPtr)
			if cur.trigger != "" {
				line += " trigger " + cur.trigger
			}
			st.Logf("audio", "%s", line)
			lastLog = time.Now()
		}
		last, have = cur, true
	}
}

// delta is how much a counter grew; after a reset (module reloaded), its
// new value.
func delta(old, cur uint64) uint64 {
	if cur < old {
		return cur
	}
	return cur - old
}

// pcmStatus reads a PCM substream status file (format: sound/core/pcm.c,
// snd_pcm_substream_proc_status_read): the state ("closed" when the
// substream is not open, "-" when unreadable), trigger_time and hw_ptr
// ("-" when unknown).
func pcmStatus(path string) (state, trigger, hwPtr string, err error) {
	state, hwPtr = "-", "-"
	b, err := os.ReadFile(path)
	if err != nil {
		return state, trigger, hwPtr, err
	}
	if strings.TrimSpace(string(b)) == "closed" {
		return "closed", trigger, hwPtr, nil
	}
	for line := range strings.Lines(string(b)) {
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "state":
			state = strings.TrimSpace(val)
		case "trigger_time":
			trigger = strings.TrimSpace(val)
		case "hw_ptr":
			hwPtr = strings.TrimSpace(val)
		}
	}
	return state, trigger, hwPtr, nil
}
