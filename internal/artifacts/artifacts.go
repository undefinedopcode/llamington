// Package artifacts provides a persistent store for self-contained HTML
// documents ("artifacts") that the agent creates to share analysis, plans,
// and reports with a human reader. Artifacts are served over HTTP by the
// web UI at /artifact/<uuid>.
//
// Storage is hybrid and mirrors the memory package's scoping rule:
// project-local by default (.llamington/artifacts/ under the session CWD),
// falling back to a user-global location (~/.llamington/artifacts/) when no
// project directory is available. Each artifact is a single self-contained
// HTML file on disk plus a JSON manifest sidecar holding metadata for
// listing and UUID->path resolution (the HTTP server is stateless w.r.t.
// which session/cwd created an artifact, so the manifest maps UUIDs to
// absolute paths).
package artifacts

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed theme.css
var defaultThemeCSS string

// Config holds artifact store configuration.
type Config struct {
	// Enabled controls whether the artifact store is active.
	Enabled bool `json:"enabled" yaml:"enabled"`

	// Dir overrides the on-disk root for global artifacts. When empty, the
	// global store lives under ~/.llamington/artifacts/.
	Dir string `json:"dir,omitempty" yaml:"dir"`

	// MaxSizeKB is the soft cap on the HTML body size of a single artifact.
	MaxSizeKB int `json:"maxSizeKb,omitempty" yaml:"maxSizeKb"`
}

// DefaultConfig returns sensible defaults for artifacts.
func DefaultConfig() Config {
	return Config{
		Enabled:   true,
		MaxSizeKB: 256,
	}
}

// Scope reports where an artifact lives.
type Scope string

const (
	ScopeLocal  Scope = "local"
	ScopeGlobal Scope = "global"
)

// Artifact is a single stored document's metadata. The HTML body lives in
// FilePath on disk; this record is what list/manifest operations return.
type Artifact struct {
	UUID      string    `json:"uuid"`
	Title     string    `json:"title"`
	Tags      []string  `json:"tags,omitempty"`
	Project   string    `json:"project,omitempty"` // absolute cwd at create time, or ""
	Scope     Scope     `json:"scope"`
	FilePath  string    `json:"filePath"` // absolute path to the .html file
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Manager is the artifact store. It is safe for concurrent use. A single
// shared instance is meant to be injected into both the HTTP server and each
// agent session (see Engine.SetArtifactStore), so artifacts created in one
// session are immediately visible to the HTTP route and to other sessions.
type Manager struct {
	config Config
	mu     sync.RWMutex
	index  map[string]*Artifact // uuid -> artifact (authoritative metadata)
	// localDir is the project-scoped artifacts directory; empty until Open.
	localDir  string
	globalDir string
	// manifestPath is the JSON sidecar path. The manifest is the union of
	// local + global artifacts so the HTTP server can resolve any UUID.
	manifestPath string
	enabled      bool
	// loadErr is non-nil when Open failed; the manager stays disabled.
	loadErr error
}

// NewManager creates a new artifact manager. The store is not usable until
// Open is called.
func NewManager(config Config) *Manager {
	return &Manager{
		config:  config,
		index:   make(map[string]*Artifact),
		enabled: config.Enabled,
	}
}

// Open resolves and creates the on-disk directories and loads the manifest.
// projectDir scopes new artifacts to .llamington/artifacts/ under it; when
// empty, artifacts fall back to the global location. The manifest (UUID→path
// index) is always loaded from the global dir so it survives across sessions
// and is shared by all engines pointing at the same home directory.
//
// Open is idempotent and safe to call once per session. It does not fail
// session creation on error; the manager is marked disabled instead.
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
		globalRoot = filepath.Join(home, ".llamington", "artifacts")
	}
	m.globalDir = globalRoot
	m.manifestPath = filepath.Join(globalRoot, "manifest.json")

	if projectDir != "" {
		m.localDir = filepath.Join(projectDir, ".llamington", "artifacts")
	}

	for _, dir := range []string{m.globalDir, m.localDir} {
		if dir == "" {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			m.loadErr = fmt.Errorf("create artifacts dir %q: %w", dir, err)
			m.enabled = false
			slog.Warn("artifacts disabled: cannot create dir", "error", m.loadErr)
			return nil
		}
	}

	if err := m.loadManifest(); err != nil {
		slog.Warn("artifacts: failed to load manifest, starting empty", "error", err)
		m.index = make(map[string]*Artifact)
	}

	slog.Debug("artifacts opened", "entries", len(m.index), "local", m.localDir, "global", m.globalDir)
	return nil
}

// loadManifest reads the JSON sidecar into m.index, pruning entries whose
// files no longer exist.
func (m *Manager) loadManifest() error {
	data, err := os.ReadFile(m.manifestPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var arts []*Artifact
	if err := json.Unmarshal(data, &arts); err != nil {
		return err
	}
	m.index = make(map[string]*Artifact, len(arts))
	for _, a := range arts {
		if _, statErr := os.Stat(a.FilePath); statErr != nil {
			// File gone; drop from index.
			continue
		}
		m.index[a.UUID] = a
	}
	return nil
}

// saveManifest writes the metadata sidecar atomically.
func (m *Manager) saveManifest() error {
	if m.manifestPath == "" {
		return nil
	}
	arts := make([]*Artifact, 0, len(m.index))
	for _, a := range m.index {
		arts = append(arts, a)
	}
	data, err := json.MarshalIndent(arts, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.manifestPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, m.manifestPath)
}

// Enabled reports whether the store is usable.
func (m *Manager) Enabled() bool { return m.enabled }

// Status returns a short human-readable status string for diagnostics.
func (m *Manager) Status() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.enabled {
		if m.loadErr != nil {
			return fmt.Sprintf("disabled: %v", m.loadErr)
		}
		return "disabled"
	}
	return fmt.Sprintf("enabled, %d artifacts", len(m.index))
}

// CreateArgs holds parameters for Create.
type CreateArgs struct {
	Title   string
	HTML    string // body content (what goes inside <body>)
	Tags    []string
	Style   string // "default" (inject theme) or "none"
	Project string // absolute cwd, or ""
}

// Create writes a new artifact and returns its metadata. The HTML body is
// wrapped in a full <!DOCTYPE html> document with the chosen stylesheet.
func (m *Manager) Create(ctx context.Context, args CreateArgs) (*Artifact, error) {
	if !m.enabled {
		return nil, fmt.Errorf("artifacts not enabled")
	}
	args.HTML = strings.TrimSpace(args.HTML)
	if args.HTML == "" {
		return nil, fmt.Errorf("html is required")
	}
	args.Title = strings.TrimSpace(args.Title)
	if args.Title == "" {
		return nil, fmt.Errorf("title is required")
	}
	if m.config.MaxSizeKB > 0 && len(args.HTML) > m.config.MaxSizeKB*1024 {
		return nil, fmt.Errorf("html body exceeds max size %d KB", m.config.MaxSizeKB)
	}
	if args.Style == "" {
		args.Style = "default"
	}

	uuid := newUUID()
	doc := wrapDocument(uuid, args.Title, args.HTML, args.Style)

	m.mu.Lock()
	// Decide scope: project-local when available, else global.
	scope := ScopeLocal
	dir := m.localDir
	if dir == "" {
		scope = ScopeGlobal
		dir = m.globalDir
	}
	if dir == "" {
		m.mu.Unlock()
		return nil, fmt.Errorf("no artifact directory configured")
	}
	filePath := filepath.Join(dir, uuid+".html")
	m.mu.Unlock()

	if err := os.WriteFile(filePath, []byte(doc), 0o644); err != nil {
		return nil, fmt.Errorf("write artifact: %w", err)
	}

	now := time.Now().UTC()
	a := &Artifact{
		UUID:      uuid,
		Title:     args.Title,
		Tags:      cleanTags(args.Tags),
		Project:   args.Project,
		Scope:     scope,
		FilePath:  filePath,
		CreatedAt: now,
		UpdatedAt: now,
	}

	m.mu.Lock()
	m.index[uuid] = a
	err := m.saveManifest()
	m.mu.Unlock()
	if err != nil {
		slog.Warn("artifacts: failed to save manifest", "error", err)
	}
	return a, nil
}

// Read returns the full HTML document content for an artifact by UUID.
func (m *Manager) Read(ctx context.Context, uuid string) (string, error) {
	if !m.enabled {
		return "", fmt.Errorf("artifacts not enabled")
	}
	uuid = strings.TrimSpace(uuid)
	if uuid == "" {
		return "", fmt.Errorf("uuid is required")
	}
	m.mu.RLock()
	a, ok := m.index[uuid]
	m.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("artifact %s not found", uuid)
	}
	data, err := os.ReadFile(a.FilePath)
	if err != nil {
		return "", fmt.Errorf("read artifact %s: %w", uuid, err)
	}
	return string(data), nil
}

// ListArgs filters the artifact listing.
type ListArgs struct {
	Tag     string
	Project string
}

// List returns metadata for all artifacts matching the filter, newest first.
func (m *Manager) List(ctx context.Context, args ListArgs) ([]*Artifact, error) {
	if !m.enabled {
		return nil, fmt.Errorf("artifacts not enabled")
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Artifact, 0, len(m.index))
	for _, a := range m.index {
		if args.Tag != "" && !containsTag(a.Tags, args.Tag) {
			continue
		}
		if args.Project != "" && a.Project != args.Project {
			continue
		}
		out = append(out, a)
	}
	// Newest first.
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

// UpdateArgs holds parameters for Update.
type UpdateArgs struct {
	UUID  string
	HTML  *string // pointer so omitted != empty
	Title *string
	Tags  []string // when non-nil, replaces existing tags
}

// Update modifies an existing artifact. Only non-nil/non-empty fields are
// applied. When HTML is provided it is re-wrapped with the original style.
func (m *Manager) Update(ctx context.Context, args UpdateArgs) (*Artifact, error) {
	if !m.enabled {
		return nil, fmt.Errorf("artifacts not enabled")
	}
	args.UUID = strings.TrimSpace(args.UUID)
	if args.UUID == "" {
		return nil, fmt.Errorf("uuid is required")
	}

	m.mu.Lock()
	a, ok := m.index[args.UUID]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("artifact %s not found", args.UUID)
	}
	// Copy under lock so we mutate a consistent snapshot.
	updated := *a
	m.mu.Unlock()

	changed := false
	if args.HTML != nil {
		body := strings.TrimSpace(*args.HTML)
		if body == "" {
			return nil, fmt.Errorf("html must not be empty")
		}
		if m.config.MaxSizeKB > 0 && len(body) > m.config.MaxSizeKB*1024 {
			return nil, fmt.Errorf("html body exceeds max size %d KB", m.config.MaxSizeKB)
		}
		// We don't store the original style separately; re-read the file to
		// detect whether the default theme was applied. Simplest: detect the
		// injected <style id="llamington-theme"> marker.
		style := "none"
		existing, _ := os.ReadFile(a.FilePath)
		if strings.Contains(string(existing), `id="llamington-theme"`) {
			style = "default"
		}
		doc := wrapDocument(a.UUID, coalesceStr(args.Title, a.Title), body, style)
		if err := os.WriteFile(a.FilePath, []byte(doc), 0o644); err != nil {
			return nil, fmt.Errorf("write artifact %s: %w", args.UUID, err)
		}
		changed = true
	}
	if args.Title != nil && strings.TrimSpace(*args.Title) != "" {
		updated.Title = strings.TrimSpace(*args.Title)
		changed = true
	}
	if args.Tags != nil {
		updated.Tags = cleanTags(args.Tags)
		changed = true
	}
	if !changed {
		return a, nil
	}
	updated.UpdatedAt = time.Now().UTC()

	m.mu.Lock()
	m.index[args.UUID] = &updated
	err := m.saveManifest()
	m.mu.Unlock()
	if err != nil {
		slog.Warn("artifacts: failed to save manifest", "error", err)
	}
	return &updated, nil
}

// Delete permanently removes an artifact by UUID (file + manifest entry).
func (m *Manager) Delete(ctx context.Context, uuid string) error {
	if !m.enabled {
		return fmt.Errorf("artifacts not enabled")
	}
	uuid = strings.TrimSpace(uuid)
	if uuid == "" {
		return fmt.Errorf("uuid is required")
	}
	m.mu.Lock()
	a, ok := m.index[uuid]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("artifact %s not found", uuid)
	}
	delete(m.index, uuid)
	err := m.saveManifest()
	m.mu.Unlock()
	if err != nil {
		slog.Warn("artifacts: failed to save manifest", "error", err)
	}
	if rmErr := os.Remove(a.FilePath); rmErr != nil && !os.IsNotExist(rmErr) {
		return fmt.Errorf("delete artifact %s: %w", uuid, rmErr)
	}
	return nil
}

// Resolve returns the absolute file path for a UUID, or "" if unknown. Used
// by the HTTP server to serve artifact files without holding the manifest in
// the webui package.
func (m *Manager) Resolve(uuid string) (filePath string, ok bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	a, found := m.index[uuid]
	if !found {
		return "", false
	}
	return a.FilePath, true
}

// FilePath returns the absolute path to the artifact's HTML file, or "" if
// the UUID is unknown.
func (m *Manager) FilePath(uuid string) string {
	p, _ := m.Resolve(uuid)
	return p
}

// --- helpers ---

// newUUID returns a 16-byte hex string (32 chars) suitable for URLs.
func newUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// rand.Read should never fail on modern systems; fall back to time-based.
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func cleanTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.TrimSpace(strings.ToLower(t))
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

func containsTag(tags []string, want string) bool {
	want = strings.ToLower(strings.TrimSpace(want))
	for _, t := range tags {
		if t == want {
			return true
		}
	}
	return false
}

func coalesceStr(p *string, fallback string) string {
	if p != nil && strings.TrimSpace(*p) != "" {
		return strings.TrimSpace(*p)
	}
	return fallback
}

// wrapDocument wraps a body fragment in a full HTML document with the chosen
// stylesheet. The injected theme carries id="llamington-theme" so Update can
// detect it and preserve the style choice.
func wrapDocument(uuid, title, body, style string) string {
	var styleBlock string
	if style == "default" {
		styleBlock = fmt.Sprintf(`<style id="llamington-theme">%s</style>`, defaultThemeCSS)
	}
	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>%s</title>
<meta name="artifact-uuid" content="%s">
<meta name="generator" content="llamington-artifacts">
%s
</head>
<body>
<div class="page">
%s
</div>
</body>
</html>`, html.EscapeString(title), html.EscapeString(uuid), styleBlock, body)
}
