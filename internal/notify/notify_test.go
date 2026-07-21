package notify

import (
	"sync"
	"testing"
)

// TestNilNotifierIsNoOp verifies that a disabled (nil) Notifier is safe to call
// — every code path holds a *Notifier that may be nil, so the methods must be
// nil-safe rather than forcing every caller to nil-check.
func TestNilNotifierIsNoOp(t *testing.T) {
	var n *Notifier
	// Must not panic on any event.
	n.Notify(EventTurnEnd, "done")
	n.Notify(EventAskQuestion, "")
	n.Notify(EventPermissionRequest, "bash")
}

// TestDisabledEventSuppressed verifies that an event whose toggle is false is
// never delivered. We can't easily observe beeep.Notify without a daemon, so
// we assert at the gate level: Notify returns early before dispatching.
func TestDisabledEventSuppressed(t *testing.T) {
	n := New(Config{
		Enabled:           true,
		TurnEnd:           false, // disabled
		AskQuestion:       true,
		PermissionRequest: true,
	})
	if n == nil {
		t.Fatal("New returned nil for Enabled=true")
	}
	if n.enabled[EventTurnEnd] {
		t.Fatal("TurnEnd should be disabled")
	}
	// Calling Notify on a disabled event must be a no-op (no panic, no dispatch).
	n.Notify(EventTurnEnd, "should not fire")
}

// TestNewDisabledReturnsNil verifies the master switch returns a nil Notifier
// so downstream callers skip all work.
func TestNewDisabledReturnsNil(t *testing.T) {
	if n := New(Config{Enabled: false}); n != nil {
		t.Fatalf("expected nil Notifier when disabled, got %v", n)
	}
}

// TestSpliceDetail covers the body-formatting helper used to merge per-call
// detail into the default message template.
func TestSpliceDetail(t *testing.T) {
	cases := []struct {
		body, detail, want string
	}{
		{"%s", "hello", "hello"},
		{"Turn: %s", "done", "Turn: done"},
		{"fixed body", "ignored", "fixed body: ignored"}, // no %s -> append
		{"", "just detail", "just detail"},
	}
	for _, c := range cases {
		if got := spliceDetail(c.body, c.detail); got != c.want {
			t.Errorf("spliceDetail(%q, %q) = %q, want %q", c.body, c.detail, got, c.want)
		}
	}
}

// TestConcurrentNotify ensures Notify is safe under concurrent calls — the
// agent loop and tool callbacks can fire events from multiple goroutines.
func TestConcurrentNotify(t *testing.T) {
	n := New(Config{
		Enabled:           true,
		TurnEnd:           true,
		AskQuestion:       true,
		PermissionRequest: true,
	})
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n.Notify(EventTurnEnd, "concurrent")
		}()
	}
	wg.Wait()
}