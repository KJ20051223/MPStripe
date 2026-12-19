package webui

import (
	_ "embed"
	"encoding/json"
	"net/http"

	"mpstripe/pkg/client"
	"mpstripe/pkg/manager"
)

//go:embed ui.html
var uiHTML []byte

type Options struct {
	AutostartSupported func() bool
	IsAutostartEnabled func() bool
	SetAutostart       func(bool) error
	OnQuit             func()
}

type stateResp struct {
	manager.State
	AutostartSupported bool `json:"autostart_supported"`
	AutostartEnabled   bool `json:"autostart_enabled"`
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func NewHandler(mgr *manager.Manager, opts Options) http.Handler {
	buildState := func() stateResp {
		sup := opts.AutostartSupported != nil && opts.AutostartSupported()
		en := sup && opts.IsAutostartEnabled != nil && opts.IsAutostartEnabled()
		return stateResp{State: mgr.State(), AutostartSupported: sup, AutostartEnabled: en}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(uiHTML)
	})
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, buildState())
	})
	mux.HandleFunc("/api/config", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"error": "POST required"})
			return
		}
		var cfg client.Config
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		if err := mgr.SaveConfig(cfg); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "state": buildState()})
	})
	mux.HandleFunc("/api/start", func(w http.ResponseWriter, r *http.Request) {
		if err := mgr.Start(); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "state": buildState()})
	})
	mux.HandleFunc("/api/stop", func(w http.ResponseWriter, r *http.Request) {
		mgr.Stop()
		writeJSON(w, 200, map[string]any{"ok": true, "state": buildState()})
	})
	mux.HandleFunc("/api/reconnect", func(w http.ResponseWriter, r *http.Request) {
		mgr.Reconnect()
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("/api/autostart", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || opts.SetAutostart == nil {
			writeJSON(w, 400, map[string]string{"error": "not supported"})
			return
		}
		var req struct{ Enabled bool `json:"enabled"` }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		if err := opts.SetAutostart(req.Enabled); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		en := opts.IsAutostartEnabled != nil && opts.IsAutostartEnabled()
		writeJSON(w, 200, map[string]any{"ok": true, "autostart_enabled": en})
	})
	mux.HandleFunc("/api/quit", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]bool{"ok": true})
		if opts.OnQuit != nil {
			go opts.OnQuit()
		}
	})
	return mux
}
