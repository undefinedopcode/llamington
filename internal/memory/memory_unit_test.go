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
	"strings"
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
	// mismatch and auto-re-embed.
	mB := newModelAwareManager(t, dir, "model-beta")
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
	// detect the backend change and re-embed.
	mB := newModelAwareManagerWithBackend(t, dir, "shared-model", "voyage")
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
		return mm
	}
	m1 := mk()
	if _, _, err := m1.Remember(ctx, RememberArgs{Kind: KindFact, Content: "stable content for no reembed"}); err != nil {
		t.Fatal(err)
	}
	afterFirst := atomic.LoadInt32(&embedCount)

	// Re-open: same model, same backend → no re-embed, so embed count must not
	// grow by the entry count.
	mk()
	afterReopen := atomic.LoadInt32(&embedCount)
	if afterReopen > afterFirst {
		t.Fatalf("re-open with unchanged model/backend re-embedded: embed calls grew %d→%d", afterFirst, afterReopen)
	}
}
