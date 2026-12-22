package headunit_test

import (
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ridik-il/JaguarConnect/internal/headunit"
	"github.com/ridik-il/JaguarConnect/internal/iap"
	"github.com/ridik-il/JaguarConnect/internal/player"
)

type phone struct{}

func (phone) Play() error     { return nil }
func (phone) Pause() error    { return nil }
func (phone) Next() error     { return nil }
func (phone) Previous() error { return nil }

// A head unit that never offers its sample rates still gets 44100 Hz: the
// iPod announces it after authentication and the head unit acknowledges it.
func TestRateIsAgreedWithoutOfferedRates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := player.New()
		ctx, cancel := context.WithCancel(t.Context())
		ipodEnd, carEnd := net.Pipe()
		hu := headunit.New(carEnd, st)
		hu.WithholdRates = true
		var wg sync.WaitGroup
		wg.Go(func() {
			opened := false
			iap.RunDevice(ctx, func() (io.ReadWriteCloser, error) {
				if opened {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				opened = true
				return ipodEnd, nil
			}, "", st, phone{})
		})
		wg.Go(func() { _ = hu.Run(ctx) })
		if err := hu.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()

		if got := hu.Display().SampleRate; got != 44100 {
			t.Errorf("head unit was told %d Hz, want 44100", got)
		}
		if got := st.Snapshot().HeadUnit.DigitalAudio; got != player.DigitalAudioAccepted {
			t.Errorf("digital audio %v, want accepted", got)
		}
		for _, ev := range st.Events() {
			if strings.HasPrefix(ev.Message, "digital audio: head unit offers") {
				t.Errorf("unexpected event %q", ev.Message)
			}
		}
		cancel()
		_ = carEnd.Close()
		wg.Wait()
	})
}
