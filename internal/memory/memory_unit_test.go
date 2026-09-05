package memory

// Unit tests with a stubbed embedding backend (deterministic bag-of-words
// vectors, no live Ollama). Complements memory_smoke_test.go, which needs a
// real embedding endpoint.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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

// ageEntry ages both CreatedAt and LastAccessed of an index entry by d.
// Decay and prune anchor to the later of the two fields, so tests that age
// only CreatedAt do not actually age the entry.
func ageEntry(t *testing.T, m *Manager, id string, d time.Duration) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.index[id]
	if !ok {
		t.Fatalf("entry %s missing from index", id)
	}
	e.CreatedAt = e.CreatedAt.Add(-d)
	e.LastAccessed = e.LastAccessed.Add(-d)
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
	// Drain the background decay goroutine before TempDir cleanup.
	t.Cleanup(func() { _ = m.Close() })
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
	ageEntry(t, m, e.ID, 4*24*time.Hour)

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
	m.index[e.ID].LastAccessed = time.Now().Add(age)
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
	m2.index[e2.ID].LastAccessed = time.Now().Add(age)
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
	failContent := "FAIL-EMBED replacement content"
	if _, err := m.Update(ctx, e.ID, UpdateArgs{Content: &failContent}); err == nil {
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

// TestRecallFilteredByKindAndTags verifies metadata filters narrow semantic
// recall.
func TestRecallFilteredByKindAndTags(t *testing.T) {
	// Disable dedup (threshold above any cosine) so two overlapping-wording
	// entries can coexist for the filter to distinguish.
	m := newUnitManager(t, func(c *Config) { c.DedupSimilarity = 1.1 })
	ctx := context.Background()
	if _, _, err := m.Remember(ctx, RememberArgs{Kind: KindFact, Content: "the gateway listens on port eight thousand", Tags: []string{"net"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Remember(ctx, RememberArgs{Kind: KindDecision, Content: "the gateway listens on port eight thousand for now", Tags: []string{"decision-log"}}); err != nil {
		t.Fatal(err)
	}

	hits := m.RecallFiltered(ctx, "gateway port", 5, Filter{Kind: KindDecision})
	if len(hits) != 1 || hits[0].Kind != KindDecision {
		t.Fatalf("kind filter: got %d hits, want exactly the decision entry", len(hits))
	}
	hits = m.RecallFiltered(ctx, "gateway port", 5, Filter{Tags: []string{"net", "unused"}})
	if len(hits) != 1 || hits[0].Tags[0] != "net" {
		t.Fatalf("tag filter: got %d hits, want exactly the net-tagged entry", len(hits))
	}
	if hits = m.RecallFiltered(ctx, "gateway port", 5, Filter{Kind: KindTask}); len(hits) != 0 {
		t.Fatalf("non-matching kind filter returned %d hits, want 0", len(hits))
	}
}

// TestListFiltered verifies list filtering and the limit cap.
func TestListFiltered(t *testing.T) {
	m := newUnitManager(t, nil)
	ctx := context.Background()
	for i, c := range []string{"alpha fact one", "bravo fact two", "charlie fact three"} {
		kind := KindFact
		if i == 2 {
			kind = KindTask
		}
		if _, _, err := m.Remember(ctx, RememberArgs{Kind: kind, Content: c}); err != nil {
			t.Fatal(err)
		}
	}
	if got := m.ListFiltered(Filter{Kind: KindFact}, 0); len(got) != 2 {
		t.Fatalf("kind filter: got %d entries, want 2", len(got))
	}
	if got := m.ListFiltered(Filter{}, 2); len(got) != 2 {
		t.Fatalf("limit: got %d entries, want 2", len(got))
	}
}

// TestDedupMergesTagsAndImportance verifies a dedup nudge folds the new call's
// tags and importance into the existing entry instead of dropping them.
func TestDedupMergesTagsAndImportance(t *testing.T) {
	m := newUnitManager(t, nil)
	ctx := context.Background()
	content := "the ci pipeline runs on github actions"

	first, _, err := m.Remember(ctx, RememberArgs{Kind: KindFact, Content: content, Importance: 0.4, Tags: []string{"ci"}})
	if err != nil {
		t.Fatal(err)
	}
	merged, created, err := m.Remember(ctx, RememberArgs{Kind: KindFact, Content: content, Importance: 0.9, Tags: []string{"ci", "infra"}})
	if err != nil || created {
		t.Fatalf("expected dedup nudge, created=%v err=%v", created, err)
	}
	if merged.Importance != 0.9 {
		t.Fatalf("importance not raised on merge: got %v, want 0.9", merged.Importance)
	}
	if len(merged.Tags) != 2 {
		t.Fatalf("tags not merged: %v", merged.Tags)
	}
	if got := m.index[first.ID]; got.Importance != 0.9 || len(got.Tags) != 2 {
		t.Fatalf("merge not persisted to index: imp=%v tags=%v", got.Importance, got.Tags)
	}
}

// TestRememberNormalizesUnknownKind verifies arbitrary kinds fold to fact so
// decay/display behaviour stays predictable.
func TestRememberNormalizesUnknownKind(t *testing.T) {
	m := newUnitManager(t, nil)
	e, _, err := m.Remember(context.Background(), RememberArgs{Kind: Kind("convention"), Content: "slash commands need three registration sites"})
	if err != nil {
		t.Fatal(err)
	}
	if e.Kind != KindFact {
		t.Fatalf("unknown kind stored as %q, want fact", e.Kind)
	}
}

// TestOpenSharedReturnsSameManagerPerDir verifies the process-wide registry
// hands concurrent sessions over the same project a single Manager.
func TestOpenSharedReturnsSameManagerPerDir(t *testing.T) {
	cfg := DefaultConfig()
	cfg.EmbeddingModel = "granite-embedding"
	dirA, dirB := t.TempDir(), t.TempDir()

	a1 := OpenShared(context.Background(), cfg, dirA)
	a2 := OpenShared(context.Background(), cfg, dirA)
	b := OpenShared(context.Background(), cfg, dirB)
	if a1 != a2 {
		t.Fatal("same project dir returned distinct managers")
	}
	if a1 == b {
		t.Fatal("different project dirs share a manager")
	}
	// Shared managers are process-wide, so nothing else will close them:
	// drain the background housekeeping goroutines here so their writes
	// cannot race the TempDir cleanup.
	t.Cleanup(func() {
		_ = a1.Close()
		_ = b.Close()
	})
}

// TestOpenSharedOpensAsyncAndGatesAtCallTime pins the contract the bridge
// depends on when it registers the memory_* tools. OpenShared returns before
// Open has run, so Enabled() is normally still false at session-construction
// time — a caller that gates tool REGISTRATION on it loses the tools for the
// whole session (the regression from 66fbac5). Readiness is therefore a
// call-time gate: an unopened manager must reject every operation with an
// error rather than panicking, and the manager must report Enabled once the
// background open settles. The concurrent probes below also cover the
// underlying data race — Open mutates enabled/store/index on its own
// goroutine while callers read them.
func TestOpenSharedOpensAsyncAndGatesAtCallTime(t *testing.T) {
	ctx := context.Background()
	cfg := DefaultConfig()
	cfg.EmbeddingModel = "granite-embedding"

	// A manager that was never opened rejects operations instead of panicking
	// on its nil store.
	unopened := NewManager(cfg)
	if unopened.Enabled() {
		t.Fatal("manager reports enabled before Open")
	}
	if _, _, err := unopened.Remember(ctx, RememberArgs{Kind: KindFact, Content: "unopened"}); err == nil {
		t.Fatal("Remember on an unopened manager: want error, got nil")
	}
	if _, err := unopened.Update(ctx, "id", UpdateArgs{}); err == nil {
		t.Fatal("Update on an unopened manager: want error, got nil")
	}
	if err := unopened.Forget(ctx, "id"); err == nil {
		t.Fatal("Forget on an unopened manager: want error, got nil")
	}
	if got := unopened.Recall(ctx, "anything at all", 3); got != nil {
		t.Fatalf("Recall on an unopened manager: want nil, got %v", got)
	}

	m := OpenShared(ctx, cfg, t.TempDir())
	// Read the fields Open mutates while Open is still running.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.Enabled()
			m.Status()
			m.List()
		}()
	}
	wg.Wait()

	// Close drains the in-flight Open (and the housekeeping goroutine it
	// spawns) without shutting the manager down.
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !m.Enabled() {
		t.Fatalf("manager not enabled after open settled: %+v", m.Status())
	}
}

// TestAccessStatsThrottledAndFlushedOnClose verifies pure recalls don't
// rewrite the index every query, and Close persists what's pending.
func TestAccessStatsThrottledAndFlushedOnClose(t *testing.T) {
	m := newUnitManager(t, nil)
	ctx := context.Background()
	content := "transcripts are written as line delimited json"
	e, _, err := m.Remember(ctx, RememberArgs{Kind: KindFact, Content: content})
	if err != nil {
		t.Fatal(err)
	}

	diskCount := func() int {
		t.Helper()
		var entries []*Entry
		data, err := os.ReadFile(m.indexPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &entries); err != nil {
			t.Fatal(err)
		}
		for _, de := range entries {
			if de.ID == e.ID {
				return de.AccessCount
			}
		}
		t.Fatal("entry missing from disk index")
		return -1
	}

	// Remember's save opened the throttle window, so neither recall may
	// rewrite the index; the bumps stay in memory until Close flushes them.
	m.Recall(ctx, content, 1)
	m.Recall(ctx, content, 1)
	if got := diskCount(); got != 0 {
		t.Fatalf("recall within throttle window rewrote index: disk AccessCount=%d, want 0", got)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := diskCount(); got != 2 {
		t.Fatalf("Close did not flush pending stats: disk AccessCount=%d, want 2", got)
	}
}

// modelAwareUnitVector builds a deterministic vector that depends on BOTH the
// text and the model name, so a model change produces a genuinely different
// vector for the same content. Different models salt the hash differently.
func modelAwareUnitVector(model, text string) []float32 {
	const dim = 64
	vec := make([]float32, dim)
	seed := model // salt: same text, different model -> different bucket.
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
		// Fold the model salt into the hash so the bucket differs per model.
		for i := 0; i < len(seed); i++ {
			h ^= uint32(seed[i])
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

// newModelAwareManager builds a Manager whose fake embedder is model-aware:
// the same text yields a different vector per model name. dir is reused across
// re-opens so the persistent chromem store is carried between calls.
func newModelAwareManager(t *testing.T, dir string, model string) *Manager {
	t.Helper()
	cfg := DefaultConfig()
	cfg.EmbeddingModel = model
	m := NewManager(cfg)
	m.newEmbeddingFunc = func(mdl, _ string) chromem.EmbeddingFunc {
		return func(_ context.Context, text string) ([]float32, error) {
			if strings.Contains(text, "FAIL-EMBED") {
				return nil, fmt.Errorf("stub embedding failure")
			}
			return modelAwareUnitVector(mdl, text), nil
		}
	}
	if err := m.Open(context.Background(), dir); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !m.Enabled() {
		t.Fatalf("manager not enabled: %v", m.loadErr)
	}
	// Drain the background housekeeping goroutine (re-embed + decay) before
	// any assertions that depend on it, and before TempDir cleanup.
	t.Cleanup(func() { _ = m.Close() })
	return m
}

// readStoredModel reads memory.meta.json from a manager's dir.
func readStoredModel(t *testing.T, m *Manager) string {
	t.Helper()
	data, err := os.ReadFile(m.metaPath)
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatal(err)
	}
	var meta storeMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatal(err)
	}
	return meta.EmbeddingModel
}

// TestAutoReembedOnModelChange verifies that re-opening a populated memory
// store with a different embedding model re-embeds every entry under the new
// model and stamps the model marker. Recall must still find the entry after
// the migration.
func TestAutoReembedOnModelChange(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	// Phase 1: populate under model A.
	mA := newModelAwareManager(t, dir, "model-alpha")
	content := "the chromem store lives under the memory dir"
	if _, _, err := mA.Remember(ctx, RememberArgs{Kind: KindFact, Content: content}); err != nil {
		t.Fatal(err)
	}
	// Confirm recall works under model A.
	hits := mA.Recall(ctx, content, 1)
	if len(hits) == 0 {
		t.Fatal("recall under model A found nothing before migration")
	}
	// Stamp the marker explicitly (Remember doesn't write meta); this mimics
	// a store that was saved with its model recorded.
	mA.mu.Lock()
	mA.stored = storeMeta{EmbeddingModel: "model-alpha", EmbeddingURL: mA.config.EmbeddingURL}
	if err := mA.saveMeta(); err != nil {
		t.Fatal(err)
	}
	mA.mu.Unlock()

	// Phase 2: re-open the same dir under model B. Open should detect the
	// mismatch and auto-re-embed (in the background); drain it, then assert.
	mB := newModelAwareManager(t, dir, "model-beta")
	_ = mB.Close() // drain the background re-embed before asserting
	if got := readStoredModel(t, mB); got != "model-beta" {
		t.Fatalf("stored model after re-embed = %q, want model-beta", got)
	}
	// The entry content is unchanged; recall under model B must still find it.
	hits = mB.Recall(ctx, content, 1)
	if len(hits) == 0 {
		t.Fatal("recall under model B found nothing after auto re-embed")
	}
	if hits[0].Content != content {
		t.Fatalf("recalled content changed: got %q", hits[0].Content)
	}
	if hits[0].Similarity < 0.9 {
		t.Fatalf("similarity after re-embed too low: %.3f", hits[0].Similarity)
	}
}

// TestAutoReembedEmptyStoreStampsMarker verifies that opening an empty store
// (no entries) with no existing marker just stamps the current model rather
// than attempting a re-embed.
func TestAutoReembedEmptyStoreStampsMarker(t *testing.T) {
	dir := t.TempDir()
	m := newModelAwareManager(t, dir, "model-empty")
	if got := readStoredModel(t, m); got != "model-empty" {
		t.Fatalf("empty store marker = %q, want model-empty", got)
	}
	if m.Status().StoredModel != "model-empty" {
		t.Fatalf("Status.StoredModel = %q, want model-empty", m.Status().StoredModel)
	}
}

// TestManualReembed verifies the exported ReEmbed path re-embeds under the
// current model and stamps the marker, without relying on a model change.
// (Open already stamps the marker for an initially-empty store; ReEmbed must
// keep it correct and re-embed any entries added since.)
func TestManualReembed(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	m := newModelAwareManager(t, dir, "model-manual")
	if _, _, err := m.Remember(ctx, RememberArgs{Kind: KindFact, Content: "manual reembed content here"}); err != nil {
		t.Fatal(err)
	}
	content := "manual reembed content here"
	// Recall works before re-embed.
	if hits := m.Recall(ctx, content, 1); len(hits) == 0 {
		t.Fatal("recall before re-embed found nothing")
	}
	n, err := m.ReEmbed(ctx)
	if err != nil {
		t.Fatalf("ReEmbed: %v", err)
	}
	if n != 1 {
		t.Fatalf("ReEmbed count = %d, want 1", n)
	}
	if got := readStoredModel(t, m); got != "model-manual" {
		t.Fatalf("marker after re-embed = %q, want model-manual", got)
	}
	// Recall still works after re-embed.
	if hits := m.Recall(ctx, content, 1); len(hits) == 0 {
		t.Fatal("recall after re-embed found nothing")
	}
}

// TestStatusShowsStaleModel verifies FormatStatus surfaces a stored/configured
// mismatch so users can see when a re-embed is pending.
func TestStatusShowsStaleModel(t *testing.T) {
	dir := t.TempDir()
	m := newModelAwareManager(t, dir, "model-new")
	// Manually mark the store as built with an old model.
	m.mu.Lock()
	m.stored = storeMeta{EmbeddingModel: "model-old"}
	m.mu.Unlock()
	st := m.Status()
	out := st.FormatStatus()
	if !strings.Contains(out, "Stored model: model-old (stale") {
		t.Fatalf("FormatStatus missing stale marker, got:\n%s", out)
	}
}

// newModelAwareManagerWithBackend is newModelAwareManager with an explicit
// embedding backend, so a backend-only change (same model) can be tested.
func newModelAwareManagerWithBackend(t *testing.T, dir, model, backend string) *Manager {
	t.Helper()
	cfg := DefaultConfig()
	cfg.EmbeddingModel = model
	cfg.EmbeddingBackend = backend
	m := NewManager(cfg)
	m.newEmbeddingFunc = func(mdl, _ string) chromem.EmbeddingFunc {
		return func(_ context.Context, text string) ([]float32, error) {
			if strings.Contains(text, "FAIL-EMBED") {
				return nil, fmt.Errorf("stub embedding failure")
			}
			return modelAwareUnitVector(mdl, text), nil
		}
	}
	if err := m.Open(context.Background(), dir); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !m.Enabled() {
		t.Fatalf("manager not enabled: %v", m.loadErr)
	}
	// Drain the background housekeeping goroutine (re-embed + decay) before
	// any assertions that depend on it, and before TempDir cleanup.
	t.Cleanup(func() { _ = m.Close() })
	return m
}

// readStoredBackend reads memory.meta.json's embeddingBackend field.
func readStoredBackend(t *testing.T, m *Manager) string {
	t.Helper()
	data, err := os.ReadFile(m.metaPath)
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatal(err)
	}
	var meta storeMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatal(err)
	}
	return meta.EmbeddingBackend
}

// TestAutoReembedOnBackendChange verifies that switching the embedding backend
// (ollama -> voyage) with the SAME model name still triggers a re-embed: the
// vectors come from a different provider's model and are not comparable.
func TestAutoReembedOnBackendChange(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	// Phase 1: populate under ollama (empty backend).
	mA := newModelAwareManagerWithBackend(t, dir, "shared-model", "")
	content := "backend migration re-embeds on provider change"
	if _, _, err := mA.Remember(ctx, RememberArgs{Kind: KindFact, Content: content}); err != nil {
		t.Fatal(err)
	}
	if hits := mA.Recall(ctx, content, 1); len(hits) == 0 {
		t.Fatal("recall under ollama found nothing before migration")
	}
	// Stamp the marker as ollama-built.
	mA.mu.Lock()
	mA.stored = storeMeta{EmbeddingModel: "shared-model", EmbeddingBackend: ""}
	if err := mA.saveMeta(); err != nil {
		t.Fatal(err)
	}
	mA.mu.Unlock()

	// Phase 2: re-open same dir, same model, but voyage backend. Open should
	// detect the backend change and re-embed (in the background); drain it.
	mB := newModelAwareManagerWithBackend(t, dir, "shared-model", "voyage")
	_ = mB.Close() // drain the background re-embed before asserting
	if got := readStoredBackend(t, mB); got != "voyage" {
		t.Fatalf("stored backend after re-embed = %q, want voyage", got)
	}
	hits := mB.Recall(ctx, content, 1)
	if len(hits) == 0 {
		t.Fatal("recall after backend-change re-embed found nothing")
	}
	if hits[0].Content != content {
		t.Fatalf("content changed after re-embed: got %q", hits[0].Content)
	}
}

// TestNoReembedWhenBackendUnchanged confirms that re-opening with the same
// model AND same backend does NOT trigger a re-embed (sanity: the storedNeeds
// check is not over-firing). We detect this by counting embed calls.
func TestNoReembedWhenBackendUnchanged(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	// Use a counting embedder so we can assert re-open didn't re-embed.
	var embedCount int32
	cfg := DefaultConfig()
	cfg.EmbeddingModel = "stable-model"
	cfg.EmbeddingBackend = "ollama"
	mk := func() *Manager {
		mm := NewManager(cfg)
		mm.newEmbeddingFunc = func(_, _ string) chromem.EmbeddingFunc {
			return func(_ context.Context, text string) ([]float32, error) {
				atomic.AddInt32(&embedCount, 1)
				return modelAwareUnitVector("stable-model", text), nil
			}
		}
		if err := mm.Open(ctx, dir); err != nil {
			t.Fatalf("Open: %v", err)
		}
		// Drain the background housekeeping goroutine (decay-only on this
		// path) before returning, so its writes never race TempDir cleanup.
		t.Cleanup(func() { _ = mm.Close() })
		return mm
	}
	m1 := mk()
	if _, _, err := m1.Remember(ctx, RememberArgs{Kind: KindFact, Content: "stable content for no reembed"}); err != nil {
		t.Fatal(err)
	}
	afterFirst := atomic.LoadInt32(&embedCount)

	// Re-open: same model, same backend → no re-embed, so embed count must not
	// grow by the entry count. Draining via Close first ensures the
	// housekeeping goroutine (decay only here) has fully finished.
	m2 := mk()
	_ = m2.Close()
	afterReopen := atomic.LoadInt32(&embedCount)
	if afterReopen > afterFirst {
		t.Fatalf("re-open with unchanged model/backend re-embedded: embed calls grew %d→%d", afterFirst, afterReopen)
	}
}

// TestRememberDoesNotClobberUpdatedEntry is a regression test for the ID
// collision bug: IDs are content-addressed and kept through Update, so
// Remembering the ORIGINAL content after that entry was updated used to
// recompute the same ID and silently overwrite the updated entry (its tags,
// importance and access stats were destroyed). The collision guard must nudge
// instead of write.
func TestRememberDoesNotClobberUpdatedEntry(t *testing.T) {
	m := newUnitManager(t, nil)
	ctx := context.Background()
	original := "the build gate runs make before any release is tagged"
	updated := "the build gate runs make AND go vet before any release is tagged"

	// Store, then update: the ID stays that of the original content.
	e, created, err := m.Remember(ctx, RememberArgs{Kind: KindFact, Content: original, Importance: 0.6, Tags: []string{"build"}})
	if err != nil || !created {
		t.Fatalf("Remember original: created=%v err=%v", created, err)
	}
	id := e.ID
	updatedEntry, err := m.Update(ctx, id, UpdateArgs{Content: &updated})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}

	// Re-remember the ORIGINAL content. Its hash collides with the live ID.
	// (The updated content is lexically near enough that the dedup search may
	// or may not fire depending on the stub embedder; the collision guard must
	// protect us either way.)
	if _, created, err := m.Remember(ctx, RememberArgs{Kind: KindFact, Content: original, Importance: 0.6}); err != nil {
		t.Fatalf("re-Remember original: %v", err)
	} else if created {
		t.Fatal("re-remembering the original content after an update must not create a new entry")
	}

	// The live entry must still be the updated one, with its stats intact.
	cur, err := m.GetEntry(id)
	if err != nil {
		t.Fatalf("GetEntry: %v", err)
	}
	if cur.ID != id || cur.Content != updated {
		t.Fatalf("updated entry was clobbered: got content=%q (id=%s), want %q (id=%s)", cur.Content, cur.ID, updated, id)
	}
	_ = updatedEntry
}

// TestRememberForceBypassesDedupNudge verifies the force flag stores a
// genuinely-different entry even when a near-duplicate would nudge.
func TestRememberForceBypassesDedupNudge(t *testing.T) {
	m := newUnitManager(t, nil)
	ctx := context.Background()

	first, created, err := m.Remember(ctx, RememberArgs{Kind: KindFact, Content: "api gateway listens on 8080", Importance: 0.5})
	if err != nil || !created {
		t.Fatalf("first Remember: created=%v err=%v", created, err)
	}
	// Near-duplicate: one extra word keeps raw cosine ~0.91 with the stub
	// embedder — above the 0.85 dedup threshold, so the nudge fires.
	nudged, created, err := m.Remember(ctx, RememberArgs{Kind: KindFact, Content: "api gateway listens on port 8080", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatalf("near-duplicate should have nudged (stub similarity %.2f below expectation)", nudged.Similarity)
	}
	// Force the same near-duplicate: must bypass the nudge and create.
	forced, created, err := m.Remember(ctx, RememberArgs{Kind: KindFact, Content: "api gateway listens on port 8080", Importance: 0.5, Force: true})
	if err != nil {
		t.Fatalf("forced Remember: %v", err)
	}
	if !created {
		t.Fatalf("Force must create the entry; got nudge for id=%s sim=%.2f", forced.ID, forced.Similarity)
	}
	if forced.ID == first.ID {
		t.Fatal("forced entry must have its own ID, distinct from the near-duplicate")
	}
}

// TestRememberCollisionNudgeReportsPerfectSimilarity checks the collision-path
// nudge reports similarity exactly 1.0 so tool output can tell the model the
// match is exact. The guard path is reached by updating an entry to dissimilar
// content (the vector is re-embedded under the kept ID) and then re-Remembering
// the original content: the dedup search misses, the recomputed ID collides.
func TestRememberCollisionNudgeReportsPerfectSimilarity(t *testing.T) {
	m := newUnitManager(t, nil)
	ctx := context.Background()
	original := "alpha beta gamma delta collision nudge test"
	rewritten := "completely different words with no overlap at all here"

	e, created, err := m.Remember(ctx, RememberArgs{Kind: KindDecision, Content: original, Importance: 0.5})
	if err != nil || !created {
		t.Fatalf("first Remember: created=%v err=%v", created, err)
	}
	if _, err := m.Update(ctx, e.ID, UpdateArgs{Content: &rewritten}); err != nil {
		t.Fatalf("Update: %v", err)
	}

	again, created, err := m.Remember(ctx, RememberArgs{Kind: KindDecision, Content: original, Importance: 0.4})
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("re-Remembering the original content after an update must not create a new entry")
	}
	if again.ID != e.ID {
		t.Fatalf("collision nudge returned id=%s, want %s", again.ID, e.ID)
	}
	if got := again.Similarity; got != 1 {
		t.Fatalf("collision nudge similarity = %.2f, want exactly 1.00", got)
	}
	// The live entry must still be the rewritten one.
	if cur, err := m.GetEntry(e.ID); err != nil || cur.Content != rewritten {
		t.Fatalf("entry content after collision nudge = %q (err %v), want %q", cur.Content, err, rewritten)
	}
}

// TestDecayedEntriesDroppedFromRecall is a regression test for the missing
// score floor: a decaying entry can pass the raw-similarity gate while its
// blended score is near zero. Such entries must not surface just because
// fewer than k better hits exist.
func TestDecayedEntriesDroppedFromRecall(t *testing.T) {
	m := newUnitManager(t, nil)
	ctx := context.Background()

	// One dead task: old enough that its decay factor is essentially zero.
	old := "stale task about the old deployment workflow"
	e, created, err := m.Remember(ctx, RememberArgs{Kind: KindTask, Content: old, Importance: 0.5})
	if err != nil || !created {
		t.Fatalf("Remember old task: created=%v err=%v", created, err)
	}
	// Age it: CreatedAt/LastAccessed 90 days ago → decay factor ≈ 2^-45 ≈ 0.
	ageEntry(t, m, e.ID, 90*24*time.Hour)

	// The exact same query text gives raw similarity ~1 — well above
	// MinSimilarity — but the blended score must fall below the floor.
	got := m.Recall(ctx, old, 5)
	for _, r := range got {
		if r.ID == e.ID {
			t.Fatalf("decayed task (age 90d, blended score ~%.4f) leaked into recall", m.rank(r.Similarity, r, time.Now()))
		}
	}
}

// TestFreshTaskStillRecalled guards the floor change: a recent decaying entry
// with a healthy blended score must still be recalled (the floor must not
// start suppressing everything).
func TestFreshTaskStillRecalled(t *testing.T) {
	m := newUnitManager(t, nil)
	ctx := context.Background()
	content := "deploy via the blue green workflow staging first"
	if _, created, err := m.Remember(ctx, RememberArgs{Kind: KindTask, Content: content, Importance: 0.7}); err != nil || !created {
		t.Fatalf("Remember task: created=%v err=%v", created, err)
	}
	got := m.Recall(ctx, "deploy workflow staging", 5)
	if len(got) == 0 {
		t.Fatal("fresh task missing from recall; score floor is too aggressive")
	}
	if got[0].Content != content {
		t.Fatalf("recalled %q, want %q", got[0].Content, content)
	}
}

// TestLoadIndexSkipsNullAndEmptyEntries verifies a hand-edited or partially
// written sidecar with null elements / empty IDs loads without panicking and
// without creating phantom entries.
func TestLoadIndexSkipsNullAndEmptyEntries(t *testing.T) {
	dir := t.TempDir()
	memDir := filepath.Join(dir, ".llamington", "memory")
	if err := os.MkdirAll(memDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// One null, one empty-ID, one unknown-kind, one good entry.
	sidecar := `[
		null,
		{"id":"", "kind":"fact", "content":"no id", "createdAt":"2026-01-01T00:00:00Z"},
		{"id":"cafe1234", "kind":"weird-kind", "content":"unknown kind entry", "createdAt":"2026-01-01T00:00:00Z", "importance":0.5},
		{"id":"dead5678", "kind":"decision", "content":"a real decision", "createdAt":"2026-01-01T00:00:00Z", "importance":0.5}
	]`
	if err := os.WriteFile(filepath.Join(memDir, "memory.json"), []byte(sidecar), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewManager(DefaultConfig())
	m.newEmbeddingFunc = func(_, _ string) chromem.EmbeddingFunc {
		return func(_ context.Context, text string) ([]float32, error) { return unitVector(text), nil }
	}
	if err := m.Open(context.Background(), dir); err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })

	if got := len(m.ListFiltered(Filter{}, 0)); got != 2 {
		t.Fatalf("loaded %d entries, want 2 (null and empty-ID skipped)", got)
	}
	e, err := m.GetEntry("cafe1234")
	if err != nil {
		t.Fatalf("unknown-kind entry missing: %v", err)
	}
	if e.Kind != KindFact {
		t.Fatalf("unknown kind %q not folded to fact", e.Kind)
	}
}

// TestRememberRollsBackOnIndexSaveFailure verifies that when the sidecar write
// fails, Remember undoes the index insertion AND deletes the vector it already
// wrote, and reports the error instead of a false success.
func TestRememberRollsBackOnIndexSaveFailure(t *testing.T) {
	m := newUnitManager(t, nil)
	ctx := context.Background()

	before := len(m.ListFiltered(Filter{}, 0))
	vectorsBefore := m.store.Count()

	// Make every future saveIndex fail by pointing the sidecar at a directory.
	m.mu.Lock()
	m.indexPath = filepath.Join(t.TempDir(), "no-such-dir", "memory.json")
	m.mu.Unlock()

	_, created, err := m.Remember(ctx, RememberArgs{Kind: KindFact, Content: "must not leak when the sidecar fails", Importance: 0.5})
	if err == nil {
		t.Fatal("Remember must report the sidecar failure")
	}
	if created {
		t.Fatal("Remember must not claim creation when persistence failed")
	}

	m.mu.RLock()
	after := len(m.index)
	m.mu.RUnlock()
	if after != before {
		t.Fatalf("index grew %d → %d despite failed save", before, after)
	}
	if got := m.store.Count(); got != vectorsBefore {
		t.Fatalf("vector count %d → %d; the new vector was not rolled back", vectorsBefore, got)
	}
}

// TestUpdateCanChangeKindAndTags verifies UpdateArgs can reclassify an entry
// (task → fact) and replace its tag set, with the ID stable.
func TestUpdateCanChangeKindAndTags(t *testing.T) {
	m := newUnitManager(t, nil)
	ctx := context.Background()

	e, created, err := m.Remember(ctx, RememberArgs{Kind: KindTask, Content: "wire the deploy hook before friday", Importance: 0.4, Tags: []string{"chores"}})
	if err != nil || !created {
		t.Fatalf("Remember: created=%v err=%v", created, err)
	}
	fact := KindFact
	tags := []string{"deploy", "infra"}
	updated, err := m.Update(ctx, e.ID, UpdateArgs{Kind: &fact, Tags: &tags})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.Kind != KindFact {
		t.Fatalf("kind not reclassified: %s", updated.Kind)
	}
	if len(updated.Tags) != 2 || updated.Tags[0] != "deploy" || updated.Tags[1] != "infra" {
		t.Fatalf("tags not replaced: %v", updated.Tags)
	}
	if updated.ID != e.ID {
		t.Fatalf("ID changed on update: %s → %s", e.ID, updated.ID)
	}
	// Kind filters must see the new kind.
	if got := m.ListFiltered(Filter{Kind: KindFact}, 0); len(got) != 1 || got[0].ID != e.ID {
		t.Fatalf("fact filter did not find the reclassified entry: %v", got)
	}
}

// TestUpdateOmittedFieldsKeepExisting verifies UpdateArgs leaves unspecified
// fields untouched.
func TestUpdateOmittedFieldsKeepExisting(t *testing.T) {
	m := newUnitManager(t, nil)
	ctx := context.Background()
	e, _, err := m.Remember(ctx, RememberArgs{Kind: KindPreference, Content: "prefer tabs over spaces", Importance: 0.7, Tags: []string{"style"}})
	if err != nil {
		t.Fatal(err)
	}
	imp := float32(0.9)
	updated, err := m.Update(ctx, e.ID, UpdateArgs{Importance: &imp})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.Importance != 0.9 {
		t.Fatalf("importance not updated: %.2f", updated.Importance)
	}
	if updated.Content != e.Content || updated.Kind != KindPreference || len(updated.Tags) != 1 || updated.Tags[0] != "style" {
		t.Fatalf("unspecified fields changed: content=%q kind=%s tags=%v", updated.Content, updated.Kind, updated.Tags)
	}
}

// TestPruneEvictsDecayingBeforeDurable verifies the blended-score eviction
// order: a stale low-importance task is evicted over a much older durable
// fact, and the entry Remember is returning is never pruned.
func TestPruneEvictsDecayingBeforeDurable(t *testing.T) {
	m := newUnitManager(t, func(c *Config) { c.MaxEntries = 3 })
	ctx := context.Background()

	// An old, high-importance durable fact.
	old, _, err := m.Remember(ctx, RememberArgs{Kind: KindDecision, Content: "chose chromem over sqlite for local first storage", Importance: 0.8})
	if err != nil {
		t.Fatal(err)
	}
	// Age the fact 2 years: under the old key (imp − age/365) it would be the
	// FIRST eviction candidate (0.8 − 2 = −1.2); under blended-score eviction
	// with durable-last, it must survive a stale task (blended ≈ 0).
	ageEntry(t, m, old.ID, 2*365*24*time.Hour)

	// A fresh task and a fresh fact to fill the cap.
	if _, _, err := m.Remember(ctx, RememberArgs{Kind: KindTask, Content: "write the changelog entry today", Importance: 0.5}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Remember(ctx, RememberArgs{Kind: KindFact, Content: "the api exposes jsonrpc over stdio", Importance: 0.5}); err != nil {
		t.Fatal(err)
	}

	// One more entry forces a prune: the stale-ish task is the natural victim
	// once we age it, since its decay factor tanks its blended score.
	victim, _, err := m.Remember(ctx, RememberArgs{Kind: KindTask, Content: "follow up on the flaky test", Importance: 0.3})
	if err != nil {
		t.Fatal(err)
	}
	ageEntry(t, m, victim.ID, 60*24*time.Hour)

	// This remember trips the cap (5 > 3) — pruning runs on this write.
	fresh, created, err := m.Remember(ctx, RememberArgs{Kind: KindFact, Content: "a brand new fact that just fits", Importance: 0.5})
	if err != nil || !created {
		t.Fatalf("Remember: created=%v err=%v", created, err)
	}

	// The aged durable fact and the brand-new entry must both survive.
	for _, want := range []string{old.ID, fresh.ID} {
		if _, err := m.GetEntry(want); err != nil {
			t.Errorf("expected entry %s to survive prune: %v", want, err)
		}
	}
	// The store must be back at the cap.
	if got := len(m.ListFiltered(Filter{}, 0)); got != 3 {
		t.Errorf("post-prune entry count = %d, want 3", got)
	}
	// The 60-day-old task at importance 0.3 should have been evicted (blended
	// score ≈ 0.72 × 2^-30 ≈ 0).
	if _, err := m.GetEntry(victim.ID); err == nil {
		t.Error("stale low-importance task survived prune over durable facts")
	}
}

// TestSaveIndexMergesConcurrentProcessWrites simulates the cross-process case
// (two Manager instances over the same dir, as two llamington processes would
// have): manager B writes an entry to the sidecar while manager A still holds
// a pre-write snapshot. A's next save must NOT drop B's entry — it must adopt
// it under the flock + merge path.
func TestSaveIndexMergesConcurrentProcessWrites(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	newMgr := func() *Manager {
		cfg := DefaultConfig()
		cfg.EmbeddingModel = "granite-embedding"
		mm := NewManager(cfg)
		mm.newEmbeddingFunc = func(_, _ string) chromem.EmbeddingFunc {
			return func(_ context.Context, text string) ([]float32, error) { return unitVector(text), nil }
		}
		if err := mm.Open(ctx, dir); err != nil {
			t.Fatalf("Open: %v", err)
		}
		t.Cleanup(func() { _ = mm.Close() })
		return mm
	}

	// Both managers load the same (empty) index.
	a := newMgr()
	b := newMgr()

	if _, _, err := a.Remember(ctx, RememberArgs{Kind: KindFact, Content: "manager a wrote this", Importance: 0.5}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.Remember(ctx, RememberArgs{Kind: KindFact, Content: "manager b wrote this", Importance: 0.5}); err != nil {
		t.Fatal(err)
	}
	// NOTE: b's Remember called saveIndex under the flock, which re-read the
	// sidecar and adopted a's entry. But b's in-memory index snapshot came
	// from ITS load — if the merge is missing, b's save would have dropped
	// a's entry. Verify both entries are present on disk for a third party.

	// A fresh manager (like a new process) must see BOTH entries.
	c := newMgr()
	aEntry, err := c.GetEntry(newID("manager a wrote this", KindFact))
	if err != nil {
		t.Fatalf("manager a's entry was dropped by b's concurrent write: %v", err)
	}
	if _, err := c.GetEntry(newID("manager b wrote this", KindFact)); err != nil {
		t.Fatalf("manager b's entry missing: %v", err)
	}
	_ = aEntry
}

// TestForgetNotResurrectedByMerge is a regression test for the flock-merge
// interaction: deleting an entry (Forget) and then writing again (Remember)
// must not resurrect the forgotten entry from the stale on-disk sidecar via
// the cross-process merge path.
func TestForgetNotResurrectedByMerge(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	newMgr := func() *Manager {
		cfg := DefaultConfig()
		cfg.EmbeddingModel = "granite-embedding"
		mm := NewManager(cfg)
		mm.newEmbeddingFunc = func(_, _ string) chromem.EmbeddingFunc {
			return func(_ context.Context, text string) ([]float32, error) { return unitVector(text), nil }
		}
		if err := mm.Open(ctx, dir); err != nil {
			t.Fatalf("Open: %v", err)
		}
		t.Cleanup(func() { _ = mm.Close() })
		return mm
	}

	a := newMgr()
	doomed, _, err := a.Remember(ctx, RememberArgs{Kind: KindFact, Content: "this entry will be forgotten", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	keeper, _, err := a.Remember(ctx, RememberArgs{Kind: KindFact, Content: "this entry stays", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Forget(ctx, doomed.ID); err != nil {
		t.Fatal(err)
	}
	// Trigger another save (which runs the merge) and confirm the forgotten
	// entry stays gone while the keeper persists.
	if _, _, err := a.Remember(ctx, RememberArgs{Kind: KindFact, Content: "a later write forces a save", Importance: 0.5}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.GetEntry(doomed.ID); err == nil {
		t.Error("forgotten entry was resurrected by the merge path")
	}
	if _, err := a.GetEntry(keeper.ID); err != nil {
		t.Errorf("keeper entry missing: %v", err)
	}
	// And a fresh reader (new "process") must not see the forgotten entry.
	fresh := newMgr()
	if _, err := fresh.GetEntry(doomed.ID); err == nil {
		t.Error("forgotten entry reappeared on disk after merge save")
	}
}

// TestOpenHealsZombieEntries verifies the reconcile pass: an index entry whose
// vector is missing (e.g. a crash between the vector write and the sidecar
// save left the entry recorded but vector-less — or vice versa) is re-embedded
// on open, making the sidecar the primary record.
func TestOpenHealsZombieEntries(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	// Build a store with one entry, then simulate a crash between the vector
	// write and the sidecar save leaving a zombie (sidecar entry, no vector).
	cfg := DefaultConfig()
	cfg.EmbeddingModel = "granite-embedding"
	m1 := NewManager(cfg)
	m1.newEmbeddingFunc = func(_, _ string) chromem.EmbeddingFunc {
		return func(_ context.Context, text string) ([]float32, error) { return unitVector(text), nil }
	}
	if err := m1.Open(ctx, dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m1.Close() })
	content := "the zombie heal pass re-embeds this"
	e, _, err := m1.Remember(ctx, RememberArgs{Kind: KindFact, Content: content, Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a zombie: delete the vector but keep the sidecar entry.
	if err := m1.store.Delete(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	if n := m1.store.Count(); n != 0 {
		t.Fatalf("vector not deleted: count=%d", n)
	}

	// Re-open: the reconcile pass must re-embed the zombie entry.
	m2 := NewManager(cfg)
	m2.newEmbeddingFunc = m1.newEmbeddingFunc
	if err := m2.Open(ctx, dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m2.Close() })
	_ = m2.Close() // drain background reconcile

	if got := m2.store.Count(); got != 1 {
		t.Fatalf("zombie not healed: store count=%d, want 1", got)
	}
	hits := m2.Recall(ctx, content, 1)
	if len(hits) == 0 || hits[0].ID != e.ID {
		t.Fatal("healed entry not recallable after reopen")
	}
}

// TestOpenSweepsOrphanedVectors verifies the orphan sweep: vector doc files
// with no sidecar entry (e.g. a lost sidecar) are removed from the chromem
// directory, keeping the vector store aligned with the primary sidecar.
func TestOpenSweepsOrphanedVectors(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	cfg := DefaultConfig()
	cfg.EmbeddingModel = "granite-embedding"
	mk := func() *Manager {
		mm := NewManager(cfg)
		mm.newEmbeddingFunc = func(_, _ string) chromem.EmbeddingFunc {
			return func(_ context.Context, text string) ([]float32, error) { return unitVector(text), nil }
		}
		if err := mm.Open(ctx, dir); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = mm.Close() })
		return mm
	}

	m1 := mk()
	live, _, err := m1.Remember(ctx, RememberArgs{Kind: KindFact, Content: "live entry whose vector must survive", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	// Write an orphan: a plausible doc file for an ID that has no sidecar entry.
	colDir := filepath.Join(dir, ".llamington", "memory", "chromem", chromemDocName("memory"))
	orphanName := chromemDocName("no-such-entry-anywhere") + ".gob"
	if err := os.WriteFile(filepath.Join(colDir, orphanName), []byte("orphan"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Re-open: reconcile must sweep the orphan but keep the live entry's doc.
	m2 := mk()
	_ = m2.Close() // drain background reconcile

	if _, err := os.Stat(filepath.Join(colDir, chromemDocName(live.ID)+".gob")); err != nil {
		t.Fatalf("live entry's vector file removed by sweep: %v", err)
	}
	if _, err := os.Stat(filepath.Join(colDir, orphanName)); err == nil {
		t.Fatal("orphaned vector file survived the sweep")
	}
	if _, err := os.Stat(filepath.Join(colDir, "00000000.gob")); err != nil {
		// Only meaningful if chromem wrote its metadata file; not fatal if absent.
		t.Log("chromem metadata file missing (may not exist in this version)")
	}
}

// TestOpenRebuildsCorruptChromem verifies the bricked-store recovery: a
// chromem dir with an unreadable document file would normally fail the whole
// open and soft-disable memory forever; now the dir is quarantined and the
// vectors are rebuilt from the sidecar.
func TestOpenRebuildsCorruptChromem(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	cfg := DefaultConfig()
	cfg.EmbeddingModel = "granite-embedding"
	mk := func() *Manager {
		mm := NewManager(cfg)
		mm.newEmbeddingFunc = func(_, _ string) chromem.EmbeddingFunc {
			return func(_ context.Context, text string) ([]float32, error) { return unitVector(text), nil }
		}
		if err := mm.Open(ctx, dir); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = mm.Close() })
		return mm
	}

	m1 := mk()
	content := "the corrupt store gets rebuilt from this sidecar entry"
	e, _, err := m1.Remember(ctx, RememberArgs{Kind: KindDecision, Content: content, Importance: 0.7})
	if err != nil {
		t.Fatal(err)
	}
	_ = m1.Close()

	// Corrupt every doc file in the collection dir (truncate to garbage).
	colDir := filepath.Join(dir, ".llamington", "memory", "chromem", chromemDocName("memory"))
	ents, err := os.ReadDir(colDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range ents {
		if strings.HasSuffix(ent.Name(), ".gob") {
			if err := os.WriteFile(filepath.Join(colDir, ent.Name()), []byte("{corrupt gob"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Re-open: must succeed by quarantining the corrupt dir and rebuilding.
	m2 := mk()
	if !m2.Enabled() {
		t.Fatalf("memory not functional after corrupt-store recovery: %v", m2.loadErr)
	}
	_ = m2.Close() // drain background reconcile (re-embeds from sidecar)

	hits := m2.Recall(ctx, content, 1)
	if len(hits) == 0 || hits[0].ID != e.ID {
		t.Fatal("entry not recallable after corrupt-store rebuild")
	}
	// A quarantine dir must exist.
	quarantines, _ := filepath.Glob(filepath.Join(dir, ".llamington", "memory", "chromem.corrupt-*"))
	if len(quarantines) == 0 {
		t.Fatal("corrupt chromem dir was not quarantined")
	}
}
