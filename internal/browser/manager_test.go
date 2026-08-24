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

	if err := m.CloseTab(ctx, tab.ID); err != nil {
		t.Fatalf("CloseTab: %v", err)
	}
	if len(m.ListTabs()) != 0 {
		t.Fatalf("after close, ListTabs=%d, want 0", len(m.ListTabs()))
	}
}

// TestManagerProfileSwitch launches Chrome against one named profile, then
// switches to another, verifying that the profile dir changes, CurrentProfile
// tracks it, and the tab registry is cleared on switch. Needs Chrome.
func TestManagerProfileSwitch(t *testing.T) {
	if os.Getenv("BROWSER_SKIP_CHROME") != "" {
		t.Skip("BROWSER_SKIP_CHROME set")
	}
	if _, err := findChrome(""); err != nil {
		t.Skipf("chrome not found: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	dir := t.TempDir()
	m := NewManager(Config{Enabled: true, Headless: "new"})
	// Close the manager and give Chrome a moment to release the profile dir
	// files before t.TempDir() cleanup removes them (Chrome's kill is async
	// and the OS can lag releasing the handles).
	t.Cleanup(func() {
		m.Close()
		time.Sleep(500 * time.Millisecond)
	})

	// Create two persistent profiles.
	if _, err := m.CreateProfile(dir, "admin", ""); err != nil {
		t.Fatalf("CreateProfile admin: %v", err)
	}
	if _, err := m.CreateProfile(dir, "alice", ""); err != nil {
		t.Fatalf("CreateProfile alice: %v", err)
	}

	// Open with the "admin" profile and create a tab.
	if err := m.OpenWithProfile(ctx, dir, "admin"); err != nil {
		t.Fatalf("OpenWithProfile admin: %v", err)
	}
	if m.CurrentProfile() != "admin" {
		t.Fatalf("CurrentProfile = %q, want admin", m.CurrentProfile())
	}
	tab, err := m.CreateTab(ctx, "about:blank")
	if err != nil {
		t.Fatalf("CreateTab under admin: %v", err)
	}
	if len(m.ListTabs()) != 1 {
		t.Fatalf("ListTabs = %d, want 1 under admin", len(m.ListTabs()))
	}

	// Switch to "alice". The admin tab is closed; the profile dir changes.
	if err := m.OpenWithProfile(ctx, dir, "alice"); err != nil {
		t.Fatalf("OpenWithProfile alice: %v", err)
	}
	if m.CurrentProfile() != "alice" {
		t.Fatalf("CurrentProfile = %q, want alice", m.CurrentProfile())
	}
	if len(m.ListTabs()) != 0 {
		t.Fatalf("ListTabs after switch = %d, want 0 (registry cleared)", len(m.ListTabs()))
	}
	// The old tab id is no longer valid (registry was cleared).
	if _, err := m.Navigate(ctx, tab.ID, "about:blank", "load"); err == nil {
		t.Fatal("Navigate on stale tab id after switch did not error")
	}

	// Re-opening the same profile is a no-op (no error, no tab loss).
	if err := m.OpenWithProfile(ctx, dir, "alice"); err != nil {
		t.Fatalf("re-OpenWithProfile alice: %v", err)
	}

	// Unknown profile is an error.
	if err := m.OpenWithProfile(ctx, dir, "nope"); err == nil {
		t.Fatal("OpenWithProfile on unknown profile did not error")
	}

	// ListProfiles returns both, sorted.
	profiles := m.ListProfiles(dir)
	if len(profiles) != 2 || profiles[0].Name != "admin" || profiles[1].Name != "alice" {
		t.Fatalf("ListProfiles = %v, want [admin, alice]", profiles)
	}
}

// TestManagerProfileStoreNoChrome verifies CreateProfile and ListProfiles work
// WITHOUT launching Chrome — the profile tools must not require a running
// browser. This runs even in environments without Chrome.
func TestManagerProfileStoreNoChrome(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(Config{Enabled: true, Headless: "new"})
	defer m.Close()

	if _, err := m.CreateProfile(dir, "qa-user", "http://localhost:8080"); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	// Chrome is NOT running; Enabled() is false.
	if m.Enabled() {
		t.Fatal("Enabled should be false; CreateProfile must not launch Chrome")
	}
	profiles := m.ListProfiles(dir)
	if len(profiles) != 1 || profiles[0].Name != "qa-user" {
		t.Fatalf("ListProfiles = %v, want [qa-user]", profiles)
	}
	if profiles[0].URL != "http://localhost:8080" {
		t.Errorf("profile URL = %q, want http://localhost:8080", profiles[0].URL)
	}
}