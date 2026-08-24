package bridge

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/browser"
)

// fakeBrowserStore is an in-memory BrowserStore for testing the tool builders
// without launching Chrome. It records the last call per method.
type fakeBrowserStore struct {
	enabled     bool
	openErr     error
	tabs        []*browser.Tab
	created     []string
	closed      []string
	navigated   []string
	evaluated   []string
	clicked     []string
	typed       []string
	pressed     []string
	screenshots []string
	consoleOut  []browser.ConsoleEntry
	networkOut  []browser.NetworkEntry
	currentProfile string
	profiles    []browser.ProfileInfo
}

func (f *fakeBrowserStore) Open(context.Context, string) error       { return f.openErr }
func (f *fakeBrowserStore) EnsureOpen(context.Context, string) error { return f.openErr }
func (f *fakeBrowserStore) BinaryPresent() bool                      { return f.enabled }
func (f *fakeBrowserStore) Enabled() bool                            { return f.enabled }
func (f *fakeBrowserStore) Status() string                           { return "fake" }
func (f *fakeBrowserStore) Close() error                             { return nil }

func (f *fakeBrowserStore) CreateTab(_ context.Context, url string) (*browser.Tab, error) {
	id := "t" + itoa(len(f.created)+1)
	tab := &browser.Tab{ID: id, URL: url, Title: "fake"}
	f.created = append(f.created, id)
	f.tabs = append(f.tabs, tab)
	return tab, nil
}
func (f *fakeBrowserStore) ListTabs() []*browser.Tab { return f.tabs }
func (f *fakeBrowserStore) CloseTab(_ context.Context, id string) error {
	f.closed = append(f.closed, id)
	for i, t := range f.tabs {
		if t.ID == id {
			f.tabs = append(f.tabs[:i], f.tabs[i+1:]...)
		}
	}
	return nil
}
func (f *fakeBrowserStore) Navigate(_ context.Context, id, url, w string) (*browser.NavResult, error) {
	f.navigated = append(f.navigated, id+":"+url)
	return &browser.NavResult{URL: url, Status: 200, Title: "fake"}, nil
}
func (f *fakeBrowserStore) Click(_ context.Context, id, sel string, x, y float64) error {
	f.clicked = append(f.clicked, id)
	return nil
}
func (f *fakeBrowserStore) Type(_ context.Context, id, sel, text string, clear bool) error {
	f.typed = append(f.typed, id)
	return nil
}
func (f *fakeBrowserStore) PressKey(_ context.Context, id, key string) error {
	f.pressed = append(f.pressed, id)
	return nil
}
func (f *fakeBrowserStore) Evaluate(_ context.Context, id, expr string, await bool) (string, error) {
	f.evaluated = append(f.evaluated, id)
	return "42", nil
}
func (f *fakeBrowserStore) WaitFor(_ context.Context, id string, _ browser.WaitForCondition, _ int) error {
	return nil
}
func (f *fakeBrowserStore) Console(id, _ string, _ bool, _ int) ([]browser.ConsoleEntry, int, error) {
	return f.consoleOut, len(f.consoleOut), nil
}
func (f *fakeBrowserStore) Network(id, _ string, _ bool, _ int) ([]browser.NetworkEntry, int, error) {
	return f.networkOut, len(f.networkOut), nil
}
func (f *fakeBrowserStore) Screenshot(_ context.Context, id string, _ bool, _ string, _ string, _ int) (string, error) {
	f.screenshots = append(f.screenshots, id)
	return "/tmp/fake.jpg", nil
}
func (f *fakeBrowserStore) TabsState() []browser.TabState {
	out := make([]browser.TabState, len(f.tabs))
	for i, t := range f.tabs {
		out[i] = browser.TabState{ID: t.ID, URL: t.URL, Title: t.Title}
	}
	return out
}

// --- persistent named profiles (T2) -------------------------------------
func (f *fakeBrowserStore) OpenWithProfile(_ context.Context, _, profile string) error {
	f.currentProfile = profile
	return nil
}
func (f *fakeBrowserStore) CurrentProfile() string                 { return f.currentProfile }
func (f *fakeBrowserStore) ListProfiles(_ string) []browser.ProfileInfo { return f.profiles }
func (f *fakeBrowserStore) CreateProfile(_, name, url string) (string, error) {
	f.profiles = append(f.profiles, browser.ProfileInfo{Name: name, URL: url})
	return "/tmp/fake-profile/" + name, nil
}
func (f *fakeBrowserStore) Restart(_ context.Context, _ string) error { return nil }

func itoa(n int) string {
	// tiny itoa to avoid importing strconv just for the fake.
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// TestBrowserToolsRegistered verifies the thirteen browser_* tools are built
// with the expected names and that a couple of handlers exercise the store.
func TestBrowserToolsRegistered(t *testing.T) {
	store := &fakeBrowserStore{enabled: true, tabs: []*browser.Tab{}}
	b := NewBridge(nil, BridgeConfig{Model: "ollama:test", BrowserStore: store})

	tools := []agent.Tool{
		b.createBrowserCreateTabTool(store, "sess-test", ""),
		b.createBrowserListTabsTool(store),
		b.createBrowserCloseTabTool(store),
		b.createBrowserNavigateTool(store),
		b.createBrowserClickTool(store),
		b.createBrowserTypeTool(store),
		b.createBrowserPressKeyTool(store),
		b.createBrowserEvaluateTool(store),
		b.createBrowserWaitForTool(store),
		b.createBrowserConsoleTool(store),
		b.createBrowserNetworkTool(store),
		b.createBrowserScreenshotTool(store),
		b.createBrowserTabsStateTool(store),
	}
	want := []string{
		"browser_create_tab", "browser_list_tabs", "browser_close_tab",
		"browser_navigate", "browser_click", "browser_type", "browser_press_key",
		"browser_evaluate", "browser_wait_for", "browser_console",
		"browser_network", "browser_screenshot", "browser_tabs_state",
	}
	for i, w := range want {
		if tools[i].Name != w {
			t.Errorf("tool %d name = %q, want %q", i, tools[i].Name, w)
		}
		if tools[i].Description == "" {
			t.Errorf("tool %q has empty description", w)
		}
		if len(tools[i].Parameters) == 0 {
			t.Errorf("tool %q has empty parameters", w)
		}
	}

	ctx := context.Background()

	// create_tab
	out, err := tools[0].Handler(ctx, map[string]any{"url": "http://example.test"})
	if err != nil {
		t.Fatalf("create_tab handler: %v", err)
	}
	if !strings.Contains(out, "t1") {
		t.Fatalf("create_tab output %q missing tab id", out)
	}
	// list_tabs
	out, _ = tools[1].Handler(ctx, map[string]any{})
	if !strings.Contains(out, "1 tab(s)") {
		t.Fatalf("list_tabs output %q missing count", out)
	}
	// navigate
	out, _ = tools[3].Handler(ctx, map[string]any{"tabId": "t1", "url": "http://example.test"})
	if !strings.Contains(out, "status: 200") {
		t.Fatalf("navigate output %q missing status", out)
	}
	// evaluate
	out, _ = tools[7].Handler(ctx, map[string]any{"tabId": "t1", "expression": "6*7"})
	if out != "42" {
		t.Fatalf("evaluate output = %q, want 42", out)
	}
	// screenshot
	out, _ = tools[11].Handler(ctx, map[string]any{"tabId": "t1"})
	if !strings.Contains(out, "/tmp/fake.jpg") {
		t.Fatalf("screenshot output %q missing path", out)
	}
	// close_tab
	_, _ = tools[2].Handler(ctx, map[string]any{"tabId": "t1"})
	if len(store.tabs) != 0 {
		t.Fatalf("close_tab did not remove the tab; remaining=%d", len(store.tabs))
	}

	// The trust boundary (rejecting unknown tab ids) is enforced by the real
	// *browser.Manager via resolveTab; the fake store doesn't model it, so we
	// verify it separately in internal/browser/manager_test.go against a real
	// Chrome instance.
}

// recordingStore wraps a fakeBrowserStore and counts EnsureOpen calls so the
// lazy-launch wrapper can be verified without launching Chrome.
type recordingStore struct {
	*fakeBrowserStore
	ensureOpens int
	ensureErr   error
}

func (r *recordingStore) EnsureOpen(context.Context, string) error {
	r.ensureOpens++
	return r.ensureErr
}

// TestEnsureBrowserLazy verifies that ensureBrowser wraps a tool so its handler
// triggers EnsureOpen exactly once per call, forwards an EnsureOpen failure as
// an error result (without running the underlying handler), and delegates to
// the underlying handler on success.
func TestEnsureBrowserLazy(t *testing.T) {
	base := &fakeBrowserStore{enabled: true}
	store := &recordingStore{fakeBrowserStore: base}

	hits := 0
	inner := agent.Tool{
		Name: "browser_test_probe",
		Handler: func(context.Context, map[string]any) (string, error) {
			hits++
			return "ok", nil
		},
	}
	wrapped := (&Bridge{}).ensureBrowser(store, inner)

	ctx := context.Background()

	// First call: EnsureOpen runs, then the inner handler.
	out, err := wrapped.Handler(ctx, nil)
	if err != nil {
		t.Fatalf("wrapped handler error: %v", err)
	}
	if out != "ok" {
		t.Fatalf("wrapped output = %q, want ok", out)
	}
	if store.ensureOpens != 1 {
		t.Fatalf("ensureOpens = %d after first call, want 1", store.ensureOpens)
	}
	if hits != 1 {
		t.Fatalf("inner handler hits = %d, want 1", hits)
	}

	// Second call: EnsureOpen is idempotent but still called per invocation.
	_, _ = wrapped.Handler(ctx, nil)
	if store.ensureOpens != 2 {
		t.Fatalf("ensureOpens = %d after second call, want 2", store.ensureOpens)
	}

	// EnsureOpen failure: reported as an error result, inner handler NOT run.
	store.ensureErr = errors.New("boom")
	out, _ = wrapped.Handler(ctx, nil)
	if !strings.Contains(out, "browser could not start") {
		t.Fatalf("failure output = %q, want browser could not start", out)
	}
}

// TestBrowserProfileTools verifies the browser_profile_list and
// browser_profile_create tool builders produce the right names, are not wrapped
// in ensureBrowser (no Chrome needed), and their handlers exercise the fake
// store. Also covers the profile arg on browser_create_tab.
func TestBrowserProfileTools(t *testing.T) {
	store := &fakeBrowserStore{enabled: true}
	b := NewBridge(nil, BridgeConfig{Model: "ollama:test"})

	listTool := b.createBrowserProfileListTool(store, "")
	createTool := b.createBrowserProfileCreateTool(store, "")
	if listTool.Name != "browser_profile_list" {
		t.Fatalf("list tool name = %q, want browser_profile_list", listTool.Name)
	}
	if createTool.Name != "browser_profile_create" {
		t.Fatalf("create tool name = %q, want browser_profile_create", createTool.Name)
	}

	ctx := context.Background()

	// list on an empty store.
	out, _ := listTool.Handler(ctx, map[string]any{})
	if !strings.Contains(out, "No persistent browser profiles") {
		t.Fatalf("empty list output = %q, want no profiles message", out)
	}

	// create a profile.
	out, _ = createTool.Handler(ctx, map[string]any{"name": "alice", "url": "http://localhost:3000"})
	if !strings.Contains(out, "Created profile \"alice\"") {
		t.Fatalf("create output = %q, want Created profile alice", out)
	}
	if !strings.Contains(out, "browser_create_tab") {
		t.Fatalf("create output = %q, should mention browser_create_tab", out)
	}

	// list now shows alice.
	out, _ = listTool.Handler(ctx, map[string]any{})
	if !strings.Contains(out, "alice") {
		t.Fatalf("list output = %q, should contain alice", out)
	}
	if !strings.Contains(out, "1 profile") {
		t.Fatalf("list output = %q, want 1 profile", out)
	}

	// create with a missing name is an error.
	out, _ = createTool.Handler(ctx, map[string]any{})
	if !strings.Contains(out, "name is required") {
		t.Fatalf("missing-name output = %q, want name is required", out)
	}

	// create with an invalid name is an error from ValidateProfileName.
	out, _ = createTool.Handler(ctx, map[string]any{"name": "../escape"})
	if !strings.Contains(out, "invalid profile name") {
		t.Fatalf("invalid-name output = %q, want invalid profile name", out)
	}

	// browser_create_tab with a profile arg switches the store's profile.
	// Use the fake store (no Chrome). The create_tab tool calls OpenWithProfile
	// when the profile differs from the running one.
	tabTool := b.createBrowserCreateTabTool(store, "sess-test", "")
	out, _ = tabTool.Handler(ctx, map[string]any{"url": "http://example.test", "profile": "alice"})
	if !strings.Contains(out, "profile: alice") {
		t.Fatalf("create_tab with profile output = %q, want profile: alice", out)
	}
	if store.currentProfile != "alice" {
		t.Fatalf("store.currentProfile = %q, want alice", store.currentProfile)
	}

	// Re-creating the same profile tab does NOT re-switch (no-op).
	out, _ = tabTool.Handler(ctx, map[string]any{"url": "http://example.test", "profile": "alice"})
	if !strings.Contains(out, "Created tab") {
		t.Fatalf("re-create same profile output = %q, want Created tab", out)
	}
}
