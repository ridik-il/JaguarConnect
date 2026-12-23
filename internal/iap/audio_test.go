package iap_test

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ridik-il/JaguarConnect/internal/player"
)

// Digital Audio lingo (0x0A) bytes: the layouts are those of libiap
// (src/iap/spec/lingoes/digital-audio) and of the captures posted to
// github.com/oandrew/ipod-gadget. ARCHITECTURE.md, "Digital audio
// negotiation", has the evidence for the order.

var (
	identifyWithAuth = []byte{0x00, 0x13, 0, 0, 0x04, 0x15, 0, 0, 0, 0x02, 0, 0, 0x02, 0x00} // as in ipod issue 10
	identifyNoAuth   = []byte{0x00, 0x13, 0, 0, 0x04, 0x15, 0, 0, 0, 0, 0, 0, 0, 0}
	certificate      = []byte{0x00, 0x15, 0x02, 0x00, 0x00, 0x00, 0xC1, 0xC2, 0xC3}
	signature        = []byte{0x00, 0x18, 0x11, 0x22}
	challenge        = append(append([]byte{0x00, 0x17}, make([]byte, 20)...), 0x01)
	rates            = []byte{0x00, 0x00, 0x7D, 0x00, 0x00, 0x00, 0xAC, 0x44, 0x00, 0x00, 0xBB, 0x80} // 32, 44.1, 48 kHz
	newTrack         = []byte{0x00, 0x00, 0xAC, 0x44, 0, 0, 0, 0, 0, 0, 0, 0}
)

// trx inserts transaction ID id after the two-byte lingo and command.
func trx(id byte, cmd ...byte) []byte {
	return slices.Concat(cmd[:2], []byte{0x00, id}, cmd[2:])
}

// identify runs identification and accessory authentication up to the
// challenge, without transaction IDs.
func (h *headUnit) identify() {
	h.t.Helper()
	h.send(hostReport(pkt(identifyWithAuth...)))
	h.expect(0x00, 0x02, 0x00, 0x13)
	h.expect(0x00, 0x14)
	h.send(hostReport(pkt(certificate...)))
	h.expect(0x00, 0x16, 0x00)
	h.expect(challenge...)
}

func digitalAudio(st *player.State) player.DigitalAudio { return st.Snapshot().HeadUnit.DigitalAudio }

func expectLogged(t *testing.T, st *player.State, want ...string) {
	t.Helper()
	for _, w := range want {
		if !logged(st, w) {
			t.Errorf("event %q not logged", w)
		}
	}
}

// expectQuiet checks that the iPod has sent nothing: the next report
// answers the request made here.
func (h *headUnit) expectQuiet() {
	h.t.Helper()
	h.send(hostReport(pkt(0x04, 0x00, 0x2C))) // GetShuffle: off
	h.expect(0x04, 0x00, 0x2D, 0x00)
}

// expectSilence checks that the iPod sends nothing for d.
func (h *headUnit) expectSilence(d time.Duration) {
	h.t.Helper()
	h.conn.SetReadDeadline(time.Now().Add(d))
	buf := make([]byte, 1024)
	if n, err := h.conn.Read(buf); err == nil {
		h.t.Fatalf("unexpected report % X", buf[:n])
	}
}

func TestDigitalAudioAfterIdentifyDeviceLingoes(t *testing.T) {
	st := playing(t)
	hu := serve(t, st)
	for range 2 { // the second time after coming back without an unplug
		hu.identify()
		if got := digitalAudio(st); got != "none" {
			t.Fatalf("digital audio before authentication = %q, want none", got)
		}
		hu.send(hostReport(pkt(signature...)))
		hu.expect(0x00, 0x19, 0x00)
		hu.expect(append([]byte{0x0A, 0x04}, newTrack...)...)
		if got := digitalAudio(st); got != "requested" {
			t.Fatalf("digital audio = %q, want requested", got)
		}
		hu.send(hostReport(pkt(0x0A, 0x00, 0x00, 0x04)))
		hu.expectQuiet()
		if got := digitalAudio(st); got != "accepted" {
			t.Fatalf("digital audio = %q, want accepted", got)
		}
	}
	expectLogged(t, st,
		"digital audio: announcing 44100 Hz after authentication",
		"digital audio: head unit acknowledged 44100 Hz",
	)
}

// identifyIDPS runs IDPS and accessory authentication with a one-packet
// certificate, up to the sample rate announcement. Every packet then carries a
// transaction ID: an answer repeats the request's, our own requests count
// from 1 (oandrew/ipod).
func (h *headUnit) identifyIDPS(certificate []byte) {
	h.t.Helper()
	h.send(hostReport(pkt(0x00, 0x38, 0x00, 0x00)))
	h.expect(0x00, 0x02, 0x00, 0x00, 0x00, 0x38)
	// Identify token: lingoes 0, 3, 4, 10, authenticate now, device 0x200.
	h.send(hostReport(pkt(0x00, 0x39, 0x00, 0x01, 0x01,
		0x0F, 0x00, 0x00, 0x04, 0x00, 0x03, 0x04, 0x0A, 0, 0, 0, 0x02, 0, 0, 0x02, 0x00)))
	h.expect(0x00, 0x3A, 0x00, 0x01, 0x01, 0x03, 0x00, 0x00, 0x00)
	h.send(hostReport(pkt(0x00, 0x3B, 0x00, 0x02, 0x00)))
	h.expect(0x00, 0x3C, 0x00, 0x02, 0x00)
	h.expect(0x00, 0x14, 0x00, 0x01)
	h.send(hostReport(pkt(trx(1, certificate...)...)))
	h.expect(0x00, 0x16, 0x00, 0x01, 0x00)
	h.expect(trx(1, challenge...)...)
	h.send(hostReport(pkt(trx(1, signature...)...)))
	h.expect(0x00, 0x19, 0x00, 0x01, 0x00)
	h.expect(trx(2, append([]byte{0x0A, 0x04}, newTrack...)...)...)
}

func TestDigitalAudioAfterIDPS(t *testing.T) {
	for _, tt := range []struct {
		name        string
		certificate []byte
	}{
		{"certificate in one section", certificate},
		// The whole certificate a Suzuki (ipod-gadget issue 7) and a Nissan
		// (issue 4, comment 348389301) send: no data, "section 2 of 1". The
		// Nissan went on to the end; the Suzuki's trace stops here.
		{"section 2 of 1", []byte{0x00, 0x15, 0x02, 0x00, 0x02, 0x01}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			st := playing(t)
			hu := serve(t, st)
			hu.identifyIDPS(tt.certificate)
			hu.send(hostReport(pkt(0x0A, 0x00, 0x00, 0x02, 0x00, 0x04)))
			st.SetTrack(player.Track{Title: "Second"})
			hu.expect(trx(3, append([]byte{0x0A, 0x04}, newTrack...)...)...)
			if got := digitalAudio(st); got != "accepted" {
				t.Fatalf("digital audio = %q, want accepted", got)
			}
		})
	}
}

// The refusal answers the head unit's list, so it repeats its transaction ID.
func TestDigitalAudioRefusedAfterIDPS(t *testing.T) {
	hu := serve(t, playing(t))
	hu.identifyIDPS(certificate)
	hu.send(hostReport(pkt(0x0A, 0x03, 0x00, 0x02, 0x00, 0x00, 0xBB, 0x80)))
	hu.expect(0x0A, 0x01, 0x00, 0x02, 0x04, 0x03)
}

// A head unit that was asked for its certificate and never sends it is not
// asked for its sample rates: digital audio needs an authenticated accessory
// (US patent 7826318, step 904 before 908).
func TestNoDigitalAudioWhileAuthenticationIsUnanswered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.send(hostReport(pkt(identifyWithAuth...)))
		hu.expect(0x00, 0x02, 0x00, 0x13)
		hu.expect(0x00, 0x14)
		time.Sleep(time.Minute)
		hu.expectQuiet()
		if got := digitalAudio(st); got != "none" {
			t.Fatalf("digital audio = %q, want none", got)
		}
	})
}

// A head unit that lists the Digital Audio lingo but no device ID declines
// authentication, so there is nothing to wait for [assumed: no capture shows
// one; anthonyfletcher/podbox commit 4255947 does the same].
func TestDigitalAudioWithoutAuthentication(t *testing.T) {
	st := playing(t)
	hu := serve(t, st)
	hu.send(hostReport(pkt(identifyNoAuth...)))
	hu.expect(0x00, 0x02, 0x00, 0x13)
	hu.expect(append([]byte{0x0A, 0x04}, newTrack...)...)
	hu.send(hostReport(pkt(0x0A, 0x00, 0x00, 0x04)))
	hu.expectQuiet()
	if got := digitalAudio(st); got != "accepted" {
		t.Fatalf("digital audio = %q, want accepted", got)
	}
}

// Without the Digital Audio lingo (bit 10) nothing is asked.
func TestNoDigitalAudioWithoutTheLingo(t *testing.T) {
	st := playing(t)
	hu := serve(t, st)
	hu.send(hostReport(pkt(0x00, 0x13, 0, 0, 0, 0x15, 0, 0, 0, 0, 0, 0, 0, 0)))
	hu.expect(0x00, 0x02, 0x00, 0x13)
	hu.expectQuiet()
}

// Authentication version 1 has no signature step in oandrew/ipod: the
// certificate version alone completes it.
func TestDigitalAudioAfterVersion1Authentication(t *testing.T) {
	hu := serve(t, playing(t))
	hu.send(hostReport(pkt(0x00, 0x15, 0x01, 0x00)))
	hu.expect(0x00, 0x16, 0x00)
	hu.expect(append([]byte{0x0A, 0x04}, newTrack...)...)
}

// The iPodUSB card takes 44100 Hz only. Announcing it to a head unit that
// does not list it would play at the wrong speed, so the list is refused as
// libiap and nuxcodes/rockpod do, with iPodAck on the Digital Audio lingo.
func TestDigitalAudioRefused(t *testing.T) {
	for _, tt := range []struct {
		name   string
		answer []byte
		reply  []byte
		event  string
	}{
		{"48 kHz only", []byte{0x0A, 0x03, 0x00, 0x00, 0xBB, 0x80}, []byte{0x0A, 0x01, 0x04, 0x03},
			"digital audio: refused: head unit does not offer 44100 Hz"},
		{"no rates", []byte{0x0A, 0x03}, []byte{0x0A, 0x01, 0x04, 0x03},
			"digital audio: refused: head unit does not offer 44100 Hz"},
		{"rate refused", []byte{0x0A, 0x00, 0x02, 0x04}, nil,
			"digital audio: refused by the head unit (status 0x02 for command 0x04)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			st := playing(t)
			hu := serve(t, st)
			hu.identify()
			hu.send(hostReport(pkt(signature...)))
			hu.expect(0x00, 0x19, 0x00)
			hu.expect(append([]byte{0x0A, 0x04}, newTrack...)...)
			hu.send(hostReport(pkt(tt.answer...)))
			if tt.reply != nil {
				hu.expect(tt.reply...)
			}
			hu.expectQuiet()
			if got := digitalAudio(st); got != "refused" {
				t.Errorf("digital audio = %q, want refused", got)
			}
			expectLogged(t, st, tt.event)
		})
	}
}

// negotiate runs identification, authentication and the acknowledged rate
// announcement.
func (h *headUnit) negotiate() {
	h.t.Helper()
	h.identify()
	h.send(hostReport(pkt(signature...)))
	h.expect(0x00, 0x19, 0x00)
	h.expect(append([]byte{0x0A, 0x04}, newTrack...)...)
	h.send(hostReport(pkt(0x0A, 0x00, 0x00, 0x04)))
}

// From Digital Audio 1.01 on, TrackNewAudioAttributes goes out before every
// track (the specification as quoted in nuxcodes/rockpod iap-core.c), here
// before the track index notification. No capture shows it [assumed].
func TestEveryTrackIsAnnounced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.negotiate()
		// The phone moves on by itself, before the head unit has asked for
		// notifications.
		st.SetTrack(player.Track{Title: "Second"})
		hu.expect(append([]byte{0x0A, 0x04}, newTrack...)...)
		hu.send(hostReport(pkt(0x0A, 0x00, 0x00, 0x04)))

		hu.enterExtendedMode()
		hu.startPlayback(st)
		hu.send(hostReport(pkt(0x04, 0x00, 0x26, 0x01)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)
		st.SetTrack(player.Track{Title: "Third"})
		hu.expect(append([]byte{0x0A, 0x04}, newTrack...)...)
		hu.expect(0x04, 0x00, 0x27, 0x01, 0x00, 0x00, 0x00, 0x00)

		// Not acknowledged: sent once all the same.
		hu.expectSilence(10 * time.Second)
	})
}

// Of the phone's changes only a new track is announced: not play/pause, a
// position, a new duration or a disconnect. PlayCurrentSelection has its own
// limit (TestPlayCurrentSelectionAnnouncesTheRate).
func TestOnlyNewTracksAreAnnounced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.negotiate()
		tick := func() { t.Helper(); hu.expectSilence(time.Second) }

		for range 3 {
			hu.send(hostReport(pkt(0x04, 0x00, 0x29, 0x01))) // play/pause
			hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x29)
			tick()
		}
		st.SetPosition(90 * time.Second)
		tick()
		st.SetTrack(player.Track{Title: "Song", Artist: "Band", Album: "LP", Duration: time.Minute}) // only the duration is new
		tick()
		st.SetPlayerConnected(false)
		tick()
	})
}

// Before authentication, and after the head unit refused our rate, a new
// track is not announced.
func TestTracksAreNotAnnouncedUnlessAuthenticatedOrAccepted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.identify()
		st.SetTrack(player.Track{Title: "Second"}) // not authenticated
		hu.expectSilence(time.Second)
		hu.send(hostReport(pkt(0x0A, 0x03, 0x00, 0x00, 0xBB, 0x80)))
		hu.expect(0x0A, 0x01, 0x04, 0x03)
		hu.send(hostReport(pkt(signature...)))
		hu.expect(0x00, 0x19, 0x00)
		st.SetTrack(player.Track{Title: "Third"}) // refused
		hu.expectSilence(10 * time.Second)
	})
}

// Authenticating again without a new identification announces the rate
// again and leaves an accepted negotiation accepted, however long the second
// signature takes.
func TestAuthenticatingAgainKeepsDigitalAudio(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.negotiate()
		for _, signAfter := range []time.Duration{time.Millisecond, time.Minute} {
			hu.send(hostReport(pkt(certificate...)))
			hu.expect(0x00, 0x16, 0x00)
			hu.expect(challenge...)
			hu.expectSilence(signAfter)
			hu.send(hostReport(pkt(signature...)))
			hu.expect(0x00, 0x19, 0x00)
			hu.expect(append([]byte{0x0A, 0x04}, newTrack...)...)
			hu.send(hostReport(pkt(0x0A, 0x00, 0x00, 0x04)))
			hu.expectSilence(5 * time.Second)
			if got := digitalAudio(st); got != "accepted" {
				t.Fatalf("digital audio = %q, want accepted", got)
			}
		}
	})
}

// The rate sent in answer to the head unit's offered rates counts for the
// 5 s between announcements: the 2014 Jaguar XF offered its rates before
// authentication and sent PlayCurrentSelection right after (car test 3).
func TestPlayCurrentSelectionAfterOfferedRatesSendsNoSecondRate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.send(hostReport(pkt(append([]byte{0x0A, 0x03}, rates...)...)))
		hu.expect(append([]byte{0x0A, 0x04}, newTrack...)...)
		time.Sleep(time.Second)
		hu.send(hostReport(pkt(0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x28)
		hu.expectQuiet()
	})
}

// A head unit that was asked twice can answer twice.
func TestRepeatedSampleRatesAreIgnored(t *testing.T) {
	st := playing(t)
	hu := serve(t, st)
	hu.negotiate()
	for _, again := range [][]byte{rates, {0x00, 0x00, 0xBB, 0x80}} {
		hu.send(hostReport(pkt(append([]byte{0x0A, 0x03}, again...)...)))
		hu.expectQuiet()
		if got := digitalAudio(st); got != "accepted" {
			t.Fatalf("digital audio = %q, want accepted", got)
		}
	}
}

// Only an ACK for TrackNewAudioAttributes acknowledges the rate.
func TestOtherAcknowledgementsAreNotTheRates(t *testing.T) {
	st := playing(t)
	hu := serve(t, st)
	hu.send(hostReport(pkt(0x0A, 0x00, 0x00, 0x02)))
	hu.expectQuiet()
	if logged(st, "digital audio: head unit acknowledged 44100 Hz") {
		t.Fatal("an ACK for GetAccSampleRateCaps was logged as one for 44100 Hz")
	}
}

// The head unit can also refuse the announced rate.
func TestDigitalAudioRateRefused(t *testing.T) {
	st := playing(t)
	hu := serve(t, st)
	hu.send(hostReport(pkt(append([]byte{0x0A, 0x03}, rates...)...)))
	hu.expect(append([]byte{0x0A, 0x04}, newTrack...)...)
	hu.send(hostReport(pkt(0x0A, 0x00, 0x02, 0x04)))
	hu.expectQuiet()
	if got := digitalAudio(st); got != "refused" {
		t.Fatalf("digital audio = %q, want refused", got)
	}
}

func TestDigitalAudioIsNegotiatedAgainAfterAnUnplug(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		setUDC(st, "configured")
		hu := serve(t, st)
		for range 2 {
			hu.identify()
			hu.send(hostReport(pkt(signature...)))
			hu.expect(0x00, 0x19, 0x00)
			hu.expect(append([]byte{0x0A, 0x04}, newTrack...)...)
			hu.send(hostReport(pkt(0x0A, 0x00, 0x00, 0x04)))
			hu.expectQuiet()
			if got := digitalAudio(st); got != "accepted" {
				t.Fatalf("digital audio = %q, want accepted", got)
			}
			setUDC(st, "not attached")
			time.Sleep(5 * time.Second)
			if got := digitalAudio(st); got != "none" {
				t.Fatalf("digital audio after an unplug = %q, want none", got)
			}
			setUDC(st, "configured")
		}
	})
}

// setUDC sets the link as usblink does for a UDC state.
func setUDC(st *player.State, udc string) {
	st.UpdateLink(func(l *player.Link) { l.UDCState, l.Configured = udc, udc == "configured" })
}

// Right after AckDevAuthenticationStatus the iPod announces 44100 Hz
// without asking for the rates first. The 2014 Jaguar XF answered none of
// five GetAccSampleRateCaps, and left its silence after 0x19 each time it got
// TrackNewAudioAttributes instead (car tests 2 and 3).
func TestRateIsAnnouncedRightAfterAuthentication(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.identify()
		hu.send(hostReport(pkt(signature...)))
		hu.expect(0x00, 0x19, 0x00)
		hu.expect(append([]byte{0x0A, 0x04}, newTrack...)...)
		hu.send(hostReport(pkt(0x0A, 0x00, 0x00, 0x04)))
		hu.expectSilence(time.Minute) // no GetAccSampleRateCaps, ever
		if got := digitalAudio(st); got != "accepted" {
			t.Fatalf("digital audio = %q, want accepted", got)
		}
	})
}

// Without an AccAck the rate is resent every 2 s, 5 times at most; an ACK
// stops it. The Jaguar acknowledged only some of the TrackNewAudioAttributes
// it was sent (car test 2).
func TestRateIsResentUntilAcknowledged(t *testing.T) {
	announcement := append([]byte{0x0A, 0x04}, newTrack...)
	authenticate := func(hu *headUnit) {
		hu.identify()
		hu.send(hostReport(pkt(signature...)))
		hu.expect(0x00, 0x19, 0x00)
		hu.expect(announcement...)
	}
	t.Run("never acknowledged: 5 resends", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			st := playing(t)
			hu := serve(t, st)
			authenticate(hu)
			for range 5 {
				hu.expectSilence(1900 * time.Millisecond)
				hu.expect(announcement...)
			}
			hu.expectSilence(time.Minute)
			expectLogged(t, st, "digital audio: no ACK for 44100 Hz after 6 announcements")
			// A new track is still announced: in car test 3 the Jaguar ended its
			// wait after 0x19 on the announcement for a new track.
			st.SetTrack(player.Track{Title: "Second"})
			hu.expect(announcement...)
		})
	})
	t.Run("acknowledged after the second resend", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			st := playing(t)
			hu := serve(t, st)
			authenticate(hu)
			for range 2 {
				hu.expectSilence(1900 * time.Millisecond)
				hu.expect(announcement...)
			}
			hu.send(hostReport(pkt(0x0A, 0x00, 0x00, 0x04)))
			hu.expectSilence(time.Minute)
			if got := digitalAudio(st); got != "accepted" {
				t.Fatalf("digital audio = %q, want accepted", got)
			}
		})
	})
}

// PlayCurrentSelection is answered with the rate again, at most once per
// 5 s: alexankitty/ipod (lingo-extremote/handler.go, PlayCurrentSelection)
// does so for a Mini F56, which reopens its audio stream on it and sends the
// command again while it does. Before authentication nothing is sent.
func TestPlayCurrentSelectionAnnouncesTheRate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		selection := func() {
			t.Helper()
			hu.send(hostReport(pkt(0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF)))
			hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x28)
		}
		selection() // not authenticated
		hu.expectQuiet()
		hu.negotiate()
		selection() // the rate went out just now
		hu.expectQuiet()
		time.Sleep(5 * time.Second)
		selection()
		hu.expect(append([]byte{0x0A, 0x04}, newTrack...)...)
		selection()
		hu.expectQuiet()
	})
}
