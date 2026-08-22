package config

import "testing"

// TestRAGToRAGRoundTrip verifies the single RAGConfig -> rag.Config mapping
// carries every field (EmbeddingURL included).
func TestRAGToRAGRoundTrip(t *testing.T) {
	src := &RAGConfig{
		Enabled:          true,
		EmbeddingModel:   "mxbai-embed-large",
		EmbeddingURL:     "http://remote:11434/api",
		EmbeddingBackend: "voyage",
		EmbeddingAPIKey:  "secret-key",
		MaxFragments:     5,
		MinSimilarity:    0.6,
		ChunkSize:        1500,
	}
	got := src.ToRAG()
	if got.Enabled != src.Enabled ||
		got.EmbeddingModel != src.EmbeddingModel ||
		got.EmbeddingURL != src.EmbeddingURL ||
		got.EmbeddingBackend != src.EmbeddingBackend ||
		got.EmbeddingAPIKey != src.EmbeddingAPIKey ||
		got.MaxFragments != src.MaxFragments ||
		got.MinSimilarity != src.MinSimilarity ||
		got.ChunkSize != src.ChunkSize {
		t.Errorf("ToRAG mismatch: got %+v from %+v", got, src)
	}
}

// TestRAGToSession verifies the wire SessionRAGConfig conversion drops
// EmbeddingURL (external-mode wire format is unchanged).
func TestRAGToSession(t *testing.T) {
	src := &RAGConfig{
		Enabled:        true,
		EmbeddingModel: "nomic-embed-text",
		EmbeddingURL:   "http://x/api",
		MaxFragments:   3,
		MinSimilarity:  0.4,
		ChunkSize:      2000,
	}
	got := src.ToSession()
	if got == nil {
		t.Fatal("ToSession returned nil for non-nil receiver")
	}
	if got.Enabled != true || got.EmbeddingModel != "nomic-embed-text" ||
		got.MaxFragments != 3 || got.MinSimilarity != 0.4 || got.ChunkSize != 2000 {
		t.Errorf("ToSession mismatch: %+v", got)
	}

	// nil receiver yields nil (used when RAG is unset).
	var nilCfg *RAGConfig
	if nilCfg.ToSession() != nil {
		t.Error("nil receiver should yield nil SessionRAGConfig")
	}
}

// TestMemoryToMemory verifies the memory conversion carries every field.
func TestMemoryToMemory(t *testing.T) {
	src := &MemoryConfig{
		Enabled:          true,
		EmbeddingModel:   "nomic",
		EmbeddingURL:     "http://m/api",
		EmbeddingBackend: "voyage",
		EmbeddingAPIKey:  "mem-key",
		AutoRecall:       true,
		MaxResults:       7,
		MinSimilarity:    0.3,
		HalfLifeDays:     10,
		TaskHalfLifeDays: 1,
		DedupSimilarity:  0.9,
		MaxEntries:       500,
	}
	got := src.ToMemory()
	if got.Enabled != src.Enabled || got.EmbeddingModel != src.EmbeddingModel ||
		got.EmbeddingURL != src.EmbeddingURL ||
		got.EmbeddingBackend != src.EmbeddingBackend ||
		got.EmbeddingAPIKey != src.EmbeddingAPIKey ||
		got.AutoRecall != src.AutoRecall ||
		got.MaxResults != src.MaxResults || got.MinSimilarity != src.MinSimilarity ||
		got.HalfLifeDays != src.HalfLifeDays || got.TaskHalfLifeDays != src.TaskHalfLifeDays ||
		got.DedupSimilarity != src.DedupSimilarity || got.MaxEntries != src.MaxEntries {
		t.Errorf("ToMemory mismatch: got %+v from %+v", got, src)
	}
}

// TestAutoModeToSession verifies auto-mode forwards even when disabled and
// returns nil only for a nil receiver.
func TestAutoModeToSession(t *testing.T) {
	var nilCfg *AutoModeConfig
	if nilCfg.ToSessionConfig() != nil {
		t.Error("nil receiver should yield nil SessionAutoModeConfig")
	}

	src := &AutoModeConfig{Enabled: false, AssessorModel: "ollama:guard", EnabledKinds: []string{"write", "edit"}}
	got := src.ToSessionConfig()
	if got == nil {
		t.Fatal("disabled but configured auto-mode should still forward")
	}
	if got.Enabled != false || got.AssessorModel != "ollama:guard" {
		t.Errorf("ToSessionConfig mismatch: %+v", got)
	}
	if len(got.EnabledKinds) != 2 || got.EnabledKinds[0] != "write" || got.EnabledKinds[1] != "edit" {
		t.Errorf("EnabledKinds not forwarded: %v", got.EnabledKinds)
	}
}
