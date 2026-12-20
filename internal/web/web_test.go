package web_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ridik-il/JaguarConnect/internal/headunit"
	"github.com/ridik-il/JaguarConnect/internal/player"
	"github.com/ridik-il/JaguarConnect/internal/web"
)

type ctl struct {
	calls []string
	err   error
}

func (c *ctl) do(s string) error { c.calls = append(c.calls, s); return c.err }
func (c *ctl) Play() error       { return c.do("play") }
func (c *ctl) Pause() error      { return c.do("pause") }
func (c *ctl) Next() error       { return c.do("next") }
func (c *ctl) Previous() error   { return c.do("previous") }
func (c *ctl) Press(b headunit.Button) error {
	if b != headunit.ButtonNext {
		return headunit.ErrUnknownButton
	}
	return c.do("button " + string(b))
}
func (c *ctl) Display() headunit.Display {
	return headunit.Display{Title: "on the car display"}
}

func TestStateAPI(t *testing.T) {
	st := player.New()
	st.SetPlayerConnected(true)
	st.SetTrack(player.Track{Title: "夜に駆ける"})
	st.Logf("test", "hello")
	h := web.Handler(st, &ctl{}, &ctl{})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/state", nil))
	var got struct {
		Player   player.Snapshot   `json:"player"`
		Events   []player.Event    `json:"events"`
		HeadUnit *headunit.Display `json:"headUnit"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Player.Track.Title != "夜に駆ける" || len(got.Events) != 1 || got.HeadUnit == nil || got.HeadUnit.Title != "on the car display" {
		t.Fatalf("state = %+v", got)
	}
}

func TestControlsAreSeparate(t *testing.T) {
	debug, car := &ctl{}, &ctl{}
	h := web.Handler(player.New(), debug, car)
	for _, tt := range []struct {
		path string
		code int
	}{
		{"/api/debug/next", http.StatusNoContent},
		{"/api/headunit/play", http.StatusNoContent},
		{"/api/headunit/button/next", http.StatusNoContent},
		{"/api/headunit/button/eject", http.StatusNotFound},
		{"/api/debug/explode", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", tt.path, nil))
		if rec.Code != tt.code {
			t.Fatalf("POST %s = %d, want %d", tt.path, rec.Code, tt.code)
		}
	}
	if strings.Join(debug.calls, ",") != "next" || strings.Join(car.calls, ",") != "play,button next" {
		t.Fatalf("debug=%v car=%v", debug.calls, car.calls)
	}

	debug.err = errors.New("no Bluetooth media player")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/debug/play", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("failed command = %d, want 502", rec.Code)
	}
}

func TestWithoutSimulatorThereIsNoHeadUnit(t *testing.T) {
	h := web.Handler(player.New(), &ctl{}, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/headunit/play", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST /api/headunit/play = %d, want 404", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "JaguarConnect") {
		t.Fatalf("GET / = %d", rec.Code)
	}
}

// deploy/bin/jaguarconnect-diag reads these names.
func TestSessionFactsInStateAPI(t *testing.T) {
	st := player.New()
	st.NewHeadUnitSession()
	st.UpdateHeadUnit(func(h *player.HeadUnit) { h.TextRequests, h.LastControl = 3, "next" })
	rec := httptest.NewRecorder()
	web.Handler(st, &ctl{}, nil).ServeHTTP(rec, httptest.NewRequest("GET", "/api/state", nil))
	const want = `"headUnit":{"session":1,"textRequests":3,"controlsOK":0,"controlsFailed":0,"lastControl":"next","lastControlOK":false,"digitalAudio":"none"}`
	if !strings.Contains(rec.Body.String(), want) {
		t.Fatalf("state = %s, want %s in player", rec.Body, want)
	}
}
