//go:build !windows

package main

import "errors"

func autostartSupported() bool { return false }
func isAutostartEnabled() bool { return false }
func setAutostart(bool) error  { return errors.New("autostart is only supported on Windows") }
