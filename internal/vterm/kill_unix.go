//go:build !windows
// +build !windows

package vterm

import "syscall"

// killGroup sends SIGKILL to the entire process group led by pid.
//
// pty.Start (creack/pty StartWithSize) sets SysProcAttr.Setsid = true, so the
// child becomes a session/process-group leader and its PID equals the process
// group ID. Signalling the negative PID therefore reaches the child and all of
// its descendants (e.g. the grandchildren of `bash -c "npm run dev"`), which a
// bare kill of the direct child would leave orphaned.
func killGroup(pid int) error {
	return syscall.Kill(-pid, syscall.SIGKILL)
}
