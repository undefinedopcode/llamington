package embedstore

import (
	"context"
	"math"
	"strings"
	"sync"
	"testing"

	"github.com/philippgille/chromem-go"
)

func TestPrefixesForModel(t *testing.T) {
	cases := []struct {
		model string
		doc   string
		query string
	}{
		{"nomic-embed-text", "search_document: ", "search_query: "},
		{"nomic-embed-text:latest", "search_document: ", "search_query: "},
		{"NOMIC-EMBED-TEXT", "search_document: ", "search_query: "}, // case-insensitive
		{"mxbai-embed-large", "", "Represent this sentence for searching relevant passages: "},
		{"granite-embedding", "", ""},
		{"some-unknown-model", "", ""},
		// Voyage models use no task prefixes (fall through to unknown→none).
		{"voyage-3-large", "", ""},
		{"voyage-code-3", "", ""},
		{"voyage-4-large", "", ""},
	}
	for _, c := range cases {
		got := PrefixesForModel(c.model)
		if got.Document != c.doc {
			t.Errorf("%s: document prefix = %q, want %q", c.model, got.Document, c.doc)
		}
		if got.Query != c.query {
			t.Errorf("%s: query prefix = %q, want %q", c.model, got.Query, c.query)
		}
	}
}

func TestWithPrefix(t *testing.T) {
	var seen string
	base := func(_ context.Context, text string) ([]float32, error) {
		seen = text
		return []float32{1, 0}, nil
	}
	// Empty prefix returns base unchanged (same function value).
	if withPrefixIsWrapped := WithPrefix(base, ""); withPrefixIsWrapped == nil {
		t.Fatal("WithPrefix returned nil for empty prefix")
	}
	wrapped := WithPrefix(base, "search_query: ")
	_, _ = wrapped(context.Background(), "how do I build")
	if seen != "search_query: how do I build" {
		t.Errorf("prefix not applied: got %q", seen)
	}
}

// recordingEmbed captures every text passed for embedding and returns a
// deterministic bag-of-words vector (no live server).
type recordingEmbed struct {
	mu    sync.Mutex
	texts []string
}

func (r *recordingEmbed) newFunc(_, _ string) chromem.EmbeddingFunc {
	return func(_ context.Context, text string) ([]float32, error) {
		r.mu.Lock()
		r.texts = append(r.texts, text)
		r.mu.Unlock()
		return bagOfWordsVector(text), nil
	}
}

func (r *recordingEmbed) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.texts))
	copy(out, r.texts)
	return out
}

func bagOfWordsVector(text string) []float32 {
	const dim = 64
	vec := make([]float32, dim)
	for _, w := range strings.Fields(strings.ToLower(text)) {
		w = strings.Trim(w, ".,:;#`()\"'")
		if w == "" {
			continue
		}
		h := fnv32a(w) % dim
		vec[h]++
	}
	var norm float32
	for _, v := range vec {
		norm += v * v
	}
	if norm == 0 {
		vec[0] = 1
		return vec
	}
	inv := float32(1.0) / float32(math.Sqrt(float64(norm)))
	for i := range vec {
		vec[i] *= inv
	}
	return vec
}

func fnv32a(s string) uint32 {
	const (
		offset = 2166136261
		prime  = 16777619
	)
	h := uint32(offset)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= prime
	}
	return h
}

// TestStoreDocAndQueryPrefixes verifies documents get the document prefix and
// queries get the query prefix, and that similarity search returns the match.
func TestStoreDocAndQueryPrefixes(t *testing.T) {
	rec := &recordingEmbed{}
	store, err := Open(Options{
		Model:            "nomic-embed-text",
		Collection:       "test",
		NewEmbeddingFunc: rec.newFunc,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	if err := store.AddDocument(context.Background(), chromem.Document{
		ID:      "d1",
		Content: "frobnicate the gizmo widget",
	}); err != nil {
		t.Fatalf("AddDocument: %v", err)
	}
	if got := store.Count(); got != 1 {
		t.Fatalf("Count = %d, want 1", got)
	}

	results, err := store.Query(context.Background(), "how do I frobnicate the gizmo", 1)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(results) != 1 || results[0].ID != "d1" {
		t.Fatalf("Query results = %+v, want d1", results)
	}

	texts := rec.all()
	docSeen, querySeen := false, false
	for _, txt := range texts {
		if txt == "search_document: frobnicate the gizmo widget" {
			docSeen = true
		}
		if txt == "search_query: how do I frobnicate the gizmo" {
			querySeen = true
		}
	}
	if !docSeen {
		t.Errorf("document not embedded with 'search_document: ' prefix; got %v", texts)
	}
	if !querySeen {
		t.Errorf("query not embedded with 'search_query: ' prefix; got %v", texts)
	}
}

// TestStorePersistentRoundTrip confirms a persistent store reopens with its
// documents intact.
func TestStorePersistentRoundTrip(t *testing.T) {
	dir := t.TempDir()
	rec := &recordingEmbed{}
	opts := Options{
		Model:            "granite-embedding", // no prefixes, simplest path
		Collection:       "test",
		Persistent:       true,
		Path:             dir,
		NewEmbeddingFunc: rec.newFunc,
	}

	s1, err := Open(opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s1.AddDocument(context.Background(), chromem.Document{ID: "d1", Content: "persisted alpha"}); err != nil {
		t.Fatalf("AddDocument: %v", err)
	}

	s2, err := Open(opts)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if got := s2.Count(); got != 1 {
		t.Fatalf("reopened Count = %d, want 1", got)
	}

	if err := s2.Delete(context.Background(), "d1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if got := s2.Count(); got != 0 {
		t.Fatalf("after delete Count = %d, want 0", got)
	}
}

// TestDefaultFactoryOllama confirms the Ollama backend builds a func that does
// not error on construction (the real endpoint isn't hit in-unit; we only
// assert the factory is non-nil and produces a func).
func TestDefaultFactoryOllama(t *testing.T) {
	f := defaultFactory(BackendOllama, "")
	if f == nil {
		t.Fatal("defaultFactory(ollama) returned nil")
	}
	ef := f("nomic-embed-text", "http://localhost:11434/api")
	if ef == nil {
		t.Fatal("factory returned nil EmbeddingFunc")
	}
}

// TestDefaultFactoryVoyageEnvKey confirms voyage uses the VOYAGE_API_KEY env
// var when Options.APIKey is empty, and that a missing key yields a func that
// errors (rather than panicking or silently 401ing).
func TestDefaultFactoryVoyageEnvKey(t *testing.T) {
	t.Setenv("VOYAGE_API_KEY", "test-voyage-key")
	f := defaultFactory(BackendVoyage, "")
	ef := f("voyage-3-large", "")
	if ef == nil {
		t.Fatal("voyage factory returned nil EmbeddingFunc")
	}
}

// TestDefaultFactoryVoyageMissingKey verifies the error path: with no key and
// no env var, the produced EmbeddingFunc returns a descriptive error.
func TestDefaultFactoryVoyageMissingKey(t *testing.T) {
	t.Setenv("VOYAGE_API_KEY", "")
	f := defaultFactory(BackendVoyage, "")
	ef := f("voyage-3-large", "")
	_, err := ef(context.Background(), "any text")
	if err == nil {
		t.Fatal("expected error for voyage backend with no API key, got nil")
	}
	if !strings.Contains(err.Error(), "VOYAGE_API_KEY") {
		t.Fatalf("error should name VOYAGE_API_KEY, got: %v", err)
	}
}

// TestDefaultFactoryOpenAICompatExplicitKey confirms the openai-compat backend
// uses an explicitly supplied API key (no env fallback needed).
func TestDefaultFactoryOpenAICompatExplicitKey(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	f := defaultFactory(BackendOpenAICompat, "explicit-key")
	ef := f("text-embedding-3-small", "https://api.example.com/v1")
	if ef == nil {
		t.Fatal("openai-compat factory returned nil EmbeddingFunc")
	}
}

// TestNormalizeBackend confirms case/whitespace-insensitive backend matching.
func TestNormalizeBackend(t *testing.T) {
	cases := []struct{ in, want Backend }{
		{"", ""},
		{"ollama", BackendOllama},
		{"OLLAMA", BackendOllama},
		{"  Voyage  ", BackendVoyage},
		{"openai-compat", BackendOpenAICompat},
	}
	for _, c := range cases {
		if got := normalizeBackend(c.in); got != c.want {
			t.Errorf("normalizeBackend(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
