package browser

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

// profileNameRe constrains profile names to a safe charset so a name can never
// escape the profiles root via ".." or absolute paths. Mirrors the validation
// discipline used for artifact UUIDs but with a human-friendly alphabet.
var profileNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`)

// ValidateProfileName returns an error if name is not a usable profile name.
// A valid name starts alphanumeric, contains only [A-Za-z0-9_-], and is at most
// 63 characters. This prevents path escape ("..", absolute paths) and keeps
// names filesystem-safe across Linux/macOS/Windows.
func ValidateProfileName(name string) error {
	if !profileNameRe.MatchString(name) {
		return fmt.Errorf("invalid profile name %q: must match %s", name, profileNameRe.String())
	}
	return nil
}

// ProfileInfo is one entry in the profiles manifest. It records metadata about
// a named persistent browser profile so browser_profile_list can report it
// without scanning Chrome's opaque on-disk tree.
type ProfileInfo struct {
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	LastUsed  time.Time `json:"lastUsed"`
	URL       string    `json:"url,omitempty"`  // suggested login/start page
	Notes     string    `json:"notes,omitempty"`
}

// ProfileStore manages a directory of named, persistent Chrome user-data-dirs
// under <root>/browser/profiles/<name>/. The root is project-scoped
// (.llamington/) with a global fallback (~/.llamington/) when no projectDir is
// set, mirroring the artifacts store. The manifest (profiles.json) is the
// source of truth for browser_profile_list; the per-profile directories are
// passed verbatim to Chrome as --user-data-dir.
type ProfileStore struct {
	root         string // <scopeDir>/browser/profiles
	manifestPath string // <root>/profiles.json
}

// NewProfileStore constructs a ProfileStore rooted under
// <projectDir>/.llamington/browser/profiles when projectDir is non-empty, or
// ~/.llamington/browser/profiles when it is empty (the global fallback). The
// root is created on demand by Create, not here, so merely listing profiles in
// a fresh project doesn't litter the tree.
func NewProfileStore(projectDir string) *ProfileStore {
	if projectDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			home = os.TempDir()
		}
		root := filepath.Join(home, ".llamington", "browser", "profiles")
		return &ProfileStore{root: root, manifestPath: filepath.Join(root, "profiles.json")}
	}
	root := filepath.Join(projectDir, ".llamington", "browser", "profiles")
	return &ProfileStore{root: root, manifestPath: filepath.Join(root, "profiles.json")}
}

// Root returns the profiles root directory. Used by the Manager to build the
// per-profile --user-data-dir path.
func (s *ProfileStore) Root() string { return s.root }

// Dir returns the on-disk --user-data-dir path for a named profile. It does
// not require the profile to exist; the Manager uses it to point Chrome at a
// (possibly freshly created) profile dir.
func (s *ProfileStore) Dir(name string) string {
	return filepath.Join(s.root, name)
}

// Exists reports whether a profile directory is present on disk.
func (s *ProfileStore) Exists(name string) bool {
	if err := ValidateProfileName(name); err != nil {
		return false
	}
	info, err := os.Stat(s.Dir(name))
	return err == nil && info.IsDir()
}

// List reads the manifest and returns the profile entries, sorted by name. A
// profile whose directory is missing from disk is pruned from the returned
// list (but not from the manifest on disk; a write is the caller's job).
func (s *ProfileStore) List() []ProfileInfo {
	entries := s.readManifest()
	out := make([]ProfileInfo, 0, len(entries))
	for _, e := range entries {
		if s.Exists(e.Name) {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Create creates a new named profile: validates the name, makes the root +
// profile dir, writes a .gitignore (so profile dirs full of session cookies are
// never committed), and adds a manifest entry. url is an optional suggested
// login/start page recorded for the agent's convenience. Returns the profile's
// --user-data-dir path.
//
// If the profile already exists on disk it is treated as an idempotent success:
// the manifest entry is updated (url/notes merged) and the dir is left alone.
// Re-creating a profile never destroys its cookies — the whole point of
// persistence.
func (s *ProfileStore) Create(name, url string) (string, error) {
	if err := ValidateProfileName(name); err != nil {
		return "", err
	}
	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return "", fmt.Errorf("browser: create profiles root: %w", err)
	}
	if err := s.writeGitignore(); err != nil {
		return "", fmt.Errorf("browser: write .gitignore: %w", err)
	}
	profDir := s.Dir(name)
	if err := os.MkdirAll(profDir, 0o755); err != nil {
		return "", fmt.Errorf("browser: create profile dir %q: %w", name, err)
	}
	entries := s.readManifest()
	now := time.Now()
	existed := false
	for i := range entries {
		if entries[i].Name == name {
			entries[i].LastUsed = now
			if url != "" {
				entries[i].URL = url
			}
			existed = true
			break
		}
	}
	if !existed {
		entries = append(entries, ProfileInfo{
			Name:      name,
			CreatedAt: now,
			LastUsed:  now,
			URL:       url,
		})
	}
	if err := s.writeManifest(entries); err != nil {
		return "", fmt.Errorf("browser: write profiles manifest: %w", err)
	}
	return profDir, nil
}

// Touch updates the LastUsed timestamp for a profile in the manifest. It is
// called by the Manager when a profile is opened so browser_profile_list
// reflects recency. Missing profiles are silently ignored.
func (s *ProfileStore) Touch(name string) {
	if err := ValidateProfileName(name); err != nil {
		return
	}
	entries := s.readManifest()
	for i := range entries {
		if entries[i].Name == name {
			entries[i].LastUsed = time.Now()
			_ = s.writeManifest(entries)
			return
		}
	}
}

// Delete removes a named profile directory and prunes its manifest entry.
// Destructive — a logged-in profile is gone (cookies, localStorage, all). The
// bridge does not currently expose this as a tool (an agent shouldn't wipe a
// hard-won 2FA login with one call), but the method is here for completeness
// and future tooling.
func (s *ProfileStore) Delete(name string) error {
	if err := ValidateProfileName(name); err != nil {
		return err
	}
	profDir := s.Dir(name)
	if err := os.RemoveAll(profDir); err != nil {
		return fmt.Errorf("browser: delete profile dir %q: %w", name, err)
	}
	entries := s.readManifest()
	out := make([]ProfileInfo, 0, len(entries))
	for _, e := range entries {
		if e.Name != name {
			out = append(out, e)
		}
	}
	return s.writeManifest(out)
}

// --- manifest helpers ----------------------------------------------------

// readManifest loads profiles.json from disk, returning an empty slice when
// the file is absent or unparseable (best-effort; a corrupt manifest shouldn't
// break the browser subsystem).
func (s *ProfileStore) readManifest() []ProfileInfo {
	data, err := os.ReadFile(s.manifestPath)
	if err != nil {
		return nil
	}
	var entries []ProfileInfo
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil
	}
	return entries
}

// writeManifest atomically writes the manifest. It writes to a temp file in
// the same dir then renames, so a crash mid-write never leaves a truncated
// profiles.json.
func (s *ProfileStore) writeManifest(entries []ProfileInfo) error {
	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.root, "profiles-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }() // no-op if rename succeeded
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, s.manifestPath)
}

// writeGitignore writes a .gitignore into the profiles root that ignores
// everything except itself. This keeps profile dirs (full of session cookies)
// out of git while still letting the .gitignore itself be committed so the
// directory exists for collaborators.
func (s *ProfileStore) writeGitignore() error {
	const content = "# Ignore everything in profiles/ except this .gitignore.\n" +
		"# Profile dirs hold browser session data (cookies, localStorage) and\n" +
		"# must never be committed.\n" +
		"*\n" +
		"!.gitignore\n"
	// Don't overwrite a user's custom .gitignore.
	gi := filepath.Join(s.root, ".gitignore")
	if _, err := os.Stat(gi); err == nil {
		return nil
	}
	return os.WriteFile(gi, []byte(content), 0o644)
}