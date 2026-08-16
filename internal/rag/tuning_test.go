package rag

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

// --- persistent sync: store-based reconciliation, batching, resume ---

// flakyEmbed wraps recordingEmbed with a budget of successful embeds; calls
// beyond the budget fail, simulating an embedding backend dying mid-index.
// Only successful embeds are recorded.
type flakyEmbed struct {
	rec     recordingEmbed
	mu      sync.Mutex
	allowed int
}

func (f *flakyEmbed) newFunc(model, url string) chromem.EmbeddingFunc {
	inner := f.rec.newFunc(model, url)
	return func(ctx context.Context, text string) ([]float32, error) {
		f.mu.Lock()
		ok := f.allowed > 0
		if ok {
			f.allowed--
		}
		f.mu.Unlock()
		if !ok {
			return nil, fmt.Errorf("simulated embed failure")
		}
		return inner(ctx, text)
	}
}

// syncTestConfig returns a persistent-cache config with sequential embedding,
// so persisted-document counts under simulated failures stay predictable.
func syncTestConfig(cacheDir string) Config {
	return Config{
		Enabled:          true,
		EmbeddingModel:   "granite-embedding",
		MaxFragments:     3,
		MinSimilarity:    0,
		ChunkSize:        DefaultChunkSize,
		CacheDir:         cacheDir,
		EmbedConcurrency: 1,
	}
}

// writeSections writes a LLAMINGTON.md with n distinct small sections.
func writeSections(t *testing.T, projectDir string, n int) {
	t.Helper()
	var sb strings.Builder
	sb.WriteString("# Project\n\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&sb, "## Section %d\ncontent number %d about topic %d\n\n", i, i, i)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "LLAMINGTON.md"), []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestSidecarLossDoesNotReembed covers the stranded-store case: the vectors
// are persisted but the sidecar checkpoint is missing. Reconciliation against
// the store's own hash metadata must recognize every document and embed
// nothing.
func TestSidecarLossDoesNotReembed(t *testing.T) {
	ctx := context.Background()
	projectDir := t.TempDir()
	cacheDir := t.TempDir()
	writeSections(t, projectDir, 3)

	rec1 := &recordingEmbed{}
	m1 := NewManager(syncTestConfig(cacheDir))
	m1.newEmbeddingFunc = rec1.newFunc
	if err := m1.Load(ctx, projectDir); err != nil {
		t.Fatalf("first Load: %v", err)
	}
	if len(rec1.all()) == 0 {
		t.Fatal("expected embeds on cold load")
	}
	c1 := m1.store.Count()

	if err := os.Remove(filepath.Join(m1.storeDir, sidecarName)); err != nil {
		t.Fatalf("remove sidecar: %v", err)
	}

	rec2 := &recordingEmbed{}
	m2 := NewManager(syncTestConfig(cacheDir))
	m2.newEmbeddingFunc = rec2.newFunc
	if err := m2.Load(ctx, projectDir); err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if n := len(rec2.all()); n != 0 {
		t.Errorf("lost sidecar caused %d re-embeds, want 0", n)
	}
	if !m2.Enabled() {
		t.Error("expected manager enabled after sidecar loss")
	}
	if got := m2.store.Count(); got != c1 {
		t.Errorf("doc count = %d, want %d", got, c1)
	}
	// The sidecar is rewritten so stale deletion works again next load.
	if _, err := os.Stat(filepath.Join(m2.storeDir, sidecarName)); err != nil {
		t.Errorf("sidecar not rewritten: %v", err)
	}
}

// TestInterruptedIndexResumes simulates the embedding backend dying partway
// through a cold index. The failed load disables RAG for that session, but the
// documents chromem already persisted are recognized on the next load, which
// embeds only the remainder.
func TestInterruptedIndexResumes(t *testing.T) {
	ctx := context.Background()
	projectDir := t.TempDir()
	cacheDir := t.TempDir()
	writeSections(t, projectDir, 3)

	// First load: backend dies after 5 embeds. The whole (single) batch fails,
	// nothing is recorded as present, and RAG is disabled for the session.
	flaky := &flakyEmbed{allowed: 5}
	m1 := NewManager(syncTestConfig(cacheDir))
	m1.newEmbeddingFunc = flaky.newFunc
	if err := m1.Load(ctx, projectDir); err != nil {
		t.Fatalf("first Load: %v", err) // Load swallows sync errors
	}
	if m1.Enabled() {
		t.Error("expected manager disabled when nothing usable was indexed")
	}
	c1 := m1.store.Count()
	if c1 == 0 {
		t.Fatal("expected some documents persisted before the failure")
	}

	// Second load with a healthy backend: only the remainder is embedded.
	rec2 := &recordingEmbed{}
	m2 := NewManager(syncTestConfig(cacheDir))
	m2.newEmbeddingFunc = rec2.newFunc
	if err := m2.Load(ctx, projectDir); err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if !m2.Enabled() {
		t.Fatal("expected manager enabled after resumed load")
	}
	final := m2.store.Count()
	if final <= c1 {
		t.Fatalf("expected resumed load to grow the store: %d -> %d", c1, final)
	}
	if n := len(rec2.all()); n != final-c1 {
		t.Errorf("resumed load embedded %d fragments, want %d (persisted work re-done)", n, final-c1)
	}
}

// TestPartialBatchFailureKeepsSessionFunctional uses a document set spanning
// multiple batches. A later batch fails, but the completed batches keep the
// session functional, and the next load embeds only what is missing.
func TestPartialBatchFailureKeepsSessionFunctional(t *testing.T) {
	ctx := context.Background()
	projectDir := t.TempDir()
	cacheDir := t.TempDir()
	writeSections(t, projectDir, syncBatchSize+20) // guarantees >1 batch

	flaky := &flakyEmbed{allowed: syncBatchSize + 6} // dies inside batch 2
	m1 := NewManager(syncTestConfig(cacheDir))
	m1.newEmbeddingFunc = flaky.newFunc
	if err := m1.Load(ctx, projectDir); err != nil {
		t.Fatalf("first Load: %v", err)
	}
	if !m1.Enabled() {
		t.Fatal("expected manager functional after partial index")
	}
	c1 := m1.store.Count()
	if c1 < syncBatchSize {
		t.Fatalf("expected at least the first batch persisted, got %d", c1)
	}
	if len(m1.fragments) <= c1 {
		t.Fatalf("test setup: expected missing fragments, fragments=%d persisted=%d", len(m1.fragments), c1)
	}

	// A query against the partial index still works (k is clamped to Count).
	// The backend recovers enough to embed the query text itself.
	flaky.mu.Lock()
	flaky.allowed = 1
	flaky.mu.Unlock()
	if out := m1.Query(ctx, "content topic", 3); out == "" {
		t.Error("expected query results from partial index")
	}

	// Next load completes the index, embedding only the missing fragments.
	rec2 := &recordingEmbed{}
	m2 := NewManager(syncTestConfig(cacheDir))
	m2.newEmbeddingFunc = rec2.newFunc
	if err := m2.Load(ctx, projectDir); err != nil {
		t.Fatalf("second Load: %v", err)
	}
	final := m2.store.Count()
	if final != len(m2.fragments) {
		t.Errorf("expected complete index, count=%d fragments=%d", final, len(m2.fragments))
	}
	if n := len(rec2.all()); n != final-c1 {
		t.Errorf("completion load embedded %d fragments, want %d", n, final-c1)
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
