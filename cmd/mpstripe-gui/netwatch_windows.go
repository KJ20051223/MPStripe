//go:build windows

package main

import (
	"syscall"
	"time"
)

var (
	iphlpapi             = syscall.NewLazyDLL("iphlpapi.dll")
	procNotifyAddrChange = iphlpapi.NewProc("NotifyAddrChange")
)

// watchNetworkChanges blocks on Windows kernel NotifyAddrChange (0% idle CPU)
// and triggers onChange whenever Wi-Fi connects, DHCP updates, TUN starts, or PC wakes from sleep.
func watchNetworkChanges(onChange func()) {
	go func() {
		var lastFire time.Time
		for {
			r1, _, _ := procNotifyAddrChange.Call(0, 0)
			if r1 != 0 {
				time.Sleep(5 * time.Second)
				continue
			}
			// Debounce rapid boot/TUN interface events so routes finish settling
			time.Sleep(1200 * time.Millisecond)
			if time.Since(lastFire) < 2*time.Second {
				continue
			}
			lastFire = time.Now()
			onChange()
		}
	}()
}
