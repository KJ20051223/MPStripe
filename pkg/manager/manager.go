package manager

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"mpstripe/pkg/client"
	"mpstripe/pkg/proto"
)

type State struct {
	Running  bool                 `json:"running"`
	LastErr  string               `json:"last_error,omitempty"`
	Config   client.Config        `json:"config"`
	Subflows []proto.SubflowStats `json:"subflows"`
}

type Manager struct {
	mu      sync.Mutex
	cfgPath string
	cfg     client.Config
	cl      *client.Client
	lastErr string
}

// DefaultEmptyConfig contains ZERO personal server IPs, vendor names, or PSKs.
func DefaultEmptyConfig() client.Config {
	return client.Config{
		PSK:          "",
		Relays:       []client.RelayEndpoint{},
		Forwards:     []client.ForwardRule{},
		Socks5Listen: "127.0.0.1:10808",
	}
}

func New(cfgPath string) *Manager {
	m := &Manager{cfgPath: cfgPath, cfg: DefaultEmptyConfig()}
	if raw, err := os.ReadFile(cfgPath); err == nil {
		var loaded client.Config
		if json.Unmarshal(raw, &loaded) == nil {
			m.cfg = loaded
		}
	}
	return m
}

func (m *Manager) SaveConfig(cfg client.Config) error {
	m.mu.Lock()
	wasRunning := m.cl != nil
	m.cfg = cfg
	m.cfg.StatusListen = "" // managed by GUI HTTP server
	if err := os.MkdirAll(filepath.Dir(m.cfgPath), 0700); err != nil {
		m.mu.Unlock()
		return err
	}
	raw, err := json.MarshalIndent(m.cfg, "", "  ")
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if err := os.WriteFile(m.cfgPath, raw, 0600); err != nil {
		m.mu.Unlock()
		return err
	}
	m.mu.Unlock()
	if wasRunning {
		return m.Start()
	}
	return nil
}

func (m *Manager) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cl != nil {
		m.cl.Stop()
		m.cl = nil
	}
	cfg := m.cfg
	cfg.StatusListen = ""
	cl, err := client.New(cfg)
	if err != nil {
		m.lastErr = err.Error()
		return err
	}
	if err := cl.Start(); err != nil {
		m.lastErr = err.Error()
		return err
	}
	m.cl = cl
	m.lastErr = ""
	return nil
}

func (m *Manager) Reconnect() {
	m.mu.Lock()
	cl := m.cl
	m.mu.Unlock()
	if cl != nil {
		cl.Reconnect()
	}
}

func (m *Manager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cl != nil {
		m.cl.Stop()
		m.cl = nil
	}
	m.lastErr = ""
}

func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := State{Running: m.cl != nil, LastErr: m.lastErr, Config: m.cfg}
	if m.cl != nil {
		var tmp struct {
			Subflows []proto.SubflowStats `json:"subflows"`
		}
		_ = json.Unmarshal(m.cl.StatusJSON(), &tmp)
		st.Subflows = tmp.Subflows
	}
	return st
}
