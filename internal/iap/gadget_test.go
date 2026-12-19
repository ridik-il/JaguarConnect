//go:build gadget

package iap_test

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	"github.com/ridik-il/JaguarConnect/internal/iap"
	"github.com/ridik-il/JaguarConnect/internal/player"
)

// TestGadgetAnswersWhileNotifying runs a session on a real ipod-gadget
// /dev/iap0 and plays the head unit on the host's hidraw node. Notifications
// and reads overlap; every request must still be answered. Run it where the
// host and the gadget are one machine (dummy_hcd), as root:
//
//	go test -c -tags gadget -o gadget.test ./internal/iap
//	JC_HIDRAW=/dev/hidraw0 ./gadget.test -test.run TestGadget -test.v
func TestGadgetAnswersWhileNotifying(t *testing.T) {
	defer iap.SetNotifyInterval(time.Millisecond)()
	st := playing(t)
	st.SetStatus(player.StatusPlaying)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		iap.RunDevice(ctx, iap.OpenFile("/dev/iap0"), "", st, &recorder{st: st})
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("RunDevice still blocked 5 s after cancel")
		}
	}()

	var host *os.File
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		var err error
		if host, err = os.OpenFile(os.Getenv("JC_HIDRAW"), os.O_RDWR, 0); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	defer host.Close()

	// exchange sends a request and reads reports until one starts with want.
	exchange := func(want []byte, request ...byte) {
		t.Helper()
		if _, err := host.Write(hostReport(pkt(request...))); err != nil {
			t.Fatal(err)
		}
		host.SetReadDeadline(time.Now().Add(3 * time.Second))
		buf := make([]byte, 64)
		for {
			n, err := host.Read(buf)
			if err != nil {
				t.Fatalf("no answer to % X: %v", request, err)
			}
			if n > 4 && bytes.HasPrefix(buf[4:n], want) {
				return
			}
		}
	}
	exchange([]byte{0x00, 0x02, 0x00, 0x05}, 0x00, 0x05)
	exchange([]byte{0x04, 0x00, 0x01, 0x00}, 0x04, 0x00, 0x26, 0x01)
	for i := range 20000 {
		exchange([]byte{0x04, 0x00, 0x1F}, 0x04, 0x00, 0x1E)
		if t.Failed() {
			t.Fatalf("stopped at request %d", i)
		}
	}
}
