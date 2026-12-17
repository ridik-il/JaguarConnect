// Package web serves a small diagnostic UI and JSON API.
package web

import (
	_ "embed"
	"encoding/json"
	"net/http"

	"github.com/ridik-il/JaguarConnect/internal/headunit"
	"github.com/ridik-il/JaguarConnect/internal/player"
)

//go:embed index.html
var indexHTML []byte

// Controller sends playback commands.
type Controller interface {
	Play() error
	Pause() error
	Next() error
	Previous() error
}

// HeadUnit is the simulated head unit: commands go over iAP and Display is
// decoded from the iAP responses.
type HeadUnit interface {
	Controller
	Display() headunit.Display
}

// Handler serves the UI and API. debug sends commands straight to BlueZ;
// hu is the simulated head unit, nil outside --sim.
//
//	GET  /                     UI
//	GET  /api/state            {"player", "events", "headUnit"}
//	POST /api/debug/{cmd}      play|pause|next|previous, direct to BlueZ
//	POST /api/headunit/{cmd}   same, through the simulated head unit (iAP)
func Handler(st *player.State, debug Controller, hu HeadUnit) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, _ *http.Request) {
		resp := struct {
			Player   player.Snapshot   `json:"player"`
			Events   []player.Event    `json:"events"`
			HeadUnit *headunit.Display `json:"headUnit"`
		}{Player: st.Snapshot(), Events: st.Events()}
		if hu != nil {
			d := hu.Display()
			resp.HeadUnit = &d
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	mux.Handle("POST /api/debug/{cmd}", control(debug))
	if hu != nil {
		mux.Handle("POST /api/headunit/{cmd}", control(hu))
	}
	return mux
}

func control(c Controller) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cmds := map[string]func() error{"play": c.Play, "pause": c.Pause, "next": c.Next, "previous": c.Previous}
		f, ok := cmds[r.PathValue("cmd")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if err := f(); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
