package rag

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/philippgille/chromem-go"
	"github.com/undefinedopcode/ollama-acp/internal/embedstore"
)

// --- RAG-4: embedding concurrency ---

func TestEmbedConcurrencyDefault(t *testing.T) {
	m := &Manager{config: Config{}}
	if got := m.embedConcurrency(); got != defaultEmbedConcurrency {
		t.Errorf("default concurrency = %d, want %d", got, defaultEmbedConcurrency)
	}
	m.config.EmbedConcurrency = 8
	if got := m.embedConcurrency(); got != 8 {
		t.Errorf("configured concurrency = %d, want 8", got)
	}
	m.config.EmbedConcurrency = -3
	if got := m.embedConcurrency(); got != defaultEmbedConcurrency {
		t.Errorf("negative concurrency should fall back, got %d", got)
	}
}

// --- RAG-4: persistent cache + content-hash invalidation ---

func TestPersistentCacheInvalidation(t *testing.T) {
	ctx := context.Background()
	projectDir := t.TempDir()
	cacheDir := t.TempDir()

	writeLLAM := func(a, b string) {
		content := "# Project\n\n## Section A\n" + a + "\n\n## Section B\n" + b + "\n"
		if err := os.WriteFile(filepath.Join(projectDir, "LLAMINGTON.md"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeLLAM("alpha content one", "bravo content two")

	newMgr := func(rec *recordingEmbed) *Manager {
		m := NewManager(Config{
			Enabled:        true,
			EmbeddingModel: "granite-embedding", // no task prefixes: simplest path
			MaxFragments:   3,
			MinSimilarity:  0,
			ChunkSize:      DefaultChunkSize,
			CacheDir:       cacheDir,
		})
		m.newEmbeddingFunc = rec.newFunc
		return m
	}

	// First load: cold cache, everything is embedded.
	rec1 := &recordingEmbed{}
	m1 := newMgr(rec1)
	if err := m1.Load(ctx, projectDir); err != nil {
		t.Fatalf("first Load: %v", err)
	}
	if !m1.Enabled() {
		t.Fatal("expected manager enabled after first Load")
	}
	firstEmbeds := len(rec1.all())
	if firstEmbeds == 0 {
		t.Fatal("expected fragments embedded on cold cache")
	}
	c1 := m1.store.Count()
	if c1 == 0 {
		t.Fatal("expected documents in persistent store")
	}

	// Second load, no file changes: nothing should be re-embedded.
	rec2 := &recordingEmbed{}
	m2 := newMgr(rec2)
	if err := m2.Load(ctx, projectDir); err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if n := len(rec2.all()); n != 0 {
		t.Errorf("warm cache re-embedded %d fragments, want 0", n)
	}
	if got := m2.store.Count(); got != c1 {
		t.Errorf("warm cache doc count = %d, want %d", got, c1)
	}

	// Change one section's content: only that fragment is re-embedded.
	writeLLAM("alpha content one CHANGED", "bravo content two")
	rec3 := &recordingEmbed{}
	m3 := newMgr(rec3)
	if err := m3.Load(ctx, projectDir); err != nil {
		t.Fatalf("third Load: %v", err)
	}
	if n := len(rec3.all()); n != 1 {
		t.Errorf("changed-content reload re-embedded %d fragments, want 1", n)
	}
	c3 := m3.store.Count()
	if c3 != c1 {
		t.Errorf("doc count changed after content edit: %d, want %d", c3, c1)
	}

	// Remove a section entirely: its stale fragment is deleted from the store.
	writeLLAM("alpha content one CHANGED", "")
	rec4 := &recordingEmbed{}
	m4 := newMgr(rec4)
	if err := m4.Load(ctx, projectDir); err != nil {
		t.Fatalf("fourth Load: %v", err)
	}
	if got := m4.store.Count(); got != c3-1 {
		t.Errorf("after removing a section, doc count = %d, want %d", got, c3-1)
	}
}

// TestEmptyCacheDirIsInMemory confirms the legacy in-memory path writes nothing
// to disk and re-embeds on every Load.
func TestEmptyCacheDirIsInMemory(t *testing.T) {
	ctx := context.Background()
	projectDir := t.TempDir()
	llam := "# P\n\n## Widget\nfrobnicate the gizmo\n"
	if err := os.WriteFile(filepath.Join(projectDir, "LLAMINGTON.md"), []byte(llam), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := &recordingEmbed{}
	m := NewManager(Config{Enabled: true, EmbeddingModel: "granite-embedding", MaxFragments: 3, CacheDir: ""})
	m.newEmbeddingFunc = rec.newFunc
	if err := m.Load(ctx, projectDir); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if m.storeDir != "" {
		t.Errorf("expected in-memory store (empty storeDir), got %q", m.storeDir)
	}
	// No cache directory sentinel should also select in-memory.
	if cacheRoot("off") != "" || cacheRoot("none") != "" || cacheRoot("") != "" {
		t.Error("disable sentinels should map to in-memory")
	}
}

// --- RAG-6.4: boost/threshold semantics ---
// Filter on UNBOOSTED similarity first (meaningful floor), then boost + sort the
// survivors: a boosted project fragment that fails the floor is excluded even
// though its boosted score would top the ranking, while a surviving project
// fragment is boosted above a higher-similarity builtin.

func normalized2D(x float32) []float32 {
	// Return a unit vector whose dot with [1,0] equals x (the desired cosine).
	y := float32(math.Sqrt(math.Max(0, 1-float64(x)*float64(x))))
	return []float32{x, y}
}

func TestBoostThresholdSemantics(t *testing.T) {
	ctx := context.Background()

	const query = "zzunique" // shares no significant terms with any fragment

	embed := func(_, _ string) chromem.EmbeddingFunc {
		return func(_ context.Context, text string) ([]float32, error) {
			switch {
			case strings.Contains(text, "BUILTINMARK"):
				return normalized2D(0.72), nil // highest raw similarity
			case strings.Contains(text, "PROJHIGHMARK"):
				return normalized2D(0.70), nil // survives floor, boosted above builtin
			case strings.Contains(text, "PROJLOWMARK"):
				return normalized2D(0.65), nil // boosted would top ranking, but fails floor
			default:
				return []float32{1, 0}, nil // the query vector
			}
		}
	}

	store, err := embedstore.Open(embedstore.Options{
		Model:            "granite-embedding",
		Collection:       "knowledge",
		NewEmbeddingFunc: embed,
	})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	docs := []chromem.Document{
		{ID: "b", Content: "BUILTINMARK reference", Metadata: map[string]string{"source": "builtin", "section": "B"}},
		{ID: "ph", Content: "PROJHIGHMARK reference", Metadata: map[string]string{"source": "/proj/LLAMINGTON.md", "section": "PH"}},
		{ID: "pl", Content: "PROJLOWMARK reference", Metadata: map[string]string{"source": "/proj/LLAMINGTON.md", "section": "PL"}},
	}
	if err := store.AddDocuments(ctx, docs, 1); err != nil {
		t.Fatalf("add docs: %v", err)
	}

	m := &Manager{
		config:    Config{Enabled: true, EmbeddingModel: "granite-embedding", MaxFragments: 5, MinSimilarity: 0.5},
		store:     store,
		enabled:   true,
		fragments: make([]Fragment, len(docs)), // length drives retrieve's k clamp
	}

	out := m.Query(ctx, query, 5)
	if out == "" {
		t.Fatal("expected non-empty context")
	}

	// Instruction line leads the block (RAG-6.3).
	if !strings.HasPrefix(out, contextInstruction) {
		t.Errorf("context should begin with the instruction line, got:\n%s", out)
	}

	// The low-similarity project fragment fails the unboosted floor and is
	// excluded, even though its boosted score would rank first.
	if strings.Contains(out, "PROJLOWMARK") {
		t.Errorf("sub-floor project fragment should be excluded (boost must not rescue it):\n%s", out)
	}

	// The surviving project fragment is boosted ABOVE the higher-similarity
	// builtin.
	ph := strings.Index(out, "PROJHIGHMARK")
	b := strings.Index(out, "BUILTINMARK")
	if ph < 0 || b < 0 {
		t.Fatalf("expected both survivors present, got:\n%s", out)
	}
	if ph > b {
		t.Errorf("boosted project fragment should rank above higher-similarity builtin:\n%s", out)
	}
}

// --- RAG-6.2: adaptive cutoff ---

func TestAdaptiveCutoff(t *testing.T) {
	mk := func(scores ...float32) []rankedFragment {
		rf := make([]rankedFragment, len(scores))
		for i, s := range scores {
			rf[i] = rankedFragment{boosted: s}
		}
		return rf
	}

	// A large gap after the second fragment drops the tail.
	got := adaptiveCutoff(mk(0.90, 0.82, 0.30, 0.28), 5)
	if len(got) != 2 {
		t.Errorf("expected cutoff after gap to keep 2, got %d", len(got))
	}

	// No large gaps: MaxFragments (topK) is the ceiling.
	got = adaptiveCutoff(mk(0.90, 0.85, 0.80, 0.78), 3)
	if len(got) != 3 {
		t.Errorf("expected topK ceiling of 3, got %d", len(got))
	}

	// Empty input is safe.
	if len(adaptiveCutoff(nil, 3)) != 0 {
		t.Error("expected empty result for empty input")
	}
}

// --- RAG-6.1: keyword scoring ---

func TestKeywordScore(t *testing.T) {
	terms := queryTerms("how do I frobnicate the gizmo widget")
	// stopwords/short tokens dropped: {frobnicate, gizmo, widget}
	if len(terms) != 3 {
		t.Errorf("expected 3 significant terms, got %d: %v", len(terms), terms)
	}
	full := keywordScore(terms, "## Guide\nfrobnicate the gizmo widget carefully")
	if full != 1 {
		t.Errorf("all terms present should score 1.0, got %v", full)
	}
	part := keywordScore(terms, "gizmo maintenance notes")
	if part <= 0 || part >= 1 {
		t.Errorf("partial overlap should score in (0,1), got %v", part)
	}
	none := keywordScore(terms, "completely unrelated text")
	if none != 0 {
		t.Errorf("no overlap should score 0, got %v", none)
	}
	// Empty query terms never divide by zero.
	if keywordScore(queryTerms("a an to"), "anything") != 0 {
		t.Error("empty term set should score 0")
	}
}

// --- RAG-6.6: query capping ---

func TestCapQueryText(t *testing.T) {
	// Fenced code blocks are stripped.
	in := "explain this\n```go\nfunc secret() { doNotEmbed() }\n```\nplease"
	out := capQueryText(in)
	if strings.Contains(out, "doNotEmbed") {
		t.Errorf("fenced code should be stripped: %q", out)
	}
	if !strings.Contains(out, "explain this") || !strings.Contains(out, "please") {
		t.Errorf("prose around fence should survive: %q", out)
	}

	// Length is capped.
	long := strings.Repeat("word ", 1000) // 5000 chars
	capped := capQueryText(long)
	if len(capped) > maxQueryChars {
		t.Errorf("query not capped: %d > %d", len(capped), maxQueryChars)
	}

	// Unterminated fence drops the trailing code.
	un := "before\n```\nnever closed code here"
	if strings.Contains(capQueryText(un), "never closed") {
		t.Errorf("unterminated fence should drop trailing code: %q", capQueryText(un))
	}
}
