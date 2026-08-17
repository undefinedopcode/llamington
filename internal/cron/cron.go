// Package cron provides a scheduled-prompt store: the agent creates one-off or
// recurring entries whose prompt fires as a full agent turn in the owning
// session. It is the in-process equivalent of a personal crontab that triggers
// an agent prompt instead of a shell command.
//
// Storage is hybrid and mirrors internal/artifacts: project-local by default
// (.llamington/cron.json under the session CWD), falling back to a user-global
// location (~/.llamington/cron.json) when no project directory is available.
//
// The Manager implements bridge.CronScheduler (the interface defined in
// internal/bridge so core never imports this package — mirroring the
// SubagentRunner / ArtifactStore seams). The composition root constructs the
// Manager and injects a FireFunc that closes over the session layer; the
// Manager never imports internal/session, which keeps the dependency graph
// acyclic.
package cron

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Config holds cron store configuration.
type Config struct {
	// Enabled controls whether the cron store is active.
	Enabled bool `json:"enabled" yaml:"enabled"`

	// Dir overrides the on-disk root for the global schedule file. When empty,
	// the global store lives under ~/.llamington/.
	Dir string `json:"dir,omitempty" yaml:"dir"`

	// MaxSchedules caps the number of schedules per project. 0 = unlimited.
	MaxSchedules int `json:"maxSchedules,omitempty" yaml:"maxSchedules"`

	// MaxQueueDepth caps how many fired prompts may be queued for a single
	// session. A cron fire that would exceed this is treated as a skip.
	// 0 = use the default (8).
	MaxQueueDepth int `json:"maxQueueDepth,omitempty" yaml:"maxQueueDepth"`

	// AllowInterrupt permits the "interrupt" collision policy. Off by default
	// because interrupt cancels (and discards) the active turn's work.
	AllowInterrupt bool `json:"allowInterrupt,omitempty" yaml:"allowInterrupt"`

	// CatchUpOnRestart, when true, replays one missed fire per entry after
	// downtime (capped at catchUpCap). Off by default.
	CatchUpOnRestart bool `json:"catchUpOnRestart,omitempty" yaml:"catchUpOnRestart"`
}

// DefaultConfig returns sensible defaults for cron.
func DefaultConfig() Config {
	return Config{
		Enabled:       true,
		MaxSchedules:  32,
		MaxQueueDepth: 8,
	}
}

const catchUpCap = 3

// FireFunc delivers a fired prompt to its owning session. The composition root
// supplies this; it closes over the session manager and the engine's prompt
// enqueue path. policy is the entry's collision policy. The Manager calls it
// from its ticker goroutine.
type FireFunc func(sessionID, prompt, policy string)

// Entry is one scheduled prompt.
type Entry struct {
	ID              string    `json:"id"`
	Title           string    `json:"title"`
	Prompt          string    `json:"prompt"`
	Schedule        string    `json:"schedule"`        // crontab 5-field or duration
	OneOff          bool      `json:"oneOff"`          // single-fire then auto-delete
	CollisionPolicy string    `json:"collisionPolicy"` // queue | skip | interrupt
	NextFire        time.Time `json:"nextFire"`
	LastFire        time.Time `json:"lastFire"`
	Paused          bool      `json:"paused"`
	RunCount        int       `json:"runCount"`
	SessionID       string    `json:"sessionId"`
	Project         string    `json:"project,omitempty"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// CreateArgs holds parameters for Create.
type CreateArgs struct {
	Title           string
	Prompt          string
	Schedule        string
	OneOff          bool
	CollisionPolicy string
	SessionID       string
	Project         string
}

// UpdateArgs holds the optional fields for Update. Pointer fields are nil when
// the caller wants to keep the existing value.
type UpdateArgs struct {
	ID              string
	Prompt          *string
	Schedule        *string
	CollisionPolicy *string
}

// ListArgs filters the list result.
type ListArgs struct {
	SessionID string
	Paused    *bool // nil = all, true = paused only, false = active only
}

// Manager is the scheduled-prompt store. It is safe for concurrent use. A
// single shared instance is injected into each engine (see Engine.SetCronScheduler)
// so schedules are visible process-wide. The ticker loop runs in a goroutine
// started by Start and stopped by Close.
type Manager struct {
	config   Config
	fire     FireFunc
	notify   func(title, summary string) // optional; nil = no notifications
	now      func() time.Time            // injectable clock for tests

	mu      sync.Mutex
	entries map[string]*Entry
	// projectCounts caches per-project schedule counts for the MaxSchedules cap.
	projectCounts map[string]int

	storePath string // absolute path to cron.json (global)
	localDir  string // project-local .llamington dir (may be "")
	enabled   bool
	loadErr   error

	tickerCancel context.CancelFunc
	wg           sync.WaitGroup
}

// NewManager creates a new cron manager. The store is not usable until Open is
// called, and the ticker does not run until Start is called.
func NewManager(config Config) *Manager {
	return &Manager{
		config:        config,
		entries:       make(map[string]*Entry),
		projectCounts: make(map[string]int),
		enabled:       config.Enabled,
		now:           time.Now,
	}
}

// SetFireFunc injects the fire callback. Must be called before Start. Required
// for the ticker to deliver prompts; a nil FireFunc makes fires no-ops (logged).
func (m *Manager) SetFireFunc(fn FireFunc) { m.fire = fn }

// SetNotifier injects an optional notification callback fired when a cron
// prompt runs or is skipped (so the user is alerted even when not watching).
// title is the entry title; summary is a short human string.
func (m *Manager) SetNotifier(fn func(title, summary string)) { m.notify = fn }

// Open resolves and creates the on-disk store and loads existing schedules.
// projectDir scopes schedules to .llamington/ under it; when empty, schedules
// fall back to the global location. Open is idempotent and safe to call once
// per session; it does not fail session creation on error (the manager is
// marked disabled instead).
func (m *Manager) Open(ctx context.Context, projectDir string) error {
	if !m.enabled {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.TempDir()
	}
	globalRoot := m.config.Dir
	if globalRoot == "" {
		globalRoot = filepath.Join(home, ".llamington")
	}
	if err := os.MkdirAll(globalRoot, 0o755); err != nil {
		m.loadErr = fmt.Errorf("create cron dir %q: %w", globalRoot, err)
		m.enabled = false
		slog.Warn("cron disabled: cannot create dir", "error", m.loadErr)
		return nil
	}
	m.storePath = filepath.Join(globalRoot, "cron.json")
	if projectDir != "" {
		m.localDir = filepath.Join(projectDir, ".llamington")
		if err := os.MkdirAll(m.localDir, 0o755); err != nil {
			slog.Warn("cron: cannot create project-local dir", "error", err)
			m.localDir = ""
		}
	}
	if err := m.load(); err != nil {
		slog.Warn("cron: failed to load store, starting empty", "error", err)
		m.entries = make(map[string]*Entry)
	}
	// Recompute next-fire for entries whose next-fire is in the past.
	now := m.now()
	for _, e := range m.entries {
		if e.Paused {
			continue
		}
		if e.NextFire.IsZero() || e.NextFire.Before(now) {
			m.recomputeNext(e, now)
		}
	}
	slog.Debug("cron opened", "entries", len(m.entries), "store", m.storePath, "local", m.localDir)
	return nil
}

// load reads the JSON store into m.entries, pruning entries whose owning
// session no longer exists is the caller's job (the manager has no session
// knowledge). Entries are loaded as-is; stale ones are paused on first fire
// attempt when the session lookup fails (handled by the FireFunc).
func (m *Manager) load() error {
	if m.storePath == "" {
		return nil
	}
	data, err := os.ReadFile(m.storePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var entries []*Entry
	if err := json.Unmarshal(data, &entries); err != nil {
		return err
	}
	m.entries = make(map[string]*Entry, len(entries))
	m.projectCounts = make(map[string]int)
	for _, e := range entries {
		m.entries[e.ID] = e
		if e.Project != "" {
			m.projectCounts[e.Project]++
		}
	}
	return nil
}

// save writes the store atomically.
func (m *Manager) save() error {
	if m.storePath == "" {
		return nil
	}
	entries := make([]*Entry, 0, len(m.entries))
	for _, e := range m.entries {
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].CreatedAt.Before(entries[j].CreatedAt)
	})
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.storePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, m.storePath)
}

// Enabled reports whether the store is usable.
func (m *Manager) Enabled() bool { return m.enabled }

// Status returns a short diagnostic string.
func (m *Manager) Status() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.enabled {
		if m.loadErr != nil {
			return fmt.Sprintf("disabled: %v", m.loadErr)
		}
		return "disabled"
	}
	return fmt.Sprintf("enabled, %d schedules", len(m.entries))
}

// Start launches the ticker goroutine that fires due entries. It returns
// immediately. Call Close to stop. Start is idempotent (a second call is a
// no-op). The ticker checks every 15 seconds; schedules are minute-granular at
// finest for crontab expressions, so this is responsive enough without busy
// looping.
func (m *Manager) Start(ctx context.Context) {
	if !m.enabled || m.tickerCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	m.tickerCancel = cancel
	m.wg.Add(1)
	go m.run(ctx)
}

const tickInterval = 15 * time.Second

func (m *Manager) run(ctx context.Context) {
	defer m.wg.Done()
	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.fireDue()
		}
	}
}

// fireDue fires every entry whose NextFire is at or before now, recomputes the
// next fire (recurring) or deletes (one-off), and persists. The FireFunc is
// called without holding the entry lock for the duration of the prompt (it
// returns immediately after enqueuing).
func (m *Manager) fireDue() {
	now := m.now()
	m.mu.Lock()
	var due []*Entry
	for _, e := range m.entries {
		if e.Paused {
			continue
		}
		if !e.NextFire.IsZero() && !e.NextFire.After(now) {
			due = append(due, e)
		}
	}
	m.mu.Unlock()

	for _, e := range due {
		m.fireOne(e, now)
	}
	if len(due) > 0 {
		if err := m.save(); err != nil {
			slog.Warn("cron: save after fire failed", "error", err)
		}
	}
}

func (m *Manager) fireOne(e *Entry, now time.Time) {
	policy := e.CollisionPolicy
	if policy == "" {
		policy = CollisionPolicyQueue
	}
	slog.Info("cron firing", "id", e.ID, "title", e.Title, "session", e.SessionID, "policy", policy)

	m.mu.Lock()
	e.LastFire = now
	e.RunCount++
	// Recompute next fire before releasing the lock so a long-running prompt
	// doesn't cause a duplicate fire on the next tick.
	if e.OneOff {
		delete(m.entries, e.ID)
		if e.Project != "" {
			if c, ok := m.projectCounts[e.Project]; ok && c > 0 {
				m.projectCounts[e.Project] = c - 1
			}
		}
		m.mu.Unlock()
		m.deliver(e, policy)
		return
	}
	m.recomputeNext(e, now)
	m.mu.Unlock()

	m.deliver(e, policy)
}

// deliver invokes the fire callback if present. The FireFunc is expected to
// enqueue the prompt (not block on it). If the session is gone or the fire is
// dropped per the skip policy, the FireFunc handles that and returns; we log.
func (m *Manager) deliver(e *Entry, policy string) {
	if m.fire == nil {
		slog.Warn("cron: no fire func set; dropping fire", "id", e.ID)
		if m.notify != nil {
			m.notify(e.Title, "cron fire dropped (no fire func configured)")
		}
		return
	}
	m.fire(e.SessionID, e.Prompt, policy)
	if m.notify != nil {
		m.notify(e.Title, "cron prompt fired")
	}
}

// recomputeNext sets e.NextFire to the next time after now per e.Schedule. For
// one-off entries this computes the single fire time (the entry is deleted
// after firing, so no further recompute happens). Assumes the caller holds
// the lock.
func (m *Manager) recomputeNext(e *Entry, now time.Time) {
	next, err := nextFire(e.Schedule, now)
	if err != nil {
		slog.Warn("cron: bad schedule, pausing entry", "id", e.ID, "schedule", e.Schedule, "error", err)
		e.Paused = true
		e.NextFire = time.Time{}
		return
	}
	e.NextFire = next
}

// Create adds a new scheduled prompt and returns its metadata.
func (m *Manager) Create(ctx context.Context, args CreateArgs) (*Entry, error) {
	if !m.enabled {
		return nil, fmt.Errorf("cron not enabled")
	}
	args.Title = strings.TrimSpace(args.Title)
	if args.Title == "" {
		return nil, fmt.Errorf("title is required")
	}
	args.Prompt = strings.TrimSpace(args.Prompt)
	if args.Prompt == "" {
		return nil, fmt.Errorf("prompt is required")
	}
	args.Schedule = strings.TrimSpace(args.Schedule)
	if args.Schedule == "" {
		return nil, fmt.Errorf("schedule is required")
	}
	if _, err := nextFire(args.Schedule, m.now()); err != nil {
		return nil, fmt.Errorf("invalid schedule: %w", err)
	}
	policy := args.CollisionPolicy
	if policy == "" {
		policy = CollisionPolicyQueue
	}
	if !validPolicy(policy, m.config.AllowInterrupt) {
		return nil, fmt.Errorf("unsupported collision policy %q", policy)
	}
	if policy == CollisionPolicyInterrupt && !m.config.AllowInterrupt {
		return nil, fmt.Errorf("interrupt policy is not allowed by config")
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	// Enforce the per-project cap.
	if m.config.MaxSchedules > 0 && args.Project != "" {
		if m.projectCounts[args.Project] >= m.config.MaxSchedules {
			return nil, fmt.Errorf("max schedules (%d) reached for this project", m.config.MaxSchedules)
		}
	}
	now := m.now()
	e := &Entry{
		ID:              newID(),
		Title:           args.Title,
		Prompt:          args.Prompt,
		Schedule:        args.Schedule,
		OneOff:          args.OneOff,
		CollisionPolicy: policy,
		SessionID:       args.SessionID,
		Project:         args.Project,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	m.recomputeNext(e, now)
	m.entries[e.ID] = e
	if e.Project != "" {
		m.projectCounts[e.Project]++
	}
	if err := m.save(); err != nil {
		delete(m.entries, e.ID)
		if e.Project != "" {
			m.projectCounts[e.Project]--
		}
		return nil, fmt.Errorf("persist schedule: %w", err)
	}
	return e, nil
}

// Update mutates an existing entry's prompt, schedule, and/or collision policy.
func (m *Manager) Update(ctx context.Context, args UpdateArgs) (*Entry, error) {
	if !m.enabled {
		return nil, fmt.Errorf("cron not enabled")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[args.ID]
	if !ok {
		return nil, fmt.Errorf("schedule %q not found", args.ID)
	}
	if args.Prompt != nil {
		p := strings.TrimSpace(*args.Prompt)
		if p == "" {
			return nil, fmt.Errorf("prompt cannot be empty")
		}
		e.Prompt = p
	}
	if args.Schedule != nil {
		s := strings.TrimSpace(*args.Schedule)
		if s == "" {
			return nil, fmt.Errorf("schedule cannot be empty")
		}
		if _, err := nextFire(s, m.now()); err != nil {
			return nil, fmt.Errorf("invalid schedule: %w", err)
		}
		e.Schedule = s
		// Changing the schedule resets the next-fire from now.
		m.recomputeNext(e, m.now())
		e.Paused = false // a schedule change implicitly resumes
	}
	if args.CollisionPolicy != nil {
		p := *args.CollisionPolicy
		if !validPolicy(p, m.config.AllowInterrupt) {
			return nil, fmt.Errorf("unsupported collision policy %q", p)
		}
		if p == CollisionPolicyInterrupt && !m.config.AllowInterrupt {
			return nil, fmt.Errorf("interrupt policy is not allowed by config")
		}
		e.CollisionPolicy = p
	}
	e.UpdatedAt = m.now()
	if err := m.save(); err != nil {
		return nil, fmt.Errorf("persist schedule: %w", err)
	}
	// Return a copy so callers can't mutate the live entry.
	cp := *e
	return &cp, nil
}

// List returns entries, optionally filtered by session and/or paused state.
func (m *Manager) List(ctx context.Context, args ListArgs) ([]*Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Entry, 0, len(m.entries))
	for _, e := range m.entries {
		if args.SessionID != "" && e.SessionID != args.SessionID {
			continue
		}
		if args.Paused != nil && e.Paused != *args.Paused {
			continue
		}
		cp := *e
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NextFire.Before(out[j].NextFire) })
	return out, nil
}

// Pause marks an entry paused (it stops firing until resumed).
func (m *Manager) Pause(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[id]
	if !ok {
		return fmt.Errorf("schedule %q not found", id)
	}
	if e.Paused {
		return nil
	}
	e.Paused = true
	e.NextFire = time.Time{}
	e.UpdatedAt = m.now()
	return m.save()
}

// Resume clears the paused flag and recomputes the next fire from now.
func (m *Manager) Resume(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[id]
	if !ok {
		return fmt.Errorf("schedule %q not found", id)
	}
	if !e.Paused {
		return nil
	}
	e.Paused = false
	m.recomputeNext(e, m.now())
	e.UpdatedAt = m.now()
	return m.save()
}

// Delete permanently removes an entry.
func (m *Manager) Delete(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[id]
	if !ok {
		return fmt.Errorf("schedule %q not found", id)
	}
	delete(m.entries, id)
	if e.Project != "" {
		if c, ok := m.projectCounts[e.Project]; ok && c > 0 {
			m.projectCounts[e.Project] = c - 1
		}
	}
	return m.save()
}

// Close stops the ticker and waits for it to drain.
func (m *Manager) Close() error {
	if m.tickerCancel != nil {
		m.tickerCancel()
		m.wg.Wait()
		m.tickerCancel = nil
	}
	return nil
}

// newID returns a short random hex id.
func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func validPolicy(p string, allowInterrupt bool) bool {
	switch p {
	case CollisionPolicyQueue, CollisionPolicySkip:
		return true
	case CollisionPolicyInterrupt:
		return allowInterrupt
	}
	return false
}

// nextFire computes the next time at or after `from` that the schedule fires.
// The schedule is either a Go duration string (e.g. "2h") or a 5-field crontab
// expression ("min hour dom month dow"). For a duration, the next fire is
// from + duration (rounded up). For crontab, the next matching minute is found.
func nextFire(schedule string, from time.Time) (time.Time, error) {
	s := strings.TrimSpace(schedule)
	if s == "" {
		return time.Time{}, fmt.Errorf("empty schedule")
	}
	// Try duration first: a bare number or a Go duration like "2h"/"45m".
	if d, err := parseDuration(s); err == nil {
		if d <= 0 {
			return time.Time{}, fmt.Errorf("duration must be positive")
		}
		// Round up to the next whole tick boundary so we don't fire
		// immediately for a just-created entry with a duration.
		next := from.Add(d)
		return next, nil
	}
	return nextCron(s, from)
}

// parseDuration accepts a Go duration string. It also accepts a bare integer
// as a number of minutes (common shorthand) for convenience.
func parseDuration(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err == nil {
		return d, nil
	}
	// Bare integer => minutes.
	var mins int
	if _, err := fmt.Sscanf(s, "%d", &mins); err == nil && len(s) <= 4 {
		return time.Duration(mins) * time.Minute, nil
	}
	return 0, fmt.Errorf("not a duration")
}