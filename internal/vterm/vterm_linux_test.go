//go:build linux
// +build linux

package vterm

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"testing"
	"time"
)

// procAlive reports whether a PID has a live (non-reaped) entry in /proc.
// A killed process is reparented to init and reaped, so its /proc entry
// disappears; a zombie would still show a "Z" state, which we treat as dead.
func procAlive(pid int) bool {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	// /proc/<pid>/stat: "pid (comm) STATE ...". comm may contain spaces/parens,
	// so find the last ')' and read the state field after it.
	s := string(data)
	if i := lastIndexByte(s, ')'); i >= 0 && i+2 < len(s) {
		state := s[i+2]
		return state != 'Z'
	}
	return true
}

func lastIndexByte(s string, b byte) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == b {
			return i
		}
	}
	return -1
}

var grandchildRe = regexp.MustCompile(`GRANDCHILD:(\d+)`)

// TestKill_ProcessGroup verifies that Kill() terminates grandchildren, not just
// the direct child. A shell backgrounds a long sleep and prints its PID; after
// Kill() the sleep (a grandchild of the test process) must be gone.
func TestKill_ProcessGroup(t *testing.T) {
	vt, err := New("bash", []string{"-c", "sleep 300 & echo GRANDCHILD:$!; wait"})
	if err != nil {
		t.Fatalf("failed to create vterm: %v", err)
	}
	defer vt.Close()

	// Wait for the shell to print the backgrounded child's PID.
	var pid int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		m := grandchildRe.FindStringSubmatch(vt.Snapshot())
		if m != nil {
			pid, _ = strconv.Atoi(m[1])
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatalf("never captured grandchild PID; snapshot: %q", vt.Snapshot())
	}

	if !procAlive(pid) {
		t.Fatalf("grandchild %d should be alive before kill", pid)
	}

	if err := vt.Kill(); err != nil {
		t.Fatalf("Kill() returned error: %v", err)
	}

	// The grandchild should die shortly after the group is signalled.
	gone := false
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !procAlive(pid) {
			gone = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !gone {
		t.Fatalf("grandchild %d survived process-group kill", pid)
	}
}
