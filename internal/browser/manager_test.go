package browser

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// TestManagerSmoke launches a real headless Chrome instance via the Manager,
// creates a tab, evaluates JS, takes a screenshot, and reads the console.
//
// It is skipped unless Chrome is reachable (BROWSER_CHROME_PATH set, or a
// known install exists) — i.e. it runs on a dev machine but not in a bare CI
// environment without Chrome. Set BROWSER_SKIP_CHROME=1 to force-skip.
func TestManagerSmoke(t *testing.T) {
	if os.Getenv("BROWSER_SKIP_CHROME") != "" {
		t.Skip("BROWSER_SKIP_CHROME set")
	}
	if os.Getenv("BROWSER_CHROME_PATH") == "" {
		// Probe for a known install; skip if none so this test is portable.
		if _, err := findChrome(""); err != nil {
			t.Skipf("chrome not found: %v", err)
		}
	}

	m := NewManager(Config{
		Enabled:           true,
		NavTimeoutMs:      20000,
		EvaluateTimeoutMs: 15000,
	})
	defer m.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	if err := m.Open(ctx, ""); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !m.Enabled() {
		t.Fatalf("manager not enabled after Open: %s", m.Status())
	}
	t.Logf("status: %s", m.Status())

	// Create a tab to about:blank.
	tab, err := m.CreateTab(ctx, "about:blank")
	if err != nil {
		t.Fatalf("CreateTab: %v", err)
	}
	t.Logf("created tab %s (target=%s session=%s)", tab.ID, tab.TargetID, tab.SessionID)

	// Evaluate a simple expression.
	got, err := m.Evaluate(ctx, tab.ID, "1 + 1", false)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if got != "2" {
		t.Fatalf("Evaluate 1+1 = %q, want 2", got)
	}

	// Set the document title and read it back.
	_, err = m.Evaluate(ctx, tab.ID, `document.title = "smoke-test"`, false)
	if err != nil {
		t.Fatalf("Evaluate set title: %v", err)
	}

	// Emit a console.log and an error, then read the console buffer.
	_, _ = m.Evaluate(ctx, tab.ID, `console.log("hello from smoke")`, false)
	_, _ = m.Evaluate(ctx, tab.ID, `console.error("deliberate error")`, false)
	// Give the event loop a moment to flush the buffer.
	time.Sleep(200 * time.Millisecond)

	entries, _, err := m.Console(tab.ID, "", false, 0)
	if err != nil {
		t.Fatalf("Console: %v", err)
	}
	if len(entries) < 2 {
		t.Fatalf("expected >=2 console entries, got %d: %+v", len(entries), entries)
	}
	foundLog, foundErr := false, false
	for _, e := range entries {
		if strings.Contains(e.Text, "hello from smoke") {
			foundLog = true
		}
		if strings.Contains(e.Text, "deliberate error") {
			foundErr = true
		}
	}
	if !foundLog || !foundErr {
		t.Fatalf("did not find both console entries; log=%v err=%v entries=%+v", foundLog, foundErr, entries)
	}

	// Errors-only filter.
	errs, _, err := m.Console(tab.ID, "error", false, 0)
	if err != nil {
		t.Fatalf("Console(error): %v", err)
	}
	if len(errs) == 0 {
		t.Fatalf("expected >=1 error entry, got 0")
	}

	// Screenshot to a temp dir.
	dir := t.TempDir()
	m.cfg.ScreenshotDir = dir
	path, err := m.Screenshot(ctx, tab.ID, false, "", "jpeg", 75)
	if err != nil {
		t.Fatalf("Screenshot: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat screenshot: %v", err)
	}
	if info.Size() < 100 {
		t.Fatalf("screenshot too small (%d bytes): %s", info.Size(), path)
	}
	t.Logf("screenshot: %s (%d bytes)", path, info.Size())

	// TabsState snapshot.
	states := m.TabsState()
	if len(states) != 1 || states[0].ID != tab.ID {
		t.Fatalf("TabsState mismatch: %+v", states)
	}
	if states[0].ConsoleErrors < 1 {
		t.Fatalf("TabsState consoleErrors=%d, want >=1", states[0].ConsoleErrors)
	}

	// List tabs.
	tabs := m.ListTabs()
	if len(tabs) != 1 {
		t.Fatalf("ListTabs: got %d, want 1", len(tabs))
	}

	// Unknown tab id is rejected (trust boundary).
	if _, err := m.Evaluate(ctx, "nope", "1", false); err == nil {
		t.Fatalf("Evaluate on unknown tab id did not error")
	}

	// Close the tab.
	if err := m.CloseTab(ctx, tab.ID); err != nil {
		t.Fatalf("CloseTab: %v", err)
	}
	if len(m.ListTabs()) != 0 {
		t.Fatalf("after close, ListTabs=%d, want 0", len(m.ListTabs()))
	}
}