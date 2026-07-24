package artifacts

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newTestManager returns a Manager opened against a temp home dir, with the
// global artifacts dir redirected there so tests don't touch the real
// ~/.llamington. projectDir may be "" to exercise the global-only path.
func newTestManager(t *testing.T, projectDir string) *Manager {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home) // os.UserHomeDir reads $HOME on unix

	cfg := DefaultConfig()
	cfg.Dir = filepath.Join(home, ".llamington", "artifacts")
	m := NewManager(cfg)
	if err := m.Open(context.Background(), projectDir); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if !m.Enabled() {
		t.Fatalf("store not enabled after Open; projectDir=%q", projectDir)
	}
	return m
}

func TestCreateReadRoundTrip(t *testing.T) {
	projectDir := t.TempDir()
	m := newTestManager(t, projectDir)

	a, err := m.Create(context.Background(), CreateArgs{
		Title:   "Test Doc",
		HTML:    "<h1>Hello</h1><p>World</p>",
		Tags:    []string{"test", "demo"},
		Style:   "default",
		Project: projectDir,
	})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if a.UUID == "" {
		t.Fatal("empty UUID")
	}
	if a.Scope != ScopeLocal {
		t.Errorf("expected ScopeLocal, got %s", a.Scope)
	}
	if !strings.Contains(a.FilePath, a.UUID) {
		t.Errorf("FilePath %q missing UUID %q", a.FilePath, a.UUID)
	}
	if !strings.HasPrefix(a.FilePath, filepath.Join(projectDir, ".llamington", "artifacts")) {
		t.Errorf("expected file under project-local artifacts dir, got %s", a.FilePath)
	}

	// File exists on disk.
	if _, err := os.Stat(a.FilePath); err != nil {
		t.Fatalf("artifact file not on disk: %v", err)
	}

	// Read returns the full HTML document.
	content, err := m.Read(context.Background(), a.UUID)
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if !strings.Contains(content, "<!DOCTYPE html>") {
		t.Error("Read missing DOCTYPE")
	}
	if !strings.Contains(content, "Hello") {
		t.Error("Read missing body content")
	}
	if !strings.Contains(content, `id="llamington-theme"`) {
		t.Error("default style should inject llamington-theme stylesheet")
	}
	if !strings.Contains(content, a.UUID) {
		t.Error("document should embed its UUID in a meta tag")
	}
}

func TestCreateStyleNone(t *testing.T) {
	m := newTestManager(t, t.TempDir())
	a, err := m.Create(context.Background(), CreateArgs{
		Title: "No Theme",
		HTML:  "<p>plain</p>",
		Style: "none",
	})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	content, _ := m.Read(context.Background(), a.UUID)
	if strings.Contains(content, `id="llamington-theme"`) {
		t.Error("style=none should NOT inject the theme stylesheet")
	}
}

func TestCreateGlobalFallback(t *testing.T) {
	// No project dir → artifacts land in the global dir.
	m := newTestManager(t, "")
	a, err := m.Create(context.Background(), CreateArgs{
		Title: "Global Doc",
		HTML:  "<p>global</p>",
	})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if a.Scope != ScopeGlobal {
		t.Errorf("expected ScopeGlobal, got %s", a.Scope)
	}
	if _, err := os.Stat(a.FilePath); err != nil {
		t.Fatalf("global artifact file not on disk: %v", err)
	}
}

func TestListFilterByTag(t *testing.T) {
	m := newTestManager(t, t.TempDir())
	m.Create(context.Background(), CreateArgs{Title: "A", HTML: "<p>a</p>", Tags: []string{"plan"}})
	m.Create(context.Background(), CreateArgs{Title: "B", HTML: "<p>b</p>", Tags: []string{"report"}})
	m.Create(context.Background(), CreateArgs{Title: "C", HTML: "<p>c</p>", Tags: []string{"plan", "api"}})

	all, err := m.List(context.Background(), ListArgs{})
	if err != nil {
		t.Fatalf("List all failed: %v", err)
	}
	if len(all) != 3 {
		t.Errorf("expected 3 artifacts, got %d", len(all))
	}

	plans, err := m.List(context.Background(), ListArgs{Tag: "plan"})
	if err != nil {
		t.Fatalf("List by tag failed: %v", err)
	}
	if len(plans) != 2 {
		t.Errorf("expected 2 plan-tagged, got %d", len(plans))
	}
	for _, a := range plans {
		if !containsTag(a.Tags, "plan") {
			t.Errorf("returned artifact %q lacks plan tag", a.Title)
		}
	}
}

func TestListNewestFirst(t *testing.T) {
	m := newTestManager(t, t.TempDir())
	first, _ := m.Create(context.Background(), CreateArgs{Title: "First", HTML: "<p>1</p>"})
	second, _ := m.Create(context.Background(), CreateArgs{Title: "Second", HTML: "<p>2</p>"})
	all, _ := m.List(context.Background(), ListArgs{})
	if len(all) != 2 || all[0].UUID != second.UUID || all[1].UUID != first.UUID {
		t.Errorf("expected newest-first [Second, First], got [%s, %s]",
			safeTitle(all, 0), safeTitle(all, 1))
	}
}

func safeTitle(s []*Artifact, i int) string {
	if i < len(s) {
		return s[i].Title
	}
	return "?"
}

func TestUpdateHTMLAndTitle(t *testing.T) {
	m := newTestManager(t, t.TempDir())
	a, _ := m.Create(context.Background(), CreateArgs{Title: "Old", HTML: "<p>old</p>", Style: "default"})

	newBody := "<p id=\"body\">new</p>"
	updated, err := m.Update(context.Background(), UpdateArgs{UUID: a.UUID, HTML: &newBody, Title: strPtr("New")})
	if err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if updated.Title != "New" {
		t.Errorf("title not updated, got %q", updated.Title)
	}
	content, _ := m.Read(context.Background(), a.UUID)
	if !strings.Contains(content, `id="body">new`) {
		t.Error("content not updated on disk")
	}
	if strings.Contains(content, "<p>old</p>") {
		t.Error("old body content should be gone")
	}
	// Style should be preserved (default).
	if !strings.Contains(content, `id="llamington-theme"`) {
		t.Error("update should preserve the original style choice")
	}
}

func TestUpdateTagsReplace(t *testing.T) {
	m := newTestManager(t, t.TempDir())
	a, _ := m.Create(context.Background(), CreateArgs{Title: "T", HTML: "<p></p>", Tags: []string{"old"}})
	updated, _ := m.Update(context.Background(), UpdateArgs{UUID: a.UUID, Tags: []string{"new", "fresh"}})
	if len(updated.Tags) != 2 || updated.Tags[0] != "new" || updated.Tags[1] != "fresh" {
		t.Errorf("tags not replaced, got %v", updated.Tags)
	}
}

func TestDeleteRemovesFileAndIndex(t *testing.T) {
	m := newTestManager(t, t.TempDir())
	a, _ := m.Create(context.Background(), CreateArgs{Title: "Doomed", HTML: "<p>bye</p>"})
	filePath := a.FilePath

	if err := m.Delete(context.Background(), a.UUID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, err := os.Stat(filePath); !os.IsNotExist(err) {
		t.Errorf("file still exists after delete: %v", err)
	}
	if _, err := m.Read(context.Background(), a.UUID); err == nil {
		t.Error("Read should fail after Delete")
	}
	// Resolve should report not-found.
	if _, ok := m.Resolve(a.UUID); ok {
		t.Error("Resolve should return false after Delete")
	}
}

func TestResolveReturnsFilePath(t *testing.T) {
	m := newTestManager(t, t.TempDir())
	a, _ := m.Create(context.Background(), CreateArgs{Title: "R", HTML: "<p>r</p>"})
	p, ok := m.Resolve(a.UUID)
	if !ok {
		t.Fatal("Resolve returned not-found for existing artifact")
	}
	if p != a.FilePath {
		t.Errorf("Resolve returned %q, expected %q", p, a.FilePath)
	}
	if _, ok := m.Resolve("nonexistent-uuid"); ok {
		t.Error("Resolve should return false for unknown UUID")
	}
}

func TestCreateValidation(t *testing.T) {
	m := newTestManager(t, t.TempDir())
	if _, err := m.Create(context.Background(), CreateArgs{Title: "", HTML: "<p></p>"}); err == nil {
		t.Error("expected error for empty title")
	}
	if _, err := m.Create(context.Background(), CreateArgs{Title: "X", HTML: ""}); err == nil {
		t.Error("expected error for empty html")
	}
}

func TestManifestPersistsAcrossInstances(t *testing.T) {
	projectDir := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)

	cfg := DefaultConfig()
	cfg.Dir = filepath.Join(home, ".llamington", "artifacts")

	m1 := NewManager(cfg)
	m1.Open(context.Background(), projectDir)
	a, _ := m1.Create(context.Background(), CreateArgs{Title: "Persist", HTML: "<p>p</p>"})
	uuid := a.UUID

	// New manager instance pointing at the same dirs should see the artifact.
	m2 := NewManager(cfg)
	m2.Open(context.Background(), projectDir)
	all, err := m2.List(context.Background(), ListArgs{})
	if err != nil {
		t.Fatalf("List on second instance failed: %v", err)
	}
	found := false
	for _, x := range all {
		if x.UUID == uuid {
			found = true
		}
	}
	if !found {
		t.Error("artifact from m1 not visible to m2 — manifest not persisted")
	}
}

func strPtr(s string) *string { return &s }
