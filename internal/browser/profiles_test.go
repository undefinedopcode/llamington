package browser

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestValidateProfileName exercises the name validator: safe names pass, path-
// escape attempts and weird chars are rejected.
func TestValidateProfileName(t *testing.T) {
	good := []string{"a", "admin", "alice", "qa-user", "user_1", "Abc123", "x" /* 1 char */, strings.Repeat("a", 63)}
	for _, n := range good {
		if err := ValidateProfileName(n); err != nil {
			t.Errorf("ValidateProfileName(%q) = %v, want nil", n, err)
		}
	}
	bad := []string{
		"",            // empty
		"-leading",    // starts with non-alnum
		".hidden",     // starts with dot
		"has space",   // space
		"../escape",   // path escape
		"/abs",        // absolute
		"naïve",       // non-ascii
		strings.Repeat("a", 64), // too long
	}
	for _, n := range bad {
		if err := ValidateProfileName(n); err == nil {
			t.Errorf("ValidateProfileName(%q) = nil, want error", n)
		}
	}
}

// TestProfileStoreCreateList exercises create, list, idempotent re-create, and
// the .gitignore, without needing Chrome.
func TestProfileStoreCreateList(t *testing.T) {
	dir := t.TempDir()
	s := NewProfileStore(dir)

	// No profiles yet; list is empty (and root doesn't need to exist yet).
	if got := s.List(); len(got) != 0 {
		t.Fatalf("List() = %v, want empty", got)
	}

	// Create two profiles.
	if _, err := s.Create("admin", "http://localhost:3000/login"); err != nil {
		t.Fatalf("Create admin: %v", err)
	}
	if _, err := s.Create("alice", ""); err != nil {
		t.Fatalf("Create alice: %v", err)
	}

	got := s.List()
	if len(got) != 2 {
		t.Fatalf("List() = %d entries, want 2", len(got))
	}
	if got[0].Name != "admin" || got[1].Name != "alice" {
		t.Errorf("List order = [%s, %s], want [admin, alice]", got[0].Name, got[1].Name)
	}
	if got[0].URL != "http://localhost:3000/login" {
		t.Errorf("admin URL = %q, want the login page", got[0].URL)
	}

	// Both dirs exist on disk.
	if !s.Exists("admin") || !s.Exists("alice") {
		t.Error("Exists should be true for created profiles")
	}
	if s.Exists("nope") {
		t.Error("Exists should be false for a missing profile")
	}

	// Re-creating "admin" is idempotent: dir is kept, URL updates.
	if _, err := s.Create("admin", "http://localhost:3000/admin"); err != nil {
		t.Fatalf("re-Create admin: %v", err)
	}
	got = s.List()
	if len(got) != 2 {
		t.Fatalf("List() = %d after re-create, want 2", len(got))
	}
	var admin *ProfileInfo
	for i := range got {
		if got[i].Name == "admin" {
			admin = &got[i]
		}
	}
	if admin == nil {
		t.Fatal("admin profile missing after re-create")
	}
	if admin.URL != "http://localhost:3000/admin" {
		t.Errorf("admin URL after re-create = %q, want updated", admin.URL)
	}

	// .gitignore was written and ignores everything except itself.
	gi, err := os.ReadFile(filepath.Join(s.Root(), ".gitignore"))
	if err != nil {
		t.Fatalf("read .gitignore: %v", err)
	}
	if !strings.Contains(string(gi), "*") || !strings.Contains(string(gi), "!.gitignore") {
		t.Errorf(".gitignore content = %q, want to ignore all except itself", string(gi))
	}

	// Delete removes the dir + manifest entry.
	if err := s.Delete("alice"); err != nil {
		t.Fatalf("Delete alice: %v", err)
	}
	if s.Exists("alice") {
		t.Error("alice dir should be gone after Delete")
	}
	got = s.List()
	if len(got) != 1 || got[0].Name != "admin" {
		t.Errorf("List after delete = %v, want [admin]", names(got))
	}
}

// TestProfileStoreGlobalFallback verifies an empty projectDir falls back to
// ~/.llamington/browser/profiles so the stdio path (no CWD) still gets profiles.
func TestProfileStoreGlobalFallback(t *testing.T) {
	// Override HOME so we don't touch the real one.
	t.Setenv("HOME", t.TempDir())
	s := NewProfileStore("")
	if !strings.HasSuffix(s.Root(), filepath.Join(".llamington", "browser", "profiles")) {
		t.Errorf("global root = %q, want .../.llamington/browser/profiles", s.Root())
	}
}

// TestProfileStoreManifestAtomic verifies a manifest survives a re-read and
// is sorted by name.
func TestProfileStoreManifestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s1 := NewProfileStore(dir)
	_, _ = s1.Create("zoe", "")
	_, _ = s1.Create("amy", "")
	_, _ = s1.Create("mid", "")

	// New store pointing at the same dir reads the existing manifest.
	s2 := NewProfileStore(dir)
	got := s2.List()
	want := []string{"amy", "mid", "zoe"}
	gotNames := make([]string, len(got))
	for i, g := range got {
		gotNames[i] = g.Name
	}
	sort.Strings(want)
	if len(gotNames) != 3 {
		t.Fatalf("round-trip List = %v, want 3 entries", gotNames)
	}
	for i := range want {
		if gotNames[i] != want[i] {
			t.Errorf("round-trip[%d] = %q, want %q", i, gotNames[i], want[i])
		}
	}
}

func names(ps []ProfileInfo) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Name
	}
	return out
}