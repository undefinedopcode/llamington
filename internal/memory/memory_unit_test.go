package memory

// Unit tests with a stubbed embedding backend (deterministic bag-of-words
// vectors, no live Ollama). Complements memory_smoke_test.go, which needs a
// real embedding endpoint.

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/philippgille/chromem-go"
)

// unitVector hashes each word into a fixed-dimension term-frequency vector and
// normalizes it, giving a deterministic cosine similarity between texts.
func unitVector(text string) []float32 {
	const dim = 64
	vec := make([]float32, dim)
	for _, w := range strings.Fields(strings.ToLower(text)) {
		w = strings.Trim(w, ".,:;#`()\"'")
		if w == "" {
			continue
		}
		var h uint32 = 2166136261
		for i := 0; i < len(w); i++ {
			h ^= uint32(w[i])
			h *= 16777619
		}
		vec[h%dim]++
	}
	var norm float32
	for _, v := range vec {
		norm += v * v
	}
	if norm == 0 {
		vec[0] = 1
		return vec
	}
	inv := float32(1.0 / math.Sqrt(float64(norm)))
	for i := range vec {
		vec[i] *= inv
	}
	return vec
}

// newUnitManager opens a Manager over a temp dir with stubbed embeddings.
// Texts containing "FAIL-EMBED" make the embedder error, for failure-path
// tests.
func newUnitManager(t *testing.T, mutate func(*Config)) *Manager {
	t.Helper()
	cfg := DefaultConfig()
	cfg.EmbeddingModel = "granite-embedding" // no task prefixes: simplest path
	if mutate != nil {
		mutate(&cfg)
	}
	m := NewManager(cfg)
	m.newEmbeddingFunc = func(_, _ string) chromem.EmbeddingFunc {
		return func(_ context.Context, text string) ([]float32, error) {
			if strings.Contains(text, "FAIL-EMBED") {
				return nil, fmt.Errorf("stub embedding failure")
			}
			return unitVector(text), nil
		}
	}
	if err := m.Open(context.Background(), t.TempDir()); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !m.Enabled() {
		t.Fatalf("manager not enabled: %v", m.loadErr)
	}
	return m
}

// TestDedupFiresAtDefaultImportance is a regression test: dedup must compare
// raw similarity, not the importance-blended rank score. At importance 0.5 the
// blended score of even an identical string maxes out at 0.8, below the 0.85
// DedupSimilarity default, so the old code never deduplicated.
func TestDedupFiresAtDefaultImportance(t *testing.T) {
	m := newUnitManager(t, nil)
	ctx := context.Background()
	content := "the project is built by running make which produces three binaries"

	first, created, err := m.Remember(ctx, RememberArgs{Kind: KindFact, Content: content, Importance: 0.5})
	if err != nil || !created {
		t.Fatalf("first Remember: created=%v err=%v", created, err)
	}
	second, created, err := m.Remember(ctx, RememberArgs{Kind: KindFact, Content: content, Importance: 0.5})
	if err != nil {
		t.Fatalf("second Remember: %v", err)
	}
	if created {
		t.Fatal("expected dedup nudge for identical content at importance 0.5, got a new entry")
	}
	if second.ID != first.ID {
		t.Fatalf("dedup returned wrong entry: %s != %s", second.ID, first.ID)
	}
	if len(m.List()) != 1 {
		t.Fatalf("expected 1 entry after dedup, got %d", len(m.List()))
	}
}

// TestDecayIdempotent verifies Decay no longer compounds: stored importance is
// untouched and repeated calls at the same age remove nothing extra.
func TestDecayIdempotent(t *testing.T) {
	m := newUnitManager(t, nil)
	ctx := context.Background()

	e, _, err := m.Remember(ctx, RememberArgs{Kind: KindTask, Content: "finish the migration of the transport layer", Importance: 0.5})
	if err != nil {
		t.Fatalf("Remember: %v", err)
	}
	// Backdate to 4 days old: with the 2-day task half-life the effective
	// importance is 0.5 * 0.25 = 0.125, above the 0.02 prune floor.
	m.index[e.ID].CreatedAt = time.Now().Add(-4 * 24 * time.Hour)

	for i := 0; i < 3; i++ {
		removed, err := m.Decay(ctx)
		if err != nil {
			t.Fatalf("Decay #%d: %v", i+1, err)
		}
		if removed != 0 {
			t.Fatalf("Decay #%d removed %d entries; entry above floor should survive every call", i+1, removed)
		}
	}
	if got := m.index[e.ID].Importance; got != 0.5 {
		t.Fatalf("stored importance mutated by Decay: got %v, want 0.5", got)
	}
}

// TestDecayEpisodeUsesConfigHalfLife verifies the HalfLifeDays knob actually
// drives episode decay (it used to be hardcoded to 14 days).
func TestDecayEpisodeUsesConfigHalfLife(t *testing.T) {
	ctx := context.Background()
	age := -10 * 24 * time.Hour // 10 days

	// Short half-life: a 10-day-old episode at importance 1.0 decays to
	// ~0.001 effective, below the floor — pruned.
	m := newUnitManager(t, func(c *Config) { c.HalfLifeDays = 1 })
	e, _, err := m.Remember(ctx, RememberArgs{Kind: KindEpisode, Content: "we debugged the stdio transport hang together", Importance: 1.0})
	if err != nil {
		t.Fatalf("Remember: %v", err)
	}
	m.index[e.ID].CreatedAt = time.Now().Add(age)
	if removed, _ := m.Decay(ctx); removed != 1 {
		t.Fatalf("half-life 1d: expected 10-day-old episode pruned, removed=%d", removed)
	}

	// Long half-life: same entry survives.
	m2 := newUnitManager(t, func(c *Config) { c.HalfLifeDays = 1000 })
	e2, _, err := m2.Remember(ctx, RememberArgs{Kind: KindEpisode, Content: "we debugged the stdio transport hang together", Importance: 1.0})
	if err != nil {
		t.Fatalf("Remember: %v", err)
	}
	m2.index[e2.ID].CreatedAt = time.Now().Add(age)
	if removed, _ := m2.Decay(ctx); removed != 0 {
		t.Fatalf("half-life 1000d: expected episode kept, removed=%d", removed)
	}
}

// TestRecallReturnsRawSimilarityAndCopies verifies Recall reports the raw
// cosine similarity (not the blended score) and hands back copies that don't
// alias the index.
func TestRecallReturnsRawSimilarityAndCopies(t *testing.T) {
	m := newUnitManager(t, nil)
	ctx := context.Background()
	content := "permission checks use category based rules"

	e, _, err := m.Remember(ctx, RememberArgs{Kind: KindFact, Content: content, Importance: 0.5})
	if err != nil {
		t.Fatalf("Remember: %v", err)
	}
	hits := m.Recall(ctx, content, 1)
	if len(hits) != 1 {
		t.Fatalf("expected 1 hit, got %d", len(hits))
	}
	// Identical text → cosine 1.0. The blended score at importance 0.5 would
	// be 0.8, so >0.9 proves we surfaced raw similarity.
	if hits[0].Similarity < 0.9 {
		t.Fatalf("Similarity = %v, want raw cosine ≈ 1.0 (blended score would be ≤0.8)", hits[0].Similarity)
	}
	hits[0].Content = "scribbled"
	if m.index[e.ID].Content != content {
		t.Fatal("Recall returned a live index pointer; mutation leaked into the store")
	}
	if m.index[e.ID].AccessCount != 1 {
		t.Fatalf("AccessCount = %d, want 1", m.index[e.ID].AccessCount)
	}
}

// TestUpdateRestoresVectorOnEmbedFailure verifies a failed re-embed during
// Update puts the old vector back instead of stranding the entry.
func TestUpdateRestoresVectorOnEmbedFailure(t *testing.T) {
	m := newUnitManager(t, nil)
	ctx := context.Background()
	content := "the makefile builds three binaries at once"

	e, _, err := m.Remember(ctx, RememberArgs{Kind: KindFact, Content: content, Importance: 0.5})
	if err != nil {
		t.Fatalf("Remember: %v", err)
	}
	if _, err := m.Update(ctx, e.ID, "FAIL-EMBED replacement content", nil); err == nil {
		t.Fatal("expected Update to fail when embedding fails")
	}
	if got := m.index[e.ID].Content; got != content {
		t.Fatalf("content changed despite failed update: %q", got)
	}
	hits := m.Recall(ctx, content, 1)
	if len(hits) != 1 || hits[0].ID != e.ID {
		t.Fatal("entry unrecallable after failed update; old vector was not restored")
	}
}

// TestFormatEntriesIncludesID verifies recall/list output carries entry ids so
// the model can target memory_update / memory_forget.
func TestFormatEntriesIncludesID(t *testing.T) {
	out := FormatEntries([]*Entry{{ID: "abc123", Kind: KindFact, Content: "x", Tags: []string{"t"}}})
	if !strings.Contains(out, "(id=abc123)") {
		t.Fatalf("FormatEntries output missing id: %q", out)
	}
}
