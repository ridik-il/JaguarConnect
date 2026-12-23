package iap_test

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/oandrew/ipod/trace"

	"github.com/ridik-il/JaguarConnect/internal/iap"
)

// readWriter joins a reader and a writer.
type readWriter struct {
	io.Reader
	io.Writer
}

// settled is a reader that, at its end, lets the session finish its phone
// commands before it reports EOF. Use it in a synctest bubble.
type settled struct{ r io.Reader }

func (s settled) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err == io.EOF {
		synctest.Wait()
	}
	return n, err
}

// TestReplayRecordedSession replays the head unit side ("<" lines) of a
// trace through a session, using oandrew/ipod's trace reader. oandrew/ipod
// ships no trace fixtures, so testdata/sim-session.trace was recorded with
// `jaguarconnect --sim --trace-dir` (generic iAP host simulator, not a car):
// identify as the 2014 Jaguar XF did (lingoes 0x419), extended mode,
// notifications on (Extended Remote and Display Remote), polling, accessory
// authentication (placeholder certificate) with the versions of the four
// lingoes asked before the signature, digital audio negotiation after it,
// next and play. The trace has an AccAck for each announcement of the old
// build; only the first counts now.
// Traces captured from the Jaguar on hardware day belong next to it.
func TestReplayRecordedSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, err := os.Open("testdata/sim-session.trace")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		in := trace.NewTraceDirReader(trace.NewReader(f), trace.DirIn)

		st := playing(t)
		rec := &recorder{st: st}
		err = iap.Serve(context.Background(), readWriter{settled{in}, io.Discard}, st, rec)
		if !errors.Is(err, io.EOF) {
			t.Fatalf("Serve = %v, want EOF at the end of the trace", err)
		}
		for _, ev := range st.Events() {
			if ev.Source == "iap" && (strings.Contains(ev.Message, "dropping") || strings.Contains(ev.Message, "not implemented")) {
				t.Errorf("replay: %s", ev.Message)
			}
		}
		if !logged(st, "entered extended mode") || !logged(st, "notifications mask 0xd") ||
			!logged(st, "Display Remote event notifications mask 0xa") {
			t.Fatal("replay did not reach extended mode with notifications")
		}
		acknowledged := 0
		for _, ev := range st.Events() {
			if ev.Message == "digital audio: head unit acknowledged 44100 Hz" {
				acknowledged++
			}
		}
		if acknowledged != 1 {
			t.Fatalf("rate acknowledged %d times, want once: it is not sent again", acknowledged)
		}
		if got := rec.Calls(); !slices.Equal(got, []string{"next", "play"}) {
			t.Fatalf("calls = %v, want [next play]", got)
		}
	})
}
