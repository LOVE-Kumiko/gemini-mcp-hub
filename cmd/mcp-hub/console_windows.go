//go:build windows

package main

import (
	"os"
	"syscall"
)

// attachParentConsole attaches a -H=windowsgui binary back to its parent terminal
// when invoked with CLI subcommands (version / doctor / logs).
func attachParentConsole() {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	attach := kernel32.NewProc("AttachConsole")
	const attachParentProcess = ^uintptr(0)
	r, _, _ := attach.Call(attachParentProcess)
	if r == 0 {
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout = f
		os.Stderr = f
	}
}
