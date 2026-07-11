//go:build windows
// +build windows

package vterm

import "os"

// killGroup falls back to killing just the given process on platforms without
// POSIX process-group semantics. (The PTY backend is effectively Unix-only, so
// this exists to keep the package compiling for other GOOS builds.)
func killGroup(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}
