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
	rates            = []byte{0x00, 0x00, 0x7D, 0x00, 0x00, 0x00, 0xAC, 0x44, 0x00, 0x00, 0xBB, 0x80} // 32, 44.1, 48 kHz
	newTrack         = []byte{0x00, 0x00, 0xAC, 0x44, 0, 0, 0, 0, 0, 0, 0, 0}
	announcement     = append([]byte{0x0A, 0x04}, newTrack...) // TrackNewAudioAttributes, 44100 Hz
	rateAck          = []byte{0x0A, 0x00, 0x00, 0x04}          // AccAck for TrackNewAudioAttributes
)

// trx inserts transaction ID id after the two-byte lingo and command.
func trx(id byte, cmd ...byte) []byte {
	return slices.Concat(cmd[:2], []byte{0x00, id}, cmd[2:])
}

// identify runs identification and accessory authentication up to the
// first rate announcement, without transaction IDs.
func (h *headUnit) identify() {
	h.t.Helper()
	h.send(hostReport(pkt(identifyWithAuth...)))
	h.expect(0x00, 0x02, 0x00, 0x13)
	h.expect(0x00, 0x14)
	h.send(hostReport(pkt(certificate...)))
	h.expect(0x00, 0x16, 0x00)
	h.expect(0x0A, 0x02)
	h.expect(0x00, 0x27, 0x00)
	h.expectChallenge(0x00, 0x17)
	h.expect(announcement...)
}

// After the last certificate section the iPod sends what a real iPad sent
// to a head unit that identifies as the Jaguar does (senyeah/ipod-bridge
// PLAN.md, phase 6, step 3): AckDevAuthenticationInfo, GetAccSampleRateCaps,
// GetAccessoryInfo for the capabilities, the challenge, and 20 ms later
// TrackNewAudioAttributes.
func TestAfterTheCertificateTheIPodSendsWhatAnIPadSends(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hu := serve(t, playing(t))
		hu.send(hostReport(pkt(identifyWithAuth...)))
		hu.expect(0x00, 0x02, 0x00, 0x13)
		hu.expect(0x00, 0x14)
		hu.send(hostReport(pkt(certificate...)))
		hu.expect(0x00, 0x16, 0x00)
		hu.expect(0x0A, 0x02)
		hu.expect(0x00, 0x27, 0x00)
		hu.expectChallenge(0x00, 0x17)
		challenged := time.Now()
		hu.expect(announcement...)
		if d := time.Since(challenged); d != 20*time.Millisecond {
			t.Fatalf("TrackNewAudioAttributes %v after the challenge, want 20ms", d)
		}
	})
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

// Without an AccAck the rate is repeated every 0.5 s, 40 times in all, as
// the iPad did (senyeah/ipod-bridge bridge/pod.go); an AccAck stops it.
func TestRateIsRepeatedUntilAcknowledged(t *testing.T) {
	t.Run("never acknowledged", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			st := playing(t)
			hu := serve(t, st)
			hu.identify()
			last := time.Now()
			for range 39 {
				hu.expect(announcement...)
				if d := time.Since(last); d != 500*time.Millisecond {
					t.Fatalf("announcement %v after the last, want 500ms", d)
				}
				last = time.Now()
			}
			hu.expectSilence(time.Minute)
			expectLogged(t, st, "digital audio: no ACK for 44100 Hz after 40 announcements")
			if got := digitalAudio(st); got != "requested" {
				t.Fatalf("digital audio = %q, want requested", got)
			}
		})
	})
	t.Run("acknowledged after the third", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			st := playing(t)
			hu := serve(t, st)
			hu.identify()
			for range 2 {
				hu.expectSilence(499 * time.Millisecond)
				hu.expect(announcement...)
			}
			hu.send(hostReport(pkt(rateAck...)))
			hu.expectSilence(time.Minute)
			if got := digitalAudio(st); got != "accepted" {
				t.Fatalf("digital audio = %q, want accepted", got)
			}
		})
	})
}

// The car's play starts a fresh round of announcements if the rate has
// not been acknowledged, as senyeah/ipod-bridge restarts the audio
// attributes on play (bridge/pod.go, restartAttributes). After the
// acknowledgement a play announces nothing (TestNoRateAfterTheAcknowledgement).
func TestPlayAnnouncesTheRateAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.identify()
		for range 39 {
			hu.expect(announcement...)
		}
		hu.expectSilence(time.Minute)
		hu.enterExtendedMode()
		hu.send(hostReport(pkt(0x04, 0x00, 0x28, 0xFF, 0xFF, 0xFF, 0xFF)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x28)
		hu.expect(announcement...)
		hu.expectSilence(499 * time.Millisecond)
		hu.expect(announcement...)
		hu.send(hostReport(pkt(rateAck...)))
		hu.expectSilence(time.Minute)
		if got := digitalAudio(st); got != "accepted" {
			t.Fatalf("digital audio = %q, want accepted", got)
		}
	})
}

// The Jaguar acknowledges the rate only after its signature, 56-57 s after
// the challenge (car test 4), long after the 40 sends. So 0x19 starts the
// announcement again when no AccAck has come, with the same repeats.
func TestRateIsAnnouncedAgainAfterTheSignature(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.identify()
		for range 39 {
			hu.expect(announcement...)
		}
		hu.expectSilence(36 * time.Second)
		hu.send(hostReport(pkt(signature...)))
		hu.expect(0x00, 0x19, 0x00)
		signed := time.Now()
		hu.expect(announcement...)
		if d := time.Since(signed); d != 20*time.Millisecond {
			t.Fatalf("TrackNewAudioAttributes %v after 0x19, want 20ms", d)
		}
		hu.expect(announcement...) // 0.5 s later
		hu.send(hostReport(pkt(rateAck...)))
		hu.expectSilence(time.Minute)
		if got := digitalAudio(st); got != "accepted" {
			t.Fatalf("digital audio = %q, want accepted", got)
		}
	})
}

// A signature during a running announcement starts a fresh one: 20 ms
// after 0x19, then 40 sends in all.
func TestSignatureStartsAFreshAnnouncement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hu := serve(t, playing(t))
		hu.identify()
		for range 29 {
			hu.expect(announcement...)
		}
		hu.send(hostReport(pkt(signature...)))
		hu.expect(0x00, 0x19, 0x00)
		signed := time.Now()
		hu.expect(announcement...)
		if d := time.Since(signed); d != 20*time.Millisecond {
			t.Fatalf("TrackNewAudioAttributes %v after 0x19, want 20ms", d)
		}
		for range 39 {
			hu.expect(announcement...)
		}
		hu.expectSilence(time.Minute)
	})
}

// negotiate runs identification, the acknowledged rate announcement and
// the signature, in the order of the Jaguar.
func (h *headUnit) negotiate() {
	h.t.Helper()
	h.identify()
	h.send(hostReport(pkt(rateAck...)))
	h.send(hostReport(pkt(signature...)))
	h.expect(0x00, 0x19, 0x00)
}

// After the AccAck the rate is not sent again in that identification: not
// for a new track, not for PlayCurrentSelection, not after the signature.
// The head unit of senyeah/ipod-bridge acknowledged only the first in each
// connection (PLAN.md, phase 10).
func TestNoRateAfterTheAcknowledgement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.negotiate()
		st.SetTrack(player.Track{Title: "Second"})
		hu.expectSilence(time.Second)

		hu.enterExtendedMode()
		hu.startPlayback(st) // PlayCurrentSelection
		hu.send(hostReport(pkt(0x04, 0x00, 0x26, 0x01)))
		hu.expect(0x04, 0x00, 0x01, 0x00, 0x00, 0x26)
		st.SetTrack(player.Track{Title: "Third"})
		hu.expect(0x04, 0x00, 0x27, 0x01, 0x00, 0x00, 0x01, 0xF7) // index 503, no rate
		hu.expectSilence(time.Minute)
		if got := digitalAudio(st); got != "accepted" {
			t.Fatalf("digital audio = %q, want accepted", got)
		}
	})
}

// A new identification starts over, also without an unplug.
func TestNewIdentificationAnnouncesTheRateAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		for range 2 {
			hu.identify()
			if got := digitalAudio(st); got != "requested" {
				t.Fatalf("digital audio = %q, want requested", got)
			}
			hu.send(hostReport(pkt(rateAck...)))
			hu.expectQuiet()
			if got := digitalAudio(st); got != "accepted" {
				t.Fatalf("digital audio = %q, want accepted", got)
			}
		}
		expectLogged(t, st,
			"digital audio: announcing 44100 Hz",
			"digital audio: head unit acknowledged 44100 Hz",
		)
	})
}

// A new identification also ends an unacknowledged announcement: only the
// new one runs.
func TestNewIdentificationEndsTheRunningAnnouncement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hu := serve(t, playing(t))
		hu.identify()
		hu.expectSilence(300 * time.Millisecond)
		hu.identify() // 320 ms after the first announcement
		for range 2 {
			hu.expectSilence(499 * time.Millisecond)
			hu.expect(announcement...)
		}
	})
}

// identifyIDPS runs IDPS and accessory authentication with a one-packet
// certificate, up to the first rate announcement. Every packet then carries
// a transaction ID: an answer repeats the request's, our own requests count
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
	h.expect(0x0A, 0x02, 0x00, 0x02)
	h.expect(0x00, 0x27, 0x00, 0x03, 0x00)
	h.expectChallenge(0x00, 0x17, 0x00, 0x01)
	h.expect(trx(4, announcement...)...)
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
			synctest.Test(t, func(t *testing.T) {
				st := playing(t)
				hu := serve(t, st)
				hu.identifyIDPS(tt.certificate)
				hu.send(hostReport(pkt(trx(4, rateAck...)...)))
				hu.send(hostReport(pkt(trx(1, signature...)...)))
				hu.expect(0x00, 0x19, 0x00, 0x01, 0x00)
				hu.expectSilence(time.Minute)
				if got := digitalAudio(st); got != "accepted" {
					t.Fatalf("digital audio = %q, want accepted", got)
				}
			})
		})
	}
}

// The head unit may answer GetAccSampleRateCaps and GetAccessoryInfo, as the
// 2014 Jaguar XF offered its rates (car test 4). The answers are logged, get
// no reply and start no second announcement.
func TestAnswersToTheIPodsQuestionsAreLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.identify()
		hu.send(hostReport(pkt(append([]byte{0x0A, 0x03}, rates...)...)))
		hu.send(hostReport(pkt(0x00, 0x28, 0x00, 0x00, 0x00, 0x00, 0x01))) // RetAccessoryInfo: capabilities
		hu.expectSilence(499 * time.Millisecond)
		hu.expect(announcement...) // the running one
		hu.send(hostReport(pkt(rateAck...)))
		hu.send(hostReport(pkt(0x0A, 0x03, 0x00, 0x00, 0xBB, 0x80))) // 48 kHz only
		hu.expectSilence(time.Minute)
		if got := digitalAudio(st); got != "accepted" {
			t.Fatalf("digital audio = %q, want accepted", got)
		}
		expectLogged(t, st,
			"digital audio: head unit offers [32000 44100 48000] Hz",
			"digital audio: head unit offers [48000] Hz",
			"head unit sent RetAccessoryInfo 00 28 00 00 00 00 01",
		)
	})
}

// A head unit that was asked for its certificate and never sends it is not
// sent the rate: digital audio needs an authenticated accessory (US patent
// 7826318, step 904 before 908).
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
	hu.expect(announcement...)
	hu.send(hostReport(pkt(rateAck...)))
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
	hu.expect(announcement...)
}

// Authenticating again without a new identification asks the same
// questions but does not announce an acknowledged rate again [assumed: no
// capture shows a second authentication].
func TestAuthenticatingAgainKeepsDigitalAudio(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.negotiate()
		hu.send(hostReport(pkt(certificate...)))
		hu.expect(0x00, 0x16, 0x00)
		hu.expect(0x0A, 0x02)
		hu.expect(0x00, 0x27, 0x00)
		hu.expectChallenge(0x00, 0x17)
		hu.expectSilence(time.Minute)
		hu.send(hostReport(pkt(signature...)))
		hu.expect(0x00, 0x19, 0x00)
		if got := digitalAudio(st); got != "accepted" {
			t.Fatalf("digital audio = %q, want accepted", got)
		}
	})
}

// Only an AccAck for TrackNewAudioAttributes answers the rate: a failed
// GetAccSampleRateCaps is logged and the announcement goes on.
func TestOtherAcknowledgementsAreNotTheRates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.identify()
		hu.send(hostReport(pkt(0x0A, 0x00, 0x00, 0x02)))
		hu.send(hostReport(pkt(0x0A, 0x00, 0x04, 0x02)))
		hu.expectSilence(499 * time.Millisecond)
		hu.expect(announcement...)
		if got := digitalAudio(st); got != "requested" {
			t.Fatalf("digital audio = %q, want requested", got)
		}
		expectLogged(t, st, "digital audio: status 0x04 for command 0x02")
	})
}

// The head unit can refuse the announced rate; that ends the announcement.
// A head unit that offers its rates before it identifies is sent the rate
// at once.
func TestDigitalAudioRateRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		hu := serve(t, st)
		hu.send(hostReport(pkt(append([]byte{0x0A, 0x03}, rates...)...)))
		hu.expect(announcement...)
		hu.send(hostReport(pkt(0x0A, 0x00, 0x02, 0x04)))
		hu.expectSilence(time.Minute)
		if got := digitalAudio(st); got != "refused" {
			t.Fatalf("digital audio = %q, want refused", got)
		}
		expectLogged(t, st, "digital audio: refused by the head unit (status 0x02)")
	})
}

func TestDigitalAudioIsNegotiatedAgainAfterAnUnplug(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := playing(t)
		setUDC(st, "configured")
		hu := serve(t, st)
		for range 2 {
			hu.identify()
			hu.send(hostReport(pkt(rateAck...)))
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
