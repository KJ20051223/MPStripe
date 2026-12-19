//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	hkeyCurrentUser = uintptr(0x80000001)
	keyQueryValue   = uintptr(0x0001)
	keySetValue     = uintptr(0x0002)
	regSZ           = uintptr(1)
	errFileNotFound = uintptr(2)
	runSubKey       = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValueName    = "MPStripe"
)

var (
	advapi32             = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW    = advapi32.NewProc("RegOpenKeyExW")
	procRegQueryValueExW = advapi32.NewProc("RegQueryValueExW")
	procRegSetValueExW   = advapi32.NewProc("RegSetValueExW")
	procRegDeleteValueW  = advapi32.NewProc("RegDeleteValueW")
	procRegCloseKey      = advapi32.NewProc("RegCloseKey")
)

func autostartSupported() bool { return true }

func desiredRunCmd() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if abs, err := filepath.Abs(exe); err == nil {
		exe = abs
	}
	return fmt.Sprintf(`"%s" -silent`, exe), nil
}

func openRunKey(access uintptr) (uintptr, error) {
	sub, _ := syscall.UTF16PtrFromString(runSubKey)
	var hKey uintptr
	r1, _, _ := procRegOpenKeyExW.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(sub)), 0, access, uintptr(unsafe.Pointer(&hKey)))
	if r1 != 0 {
		return 0, fmt.Errorf("RegOpenKeyExW error %d", r1)
	}
	return hKey, nil
}

func isAutostartEnabled() bool {
	want, err := desiredRunCmd()
	if err != nil {
		return false
	}
	hKey, err := openRunKey(keyQueryValue)
	if err != nil {
		return false
	}
	defer procRegCloseKey.Call(hKey)

	name, _ := syscall.UTF16PtrFromString(runValueName)
	buf := make([]uint16, 1024)
	cb := uint32(len(buf) * 2)
	var valType uint32
	r1, _, _ := procRegQueryValueExW.Call(hKey, uintptr(unsafe.Pointer(name)), 0,
		uintptr(unsafe.Pointer(&valType)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&cb)))
	if r1 != 0 || cb < 2 {
		return false
	}
	got := strings.TrimSpace(syscall.UTF16ToString(buf[:cb/2]))
	return strings.EqualFold(got, want)
}

func setAutostart(enabled bool) error {
	hKey, err := openRunKey(keySetValue)
	if err != nil {
		return err
	}
	defer procRegCloseKey.Call(hKey)
	name, _ := syscall.UTF16PtrFromString(runValueName)
	if !enabled {
		r1, _, _ := procRegDeleteValueW.Call(hKey, uintptr(unsafe.Pointer(name)))
		if r1 != 0 && r1 != errFileNotFound {
			return fmt.Errorf("RegDeleteValueW error %d", r1)
		}
		return nil
	}
	cmd, err := desiredRunCmd()
	if err != nil {
		return err
	}
	data, err := syscall.UTF16FromString(cmd)
	if err != nil {
		return err
	}
	r1, _, _ := procRegSetValueExW.Call(hKey, uintptr(unsafe.Pointer(name)), 0, regSZ,
		uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)*2))
	if r1 != 0 {
		return fmt.Errorf("RegSetValueExW error %d", r1)
	}
	return nil
}
