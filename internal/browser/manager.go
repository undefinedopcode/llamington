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
	"log/slog"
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
//
// A Manager runs one Chrome process at a time against one --user-data-dir.
// Switching to a different named profile closes the current Chrome (killing
// its tabs) and launches a new one against the profile's directory; the
// profile's cookies/login survive on disk, the live tab ids do not. See
// OpenWithProfile.
type Manager struct {
	cfg Config

	// lifecycle
	mu             sync.Mutex
	open           bool
	closed         bool
	shuttingDown   bool // true while shutdownLocked is running; the exit watcher ignores an exit during teardown
	chrome         *chromeProcess
	cdp            *cdpClient
	openErr        error
	launchAttempted bool // true once a launch has been tried for the current open cycle
	relaunchProfile string // profile to relaunch with after an unexpected exit; "" = default

	// currentProfile is the name of the persistent profile the running Chrome
	// was launched against, or "" for the default/ephemeral profile. A profile
	// switch is a close+reopen, so this changes only across Open/OpenWithProfile.
	currentProfile string

	// profiles is the persistent-profile store, lazily initialized on first
	// use with a projectDir supplied by the bridge. Nil until the first
	// Open/OpenWithProfile call that carries a projectDir.
	profiles     *ProfileStore
	profilesInit bool

	// tab registry (the trust boundary). tabMu guards tabs and nextTabID.
	tabMu     sync.Mutex
	tabs      map[string]*Tab
	nextTabID atomic.Int64

	// wg tracks background process-watch goroutines so Close can wait for
	// them to finish (they touch Manager state on unexpected exit).
	wg sync.WaitGroup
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

// Open launches the dedicated Chrome instance and connects the CDP client
// against the default/ephemeral profile (or the configured UserDataDir). It is
// idempotent: a successful Open is a no-op on repeat calls; a failed Open
// records the error and reports it via Status/Enabled. The projectDir scopes
// the persistent ProfileStore used by OpenWithProfile; it is unused for the
// default/ephemeral profile path.
//
// If the Manager thinks it's open but Chrome has died (e.g. killed by an OS
// suspend) and the exit watcher hasn't reconciled yet, Open tears down the
// stale state and relaunches — so a browser_* tool call self-heals instead of
// failing against a dead socket.
func (m *Manager) Open(ctx context.Context, projectDir string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return fmt.Errorf("browser: manager closed")
	}
	if m.open {
		if m.isAliveLocked() {
			return nil
		}
		// Chrome died but the watcher hasn't run shutdownLocked yet (or this is a
		// racing caller). Tear down the stale state and relaunch.
		m.shutdownLocked()
	}
	return m.launchLocked(ctx, projectDir, "")
}

// OpenWithProfile launches (or relaunches) Chrome against the named persistent
// profile's --user-data-dir. If the Manager is already running against the same
// profile, it is a no-op. If it is running against a different profile (or the
// default), the current Chrome is closed (killing its tabs) and a new one is
// launched against the profile dir — the profile's cookies/login survive on
// disk, the live tab ids do not. The profile must already exist (created via
// CreateProfile / browser_profile_create); an unknown profile is an error.
// projectDir scopes the ProfileStore root (.llamington/browser/profiles/).
func (m *Manager) OpenWithProfile(ctx context.Context, projectDir, profile string) error {
	if err := ValidateProfileName(profile); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return fmt.Errorf("browser: manager closed")
	}
	m.initProfilesLocked(projectDir)
	if !m.profiles.Exists(profile) {
		return fmt.Errorf("browser: profile %q does not exist; create it first with browser_profile_create", profile)
	}
	if m.open && m.currentProfile == profile {
		if m.isAliveLocked() {
			return nil // already running this profile
		}
		// Chrome for this profile died; tear down and relaunch below.
		m.shutdownLocked()
	}
	// Switching profiles (or recovering a dead Chrome): tear down the current
	// Chrome first.
	if m.open {
		m.shutdownLocked()
	}
	return m.launchLocked(ctx, projectDir, profile)
}

// CurrentProfile returns the name of the profile the running Chrome was launched
// against, or "" for the default/ephemeral profile. Satisfies the
// bridge.BrowserStore interface.
func (m *Manager) CurrentProfile() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.currentProfile
}

// ListProfiles returns the persistent named profiles known to the profile
// store, pruning any whose directory is missing. projectDir scopes the store
// root. Satisfies the bridge.BrowserStore interface.
func (m *Manager) ListProfiles(projectDir string) []ProfileInfo {
	m.mu.Lock()
	m.initProfilesLocked(projectDir)
	m.mu.Unlock()
	if m.profiles == nil {
		return nil
	}
	return m.profiles.List()
}

// CreateProfile creates a named persistent profile under the project's
// .llamington/browser/profiles/ and returns its --user-data-dir path. The
// profile is created on disk but Chrome is NOT launched (launch happens on
// the next browser_create_tab that names it). projectDir scopes the store
// root. url is an optional suggested login/start page. Satisfies the
// bridge.BrowserStore interface.
func (m *Manager) CreateProfile(projectDir, name, url string) (string, error) {
	m.mu.Lock()
	m.initProfilesLocked(projectDir)
	m.mu.Unlock()
	if m.profiles == nil {
		return "", fmt.Errorf("browser: profile store not initialized")
	}
	return m.profiles.Create(name, url)
}

// launchLocked starts Chrome and connects CDP. profile is "" for the
// default/ephemeral profile or a validated profile name for a persistent one.
// Caller must hold m.mu and must NOT already be open.
func (m *Manager) launchLocked(ctx context.Context, projectDir, profile string) error {
	cfg := m.cfg
	if profile != "" {
		m.initProfilesLocked(projectDir)
		if !m.profiles.Exists(profile) {
			return fmt.Errorf("browser: profile %q does not exist", profile)
		}
		cfg.UserDataDir = m.profiles.Dir(profile)
	} else if m.profiles == nil && projectDir != "" {
		// Initialize the store even on the default path so ListProfiles works
		// without a separate call.
		m.initProfilesLocked(projectDir)
	}
	// A failed launch is retryable: we clear any prior failure latch here so a
	// subsequent call (e.g. the agent retrying browser_create_tab after a launch
	// error, possibly once the underlying cause — stale DevToolsActivePort, port
	// conflict, etc. — is resolved) attempts the launch again rather than
	// replaying the recorded error forever. The callers (Open/OpenWithProfile)
	// guard against re-launching while already open via the m.open check, so
	// reaching here means we are genuinely not open and a fresh attempt is safe.
	m.launchAttempted = true
	m.openErr = nil
	proc, err := launchChrome(ctx, cfg)
	if err != nil {
		m.openErr = err
		return err
	}
	client, err := dialCDP(ctx, proc.webSocketURL, m)
	if err != nil {
		_ = proc.kill()
		_ = proc.cleanupDir()
		m.openErr = err
		return err
	}
	m.chrome = proc
	m.cdp = client
	m.openErr = nil
	m.open = true
	m.currentProfile = profile
	m.relaunchProfile = profile
	if profile != "" {
		m.profiles.Touch(profile)
	}
	// Start a background watcher that Wait()s on the Chrome process. When Chrome
	// exits unexpectedly (e.g. the OS killed it during suspend, or it crashed),
	// the watcher tears down the Manager state so the next EnsureOpen relaunches
	// cleanly instead of every tool call failing against a dead socket/port.
	// An exit during an intentional shutdown (shuttingDown/closed) is expected
	// and ignored. The watcher holds a reference to proc (not m.chrome, which
	// shutdownLocked nils), so it can still observe the process it started.
	m.wg.Add(1)
	go m.watchProcess(proc)
	return nil
}

// watchProcess blocks until the Chrome process exits, then reconciles Manager
// state. It is started by launchLocked and runs once per Chrome process. On
// unexpected exit (Manager open and not intentionally shutting down) it calls
// shutdownLocked so the next EnsureOpen relaunches; the tab registry is cleared
// (the old tab ids pointed at a dead Chrome anyway).
func (m *Manager) watchProcess(proc *chromeProcess) {
	defer m.wg.Done()
	if proc == nil || proc.cmd == nil || proc.cmd.Process == nil {
		return
	}
	_ = proc.cmd.Wait()
	close(proc.exited)

	m.mu.Lock()
	// Expected exit during an intentional shutdown: leave shutdownLocked to
	// finish. Close() also sets closed and runs shutdownLocked.
	if m.shuttingDown || m.closed {
		m.mu.Unlock()
		return
	}
	// Only reconcile if this watcher is for the CURRENT chrome process. A
	// stray exit from a previously-killed proc (e.g. a profile switch killed
	// the old Chrome and this is its late Wait return) must not tear down the
	// new one.
	if m.chrome != proc {
		m.mu.Unlock()
		return
	}
	slog.Info("browser: Chrome process exited unexpectedly; recovering", "profile", m.currentProfile)
	m.shutdownLocked()
	m.mu.Unlock()
}

// isAliveLocked reports whether the current Chrome process and CDP connection
// are both still live. Caller must hold m.mu. It returns false if there is no
// chrome/cdp, or if the process-exit watcher has already closed proc.exited, or
// if the CDP read loop has closed (c.done). This lets Open/EnsureOpen detect a
// dead Chrome and relaunch instead of failing every tool call against a dead
// socket.
func (m *Manager) isAliveLocked() bool {
	if !m.open || m.chrome == nil || m.cdp == nil {
		return false
	}
	select {
	case <-m.chrome.exited:
		return false
	default:
	}
	select {
	case <-m.cdp.done:
		return false
	default:
	}
	return true
}

// shutdownLocked tears down the current Chrome process and CDP client and clears
// the tab registry, leaving the Manager closed-but-not-closed (it can be
// re-opened). Caller must hold m.mu.
func (m *Manager) shutdownLocked() {
	m.shuttingDown = true
	defer func() { m.shuttingDown = false }()
	cdp := m.cdp
	proc := m.chrome
	m.cdp = nil
	m.chrome = nil
	m.open = false
	m.openErr = nil
	m.launchAttempted = false
	m.currentProfile = ""
	m.relaunchProfile = ""
	m.tabMu.Lock()
	m.tabs = make(map[string]*Tab)
	m.tabMu.Unlock()
	if cdp != nil {
		_ = cdp.close()
	}
	if proc != nil {
		_ = proc.kill()
		_ = proc.cleanupDir() // no-op for persistent profiles (ownDir=false)
	}
}

// initProfilesLocked lazily constructs the ProfileStore for the given
// projectDir. It re-initializes when projectDir changes so a CWD change between
// calls is honored. Caller must hold m.mu.
func (m *Manager) initProfilesLocked(projectDir string) {
	if m.profilesInit && m.profiles != nil && m.profiles.root == dirForProfiles(projectDir) {
		return
	}
	m.profiles = NewProfileStore(projectDir)
	m.profilesInit = true
}

// dirForProfiles returns the root the ProfileStore would use for projectDir,
// used only to detect a change of projectDir to re-init the store.
func dirForProfiles(projectDir string) string {
	return NewProfileStore(projectDir).Root()
}

// Enabled reports whether the manager is usable (config enabled AND Open
// succeeded AND Chrome is still alive). Satisfies the bridge.BrowserStore
// interface.
func (m *Manager) Enabled() bool {
	if !m.cfg.Enabled {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.open && m.openErr == nil && !m.closed && m.isAliveLocked()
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

// Restart forcibly tears down the current Chrome (killing its tabs) and
// relaunches against the same profile. It is the recovery entry point an agent
// can call via the browser_restart tool when it suspects the browser is wedged
// (e.g. a tab is stuck, or Chrome is alive but unresponsive). projectDir scopes
// the ProfileStore. Returns to the running profile (currentProfile, or the
// default if none).
func (m *Manager) Restart(ctx context.Context, projectDir string) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return fmt.Errorf("browser: manager closed")
	}
	profile := m.relaunchProfile
	if m.open {
		m.shutdownLocked()
	}
	err := m.launchLocked(ctx, projectDir, profile)
	m.mu.Unlock()
	return err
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
	if !m.isAliveLocked() {
		return "open but Chrome process dead (will relaunch on next use)"
	}
	m.tabMu.Lock()
	n := len(m.tabs)
	m.tabMu.Unlock()
	if m.currentProfile != "" {
		return fmt.Sprintf("ready, %d tab(s), profile=%s", n, m.currentProfile)
	}
	return fmt.Sprintf("ready, %d tab(s)", n)
}

// Close stops the CDP client, kills the Chrome process, and removes the
// ephemeral profile directory. Safe to call multiple times. It waits for the
// process-exit watcher to observe the kill before returning, so a late
// shutdownLocked from the watcher can't race a subsequent re-Open.
func (m *Manager) Close() error {
	m.mu.Lock()
	m.closed = true
	m.shutdownLocked()
	m.mu.Unlock()
	m.wg.Wait()
	return nil
}
