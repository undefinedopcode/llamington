package llamington

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/vterm"
)

// TestWaitForExit_TimeoutReturnsSnapshot verifies that a wait timeout no longer
// returns a bare error: it kills the process and returns the captured output
// plus a "[timed out ...]" note so the model can act on the partial result.
func TestWaitForExit_TimeoutReturnsSnapshot(t *testing.T) {
	h := NewHandlers()

	vt, err := vterm.New("bash", []string{"-c", "echo marker-line; sleep 60"})
	if err != nil {
		t.Fatalf("failed to create vterm: %v", err)
	}
	h.terminals["t1"] = &terminal{id: "t1", vt: vt}
	defer vt.Close()

	// Give the shell a moment to emit its output.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(vt.Snapshot(), "marker-line") {
		time.Sleep(50 * time.Millisecond)
	}

	timeoutMS := 200
	req, _ := json.Marshal(acp.TerminalWaitForExitRequest{
		TerminalID: "t1",
		TimeoutMS:  &timeoutMS,
	})

	res, err := h.handleTerminalWaitForExit(context.Background(), req)
	if err != nil {
		t.Fatalf("expected no error on timeout, got: %v", err)
	}

	resp, ok := res.(*acp.TerminalWaitForExitResponse)
	if !ok {
		t.Fatalf("expected *TerminalWaitForExitResponse, got %T", res)
	}
	if !strings.Contains(resp.Output, "marker-line") {
		t.Fatalf("expected partial output in response, got: %q", resp.Output)
	}
	if !strings.Contains(resp.Output, "timed out after 200ms") {
		t.Fatalf("expected timeout note in response, got: %q", resp.Output)
	}
	if !strings.Contains(resp.Output, "process killed") {
		t.Fatalf("expected 'process killed' note, got: %q", resp.Output)
	}

	// The process must actually be killed by the timeout path.
	select {
	case <-vt.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("process was not killed after wait timeout")
	}
}

// TestRelease_ClosesOutsideLock checks that release removes the terminal from
// the map and tears it down without deadlocking. The critical section was
// narrowed so Close() runs outside terminalsMu.
func TestRelease_ClosesOutsideLock(t *testing.T) {
	h := NewHandlers()

	vt, err := vterm.New("sleep", []string{"30"})
	if err != nil {
		t.Fatalf("failed to create vterm: %v", err)
	}
	h.terminals["t2"] = &terminal{id: "t2", vt: vt}

	req, _ := json.Marshal(acp.TerminalReleaseRequest{TerminalID: "t2"})

	done := make(chan struct{})
	go func() {
		_, _ = h.handleTerminalRelease(context.Background(), req)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("handleTerminalRelease did not return in time")
	}

	h.terminalsMu.RLock()
	_, stillThere := h.terminals["t2"]
	h.terminalsMu.RUnlock()
	if stillThere {
		t.Fatal("terminal was not removed from the map after release")
	}
}
