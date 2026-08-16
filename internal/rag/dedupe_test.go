package rag

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/philippgille/chromem-go"
)

func TestChunkID(t *testing.T) {
	tests := []struct {
		id       string
		wantBase string
		wantN    int
		wantOK   bool
	}{
		{"LLAMINGTON.md-0-chunk3", "LLAMINGTON.md-0", 3, true},
		{"notes.md-2-chunk0", "notes.md-2", 0, true},
		{"LLAMINGTON.md-0", "", 0, false},
		{"doc-chunkX", "", 0, false},
		{"doc-chunk", "", 0, false},
	}
	for _, tt := range tests {
		base, n, ok := chunkID(tt.id)
		if ok != tt.wantOK || base != tt.wantBase || n != tt.wantN {
			t.Errorf("chunkID(%q) = (%q, %d, %v), want (%q, %d, %v)",
				tt.id, base, n, ok, tt.wantBase, tt.wantN, tt.wantOK)
		}
	}
}

func rankedFrom(frags ...Fragment) []rankedFragment {
	out := make([]rankedFragment, 0, len(frags))
	for _, f := range frags {
		out = append(out, rankedFragment{result: chromem.Result{
			ID:       f.ID,
			Content:  embedText(f.Section, f.Content),
			Metadata: map[string]string{"source": f.Source, "section": f.Section},
		}})
	}
	return out
}

func TestDropNearDuplicates(t *testing.T) {
	identicalA := Fragment{ID: "a", Section: "Build", Source: "builtin",
		Content: "Run go build ./... before committing and always gofmt your changes first."}
	identicalB := Fragment{ID: "b", Section: "Build", Source: "project.md",
		Content: "Run go build ./... before committing and always gofmt your changes first."}
	// Same guidance reworded: high token overlap, no literal containment.
	reworded := Fragment{ID: "c", Section: "Building", Source: "other.md",
		Content: "Always run go build ./... before committing; gofmt your changes first."}
	distinct := Fragment{ID: "d", Section: "Testing", Source: "builtin",
		Content: "Execute go test with race detection enabled across every package in CI."}

	kept := dropNearDuplicates(rankedFrom(identicalA, identicalB, reworded, distinct))
	ids := make([]string, 0, len(kept))
	for _, rf := range kept {
		ids = append(ids, rf.result.ID)
	}
	got := strings.Join(ids, ",")
	if got != "a,d" {
		t.Errorf("kept fragments = %s, want a,d", got)
	}
}

// newDedupeTestManager writes LLAMINGTON.md content into a temp project dir and
// returns a loaded in-memory manager using the deterministic test embedder.
func newDedupeTestManager(t *testing.T, llam string, extraDocs map[string]string) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "LLAMINGTON.md"), []byte(llam), 0o644); err != nil {
		t.Fatal(err)
	}
	if len(extraDocs) > 0 {
		ragDir := filepath.Join(dir, ".llamington", "RAG")
		if err := os.MkdirAll(ragDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, content := range extraDocs {
			if err := os.WriteFile(filepath.Join(ragDir, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	rec := &recordingEmbed{}
	mgr := NewManager(Config{
		Enabled:        true,
		EmbeddingModel: "granite-embedding",
		MaxFragments:   3,
		MinSimilarity:  0,
		ChunkSize:      DefaultChunkSize,
	})
	mgr.newEmbeddingFunc = rec.newFunc
	if err := mgr.Load(context.Background(), dir); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !mgr.Enabled() {
		t.Fatal("expected manager enabled after Load")
	}
	return mgr, dir
}

func TestQueryCollapsesNearDuplicateSources(t *testing.T) {
	// The same distinctive section exists in LLAMINGTON.md and a project RAG
	// doc; only one copy should be injected.
	section := "## Widget Assembly\nFrobnicate the gizmo before shipping the widget batch.\n"
	mgr, _ := newDedupeTestManager(t,
		"# Project\n\n"+section,
		map[string]string{"assembly.md": "# Docs\n\n" + section})

	out := mgr.Query(context.Background(), "how do I frobnicate the gizmo widget assembly", 3)
	if out == "" {
		t.Fatal("expected non-empty query result")
	}
	if n := strings.Count(out, "Frobnicate the gizmo"); n != 1 {
		t.Errorf("duplicate content injected %d times, want 1:\n%s", n, out)
	}
}

func TestQueryCrossTurnDedupe(t *testing.T) {
	mgr, dir := newDedupeTestManager(t,
		"# Project\n\n## Widget Assembly\nFrobnicate the gizmo before shipping the widget batch.\n", nil)

	query := "how do I frobnicate the gizmo widget assembly"
	first := mgr.Query(context.Background(), query, 3)
	if !strings.Contains(first, "Frobnicate the gizmo") {
		t.Fatalf("first query missing project fragment:\n%s", first)
	}

	// Same question next turn: the fragment is already in history, so it must
	// not be injected again.
	second := mgr.Query(context.Background(), query, 3)
	if strings.Contains(second, "Frobnicate the gizmo") {
		t.Errorf("second query re-injected fragment already in history:\n%s", second)
	}

	// Reload clears the record: content may have changed, everything is
	// eligible again.
	if err := mgr.Reload(context.Background(), dir); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	third := mgr.Query(context.Background(), query, 3)
	if !strings.Contains(third, "Frobnicate the gizmo") {
		t.Errorf("query after Reload missing project fragment:\n%s", third)
	}
}

func TestRenderContentsTrimsAdjacentChunkOverlap(t *testing.T) {
	// Build content long enough to split into overlapping chunks, made of
	// unique numbered lines so any duplication is detectable.
	var b strings.Builder
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, "unique-line-%03d padding words here\n", i)
	}
	frags := SplitOversizedFragments(
		[]Fragment{{ID: "doc-0", Section: "Guide", Source: "doc.md", Content: strings.TrimSpace(b.String())}},
		300)
	if len(frags) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(frags))
	}

	// Adjacent chunks share an overlap region before trimming.
	if !strings.Contains(frags[1].Content, "\n") {
		t.Fatalf("unexpected chunk shape: %q", frags[1].Content)
	}

	rendered := renderContents(rankedFrom(frags[0], frags[1]))
	joined := strings.Join(rendered, "\n\n")
	for i := 0; i < 40; i++ {
		line := fmt.Sprintf("unique-line-%03d", i)
		if n := strings.Count(joined, line); n > 1 {
			t.Errorf("%s appears %d times after overlap trimming, want at most 1", line, n)
		}
	}

	// Without the preceding sibling selected, the chunk renders untrimmed.
	alone := renderContents(rankedFrom(frags[1]))
	if alone[0] != embedText(frags[1].Section, frags[1].Content) {
		t.Errorf("lone chunk was trimmed:\ngot  %q\nwant %q", alone[0], frags[1].Content)
	}
}
