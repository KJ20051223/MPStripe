package main

import (
	"flag"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"time"

	"mpstripe/pkg/manager"
	"mpstripe/pkg/webui"
)

func defaultConfigPath() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "MPStripe", "config.json")
	}
	return "config.json"
}

func openBrowser(url string) {
	switch runtime.GOOS {
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		_ = exec.Command("open", url).Start()
	default:
		_ = exec.Command("xdg-open", url).Start()
	}
}

func main() {
	debug.SetGCPercent(60)
	debug.SetMemoryLimit(48 << 20)
	uiAddr := flag.String("ui", "127.0.0.1:28080", "local dashboard listen addr")
	cfgFlag := flag.String("c", defaultConfigPath(), "config json path")
	silent := flag.Bool("silent", false, "do not auto-open browser on startup")
	flag.Parse()

	// Single-instance check: if already running in background, just open its dashboard.
	ln, err := net.Listen("tcp", *uiAddr)
	if err != nil {
		if !*silent {
			openBrowser("http://" + *uiAddr + "/")
		}
		return
	}

	mgr := manager.New(*cfgFlag)
	autoStart := func() {
		st := mgr.State()
		if st.Config.PSK == "" || len(st.Config.Relays) == 0 {
			return
		}
		for i := 0; i < 6; i++ {
			if err := mgr.Start(); err == nil {
				return
			}
			time.Sleep(2 * time.Second)
		}
	}
	go autoStart()

	watchNetworkChanges(func() {
		st := mgr.State()
		if st.Running {
			mgr.Reconnect()
		} else if st.Config.PSK != "" && len(st.Config.Relays) > 0 {
			_ = mgr.Start()
		}
	})

	handler := webui.NewHandler(mgr, webui.Options{
		AutostartSupported: autostartSupported,
		IsAutostartEnabled: isAutostartEnabled,
		SetAutostart:       setAutostart,
		OnQuit: func() {
			time.Sleep(150 * time.Millisecond)
			mgr.Stop()
			_ = ln.Close()
			os.Exit(0)
		},
	})

	if !*silent {
		go func() {
			time.Sleep(300 * time.Millisecond)
			openBrowser("http://" + *uiAddr + "/")
		}()
	}
	_ = http.Serve(ln, handler)
}
