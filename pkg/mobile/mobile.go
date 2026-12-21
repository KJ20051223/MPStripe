package mobile

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"runtime/debug"
	"sync"

	"mpstripe/pkg/client"
	"mpstripe/pkg/manager"
	"mpstripe/pkg/webui"
)

var (
	mu       sync.Mutex
	active   *client.Client
	dashMgr  *manager.Manager
	dashLn   net.Listener
	dashOnce sync.Once
)

// StartDashboard starts the embedded local WebUI and MPStripe manager for iOS/mobile apps.
// Returns an empty string on success or an error message on failure.
func StartDashboard(uiAddr string, cfgPath string) string {
	var startErr error
	dashOnce.Do(func() {
		debug.SetGCPercent(65)
		debug.SetMemoryLimit(48 << 20)
		mgr := manager.New(cfgPath)
		if st := mgr.State(); st.Config.PSK != "" && len(st.Config.Relays) > 0 {
			_ = mgr.Start()
		}
		ln, err := net.Listen("tcp", uiAddr)
		if err != nil {
			startErr = err
			return
		}
		dashMgr = mgr
		dashLn = ln
		handler := webui.NewHandler(mgr, webui.Options{
			OnQuit: func() { mgr.Stop() },
		})
		go func() { _ = http.Serve(ln, handler) }()
	})
	if startErr != nil {
		return startErr.Error()
	}
	return ""
}

// ReconnectDashboard drops and immediately redials all subflows (e.g. on Wi-Fi/5G switch).
func ReconnectDashboard() {
	if dashMgr != nil {
		dashMgr.Reconnect()
	}
}

// StopDashboard stops active multipath tunnels managed by the dashboard.
func StopDashboard() {
	if dashMgr != nil {
		dashMgr.Stop()
	}
}

// SetBackgroundMode tunes Go memory limit and releases unused heap pages back to iOS
// when entering background so Jetsam is far less likely to terminate the app.
func SetBackgroundMode(bg bool) {
	if bg {
		debug.SetMemoryLimit(24 << 20)
		runtime.GC()
		debug.FreeOSMemory()
	} else {
		debug.SetMemoryLimit(48 << 20)
	}
}

// DashboardSummary returns a compact one-line live status string for iOS PiP overlay.
func DashboardSummary() string {
	if dashMgr == nil {
		return "核心启动中"
	}
	st := dashMgr.State()
	if !st.Running {
		return "待启动聚合"
	}
	alive, total := 0, 0
	var minRTT float64
	for _, sf := range st.Subflows {
		total++
		if sf.Alive {
			alive++
			if sf.RTTMs > 0 && (minRTT == 0 || sf.RTTMs < minRTT) {
				minRTT = sf.RTTMs
			}
		}
	}
	if total == 0 {
		return "运行中 · 连接前置..."
	}
	if minRTT > 0 {
		return fmt.Sprintf("%d/%d 路在线 · %.0fms", alive, total, minRTT)
	}
	return fmt.Sprintf("%d/%d 路在线", alive, total)
}

// Start starts a standalone client from a raw JSON config (for PacketTunnelProvider).
func Start(configJSON string) error {
	mu.Lock()
	defer mu.Unlock()
	if active != nil {
		active.Stop()
		active = nil
	}
	var cfg client.Config
	if err := json.Unmarshal([]byte(configJSON), &cfg); err != nil {
		return err
	}
	cl, err := client.New(cfg)
	if err != nil {
		return err
	}
	if err := cl.Start(); err != nil {
		return err
	}
	active = cl
	return nil
}

// Stop shuts down the standalone client.
func Stop() {
	mu.Lock()
	defer mu.Unlock()
	if active != nil {
		active.Stop()
		active = nil
	}
}

// StatusJSON returns live subflow stats as JSON.
func StatusJSON() string {
	mu.Lock()
	cl := active
	mu.Unlock()
	if cl == nil {
		return `{"running":false,"subflows":[]}`
	}
	return string(cl.StatusJSON())
}
