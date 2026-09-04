package memory

import (
	"bytes"
	"context"
	"net/http"
	"testing"
	"time"
)

// probeEmbedding checks that the Ollama embedding endpoint is actually able
// to serve nomic-embed-text. Opening a collection succeeds without embedding
// anything, so Enabled() alone cannot detect a down or unhealthy Ollama —
// the failure would otherwise surface as a Fatalf at the first Remember.
func probeEmbedding(t *testing.T) {
	t.Helper()
	client := &http.Client{Timeout: 3 * time.Second}
	body := bytes.NewBufferString(`{"model":"nomic-embed-text","input":"probe"}`)
	resp, err := client.Post("http://localhost:11434/api/embed", "application/json", body)
	if err != nil {
		t.Skipf("skipping smoke test: Ollama unreachable: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Skipf("skipping smoke test: Ollama embedding endpoint unhealthy (HTTP %d)", resp.StatusCode)
	}
}

// smokeTestManager builds and opens a memory.Manager backed by a real Ollama
// embedding endpoint (nomic-embed-text). Skips when Ollama isn't reachable.
// Returns the manager and the on-disk directory backing it.
func smokeTestManager(t *testing.T) (*Manager, string) {
	t.Helper()
	probeEmbedding(t)
	dir := t.TempDir()
	cfg := DefaultConfig()
	cfg.EmbeddingURL = "http://localhost:11434/api"
	cfg.EmbeddingModel = "nomic-embed-text"
	cfg.MinSimilarity = 0.15 // generous for a tiny smoke test
	m := NewManager(cfg)
	if err := m.Open(context.Background(), dir); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !m.Enabled() {
		t.Skip("memory not functional (Ollama / nomic-embed-text unavailable)")
	}
	// Drain the background decay goroutine before TempDir cleanup.
	t.Cleanup(func() { _ = m.Close() })
	return m, dir
}

// TestSmokeRememberRecall exercises the full Remember→Recall loop against a
// real Ollama embedding endpoint. It remembers a few facts and confirms a
// semantically related query surfaces the right one.
func TestSmokeRememberRecall(t *testing.T) {
	m, _ := smokeTestManager(t)

	entries := []RememberArgs{
		{Kind: KindFact, Content: "The project uses chromem-go for both RAG and persistent memory.", Importance: 0.8, Tags: []string{"architecture"}, Origin: "smoke"},
		{Kind: KindDecision, Content: "We chose chromem-go over SQLite to avoid adding a new dependency.", Importance: 0.7, Origin: "smoke"},
		{Kind: KindPreference, Content: "The user prefers tabs over spaces.", Importance: 0.5, Origin: "smoke"},
	}
	for _, a := range entries {
		if _, created, err := m.Remember(context.Background(), a); err != nil {
			t.Fatalf("Remember: %v", err)
		} else if !created {
			t.Fatalf("Remember returned created=false on first write; unexpected")
		}
	}

	hits := m.Recall(context.Background(), "what embedding library does this project use", 3)
	if len(hits) == 0 {
		t.Fatal("expected at least one recall hit, got none")
	}
	// The chromem-go fact should rank highest of the semantic matches.
	want := "chromem-go"
	if !contains(hits[0].Content, want) && !contains(hits[0].Content, "embedding") {
		t.Fatalf("top hit doesn't mention chromem-go/embeddings: %q", hits[0].Content)
	}
	t.Logf("top hit: [%.3f] %s: %s", hits[0].Similarity, hits[0].Kind, hits[0].Content)
}

// TestSmokeDedupNudge verifies that Remembering a near-duplicate returns the
// existing entry with created=false rather than creating a second entry.
func TestSmokeDedupNudge(t *testing.T) {
	m, _ := smokeTestManager(t)
	orig := "The project uses chromem-go for persistent memory and RAG."
	if _, created, err := m.Remember(context.Background(), RememberArgs{Kind: KindFact, Content: orig, Importance: 0.8}); err != nil {
		t.Fatalf("first Remember: %v", err)
	} else if !created {
		t.Fatal("first Remember unexpectedly reported created=false")
	}

	dup := "The project uses chromem-go for RAG and persistent memory."
	e, created, err := m.Remember(context.Background(), RememberArgs{Kind: KindFact, Content: dup, Importance: 0.8})
	if err != nil {
		t.Fatalf("dup Remember: %v", err)
	}
	if created {
		t.Fatalf("expected dedup nudge (created=false), got a brand-new entry: id=%s", e.ID)
	}
	t.Logf("dedup nudge OK: returned existing id=%s", e.ID)
}

// TestSmokePersistence closes and reopens the manager against the same on-disk
// dir and confirms entries survive.
func TestSmokePersistence(t *testing.T) {
	m, dir := smokeTestManager(t)
	if _, _, err := m.Remember(context.Background(), RememberArgs{Kind: KindFact, Content: "persisted fact about the CI running on GitHub Actions.", Importance: 0.7}); err != nil {
		t.Fatalf("Remember: %v", err)
	}

	cfg := DefaultConfig()
	cfg.EmbeddingURL = "http://localhost:11434/api"
	cfg.EmbeddingModel = "nomic-embed-text"
	cfg.MinSimilarity = 0.15
	m2 := NewManager(cfg)
	if err := m2.Open(context.Background(), dir); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if !m2.Enabled() {
		t.Skip("memory not functional on reopen")
	}
	got := m2.List()
	if len(got) == 0 {
		t.Fatal("no entries survived reopen — persistence broken")
	}
	t.Logf("persisted %d entry/ies across reopen", len(got))
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
