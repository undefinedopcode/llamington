// Package browser implements an agentic browser-control subsystem backed by a
// dedicated, plugin-owned Chrome instance driven over the Chrome DevTools
// Protocol (CDP).
//
// Design (see artifact 7c314f4b22fcc90a2c370f21eaf99427):
//
//   - Process manager: locates Chrome/Chromium, launches it headless with an
//     ephemeral --user-data-dir and a random loopback --remote-debugging-port.
//     The plugin owns the child process and kills it on teardown. This gives
//     structural isolation: the instance only ever contains tabs the agent
//     created, never the user's existing browser session.
//
//   - CDP client: a thin hand-rolled JSON-RPC-over-WebSocket client using
//     gorilla/websocket (already a project dependency). It supports CDP
//     "flattened" sessions: a single browser-level WebSocket connection
//     multiplexes per-target sessions via Target.attachToTarget + sessionId.
//
//   - Tab registry (the trust boundary): an authoritative in-memory map
//     tabId -> {cdpTargetId, sessionId, ...}. Every tool call resolves through
//     the registry; unknown target ids are rejected. Tabs enter it only via
//     CreateTab (and auto-enrolled popups opened BY a registry tab). This is
//     the defense-in-depth complement to the structural isolation.
//
// The package exposes a Manager whose methods back the bridge's browser_*
// tools. It mirrors the lifecycle shape of *artifacts.Manager / *cron.Manager
// (NewManager, Open, Enabled, Status, Close) so it slots into the existing
// bridge.BrowserStore seam.
package browser

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
)

// Config configures a Manager. It is the internal counterpart to
// config.BrowserConfig; the two are mapped in config/convert.go via ToBrowser.
type Config struct {
	Enabled bool

	// ChromePath overrides the Chrome/Chromium executable. When empty, the
	// manager probes common paths (BROWSER_CHROME_PATH env, CHROME path env
	// vars, then well-known locations on Linux/macOS/Windows).
	ChromePath string

	// Headless selects headless rendering. "new" (the default, --headless=new)
	// renders with the real compositor so screenshots match a headed user.
	// Set to "" to run headed (requires a display; useful for demos).
	Headless string

	// UserDataDir overrides the ephemeral profile directory. When empty a
	// fresh temp dir is created per Open and removed on Close. A non-empty
	// value is reused across Opens and is NOT deleted on Close (useful for
	// debugging session state).
	UserDataDir string

	// ViewportWidth / ViewportHeight are forced per tab at creation via
	// Emulation.setDeviceMetricsOverride for deterministic screenshots. A
	// value of 0 means "use the default" (1366×768). A negative value (-1)
	// opts out of the override entirely, so the page tracks the real Chrome
	// window size instead (flexible mode).
	ViewportWidth  int
	ViewportHeight int

	// NavTimeoutMs is the default timeout for navigation + wait operations
	// (Page.navigate + lifecycle waiting). 0 = 30s.
	NavTimeoutMs int

	// EvaluateTimeoutMs is the default timeout for Runtime.evaluate. 0 = 20s.
	EvaluateTimeoutMs int

	// ScreenshotDir overrides where screenshot files are written. When empty
	// the OS temp dir is used.
	ScreenshotDir string

	// Headed, when true, disables the --headless flag entirely (for BROWSER_HEADED=1).
	// Overrides Headless when set.
	Headed bool
}

// Manager owns the dedicated Chrome process, the CDP client, and the tab
// registry. It is the bridge.BrowserStore implementation. A Manager is safe
// for concurrent use after Open succeeds.
type Manager struct {
	cfg Config

	// lifecycle
	mu       sync.Mutex
	open     bool
	closed   bool
	chrome   *chromeProcess
	cdp      *cdpClient
	openErr  error
	openOnce sync.Once

	// tab registry (the trust boundary). tabMu guards tabs and nextTabID.
	tabMu     sync.Mutex
	tabs      map[string]*Tab
	nextTabID atomic.Int64
}

// NewManager constructs a Manager from config. Open must be called before the
// tools are usable; Enabled reports whether Open succeeded and the config
// enabled the subsystem.
func NewManager(cfg Config) *Manager {
	return &Manager{
		cfg:  normalizeConfig(cfg),
		tabs: make(map[string]*Tab),
	}
}

func normalizeConfig(cfg Config) Config {
	if cfg.Headless == "" {
		cfg.Headless = "new"
	}
	if cfg.ViewportWidth == 0 {
		cfg.ViewportWidth = 1366
	}
	if cfg.ViewportHeight == 0 {
		cfg.ViewportHeight = 768
	}
	if cfg.NavTimeoutMs <= 0 {
		cfg.NavTimeoutMs = 30000
	}
	if cfg.EvaluateTimeoutMs <= 0 {
		cfg.EvaluateTimeoutMs = 20000
	}
	return cfg
}

// Open launches the dedicated Chrome instance and connects the CDP client.
// It is idempotent: a successful Open is a no-op on repeat calls; a failed
// Open records the error and reports it via Status/Enabled. The projectDir is
// unused for now (the browser subsystem is not project-scoped on disk) but
// accepted to satisfy the bridge store Open signature.
func (m *Manager) Open(ctx context.Context, projectDir string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return fmt.Errorf("browser: manager closed")
	}
	if m.open {
		return nil
	}
	var firstErr error
	m.openOnce.Do(func() {
		proc, err := launchChrome(ctx, m.cfg)
		if err != nil {
			m.openErr = err
			firstErr = err
			return
		}
		m.chrome = proc
		client, err := dialCDP(ctx, proc.webSocketURL, m)
		if err != nil {
			_ = proc.kill()
			m.openErr = err
			firstErr = err
			return
		}
		m.cdp = client
		m.openErr = nil
		m.open = true
	})
	// If a retry happens after a first failure, only the first error is kept
	// (openOnce guards the whole body). Callers should Close and NewManager
	// again to retry cleanly.
	return firstErr
}

// Enabled reports whether the manager is usable (config enabled AND Open
// succeeded). Satisfies the bridge.BrowserStore interface.
func (m *Manager) Enabled() bool {
	if !m.cfg.Enabled {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.open && m.openErr == nil && !m.closed
}

// BinaryPresent reports whether a Chrome/Chromium executable can be located
// with the current config/env, WITHOUT launching it. It is a cheap probe used
// at session setup to decide whether to register the browser_* tools without
// paying the cost (or taking the headless display) of an eager Open. Satisfies
// the bridge.BrowserStore interface.
func (m *Manager) BinaryPresent() bool {
	if !m.cfg.Enabled {
		return false
	}
	_, err := findChrome(m.cfg.ChromePath)
	return err == nil
}

// EnsureOpen launches the dedicated Chrome instance on first use and is a
// no-op thereafter (it delegates to the idempotent Open). It is the lazy-load
// entry point the browser_* tool handlers call before doing real work, so
// Chrome starts only when an agent actually uses a browser tool — not at
// process or session startup. Satisfies the bridge.BrowserStore interface.
func (m *Manager) EnsureOpen(ctx context.Context, projectDir string) error {
	return m.Open(ctx, projectDir)
}

// Status returns a short diagnostic string. Satisfies the bridge store
// interface; matches the shape of artifacts.Manager.Status.
func (m *Manager) Status() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return "closed"
	}
	if !m.cfg.Enabled {
		return "disabled"
	}
	if m.openErr != nil {
		return "error: " + m.openErr.Error()
	}
	if !m.open {
		return "not opened"
	}
	m.tabMu.Lock()
	n := len(m.tabs)
	m.tabMu.Unlock()
	return fmt.Sprintf("ready, %d tab(s)", n)
}

// Close stops the CDP client, kills the Chrome process, and removes the
// ephemeral profile directory. Safe to call multiple times.
func (m *Manager) Close() error {
	m.mu.Lock()
	m.closed = true
	cdp := m.cdp
	proc := m.chrome
	m.mu.Unlock()

	if cdp != nil {
		_ = cdp.close()
	}
	if proc != nil {
		_ = proc.kill()
		_ = proc.cleanupDir()
	}
	return nil
}
