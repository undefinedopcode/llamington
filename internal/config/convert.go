package config

import (
	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/memory"
	"github.com/undefinedopcode/ollama-acp/internal/rag"
)

// ToRAG converts the unified RAG settings into the internal rag.Config used to
// construct a rag.Manager. This is the single place the two structs are mapped.
// The client-only DynamicReasoning flag has no rag.Config counterpart.
func (c *RAGConfig) ToRAG() rag.Config {
	if c == nil {
		return rag.Config{}
	}
	return rag.Config{
		Enabled:          c.Enabled,
		EmbeddingModel:   c.EmbeddingModel,
		EmbeddingURL:     c.EmbeddingURL,
		MaxFragments:     c.MaxFragments,
		MinSimilarity:    c.MinSimilarity,
		ChunkSize:        c.ChunkSize,
		CacheDir:         c.CacheDir,
		EmbedConcurrency: c.EmbedConcurrency,
	}
}

// ToSession converts the unified RAG settings into the wire SessionRAGConfig
// forwarded to the server on session/new. Returns nil for a nil receiver. The
// wire format intentionally omits EmbeddingURL and DynamicReasoning.
func (c *RAGConfig) ToSession() *acp.SessionRAGConfig {
	if c == nil {
		return nil
	}
	return &acp.SessionRAGConfig{
		Enabled:        c.Enabled,
		EmbeddingModel: c.EmbeddingModel,
		MaxFragments:   c.MaxFragments,
		MinSimilarity:  c.MinSimilarity,
		ChunkSize:      c.ChunkSize,
	}
}

// ToMemory converts the unified memory settings into the internal memory.Config.
func (c *MemoryConfig) ToMemory() memory.Config {
	if c == nil {
		return memory.Config{}
	}
	return memory.Config{
		Enabled:          c.Enabled,
		EmbeddingModel:   c.EmbeddingModel,
		EmbeddingURL:     c.EmbeddingURL,
		AutoRecall:       c.AutoRecall,
		MaxResults:       c.MaxResults,
		MinSimilarity:    c.MinSimilarity,
		HalfLifeDays:     c.HalfLifeDays,
		TaskHalfLifeDays: c.TaskHalfLifeDays,
		DedupSimilarity:  c.DedupSimilarity,
		MaxEntries:       c.MaxEntries,
	}
}

// ToSessionConfig converts the auto-mode settings into the wire
// SessionAutoModeConfig. It forwards the config (with Enabled reflecting
// c.Enabled) even when auto mode is disabled, so the /auto slash command can
// enable it at runtime without re-supplying the assessor settings. Returns nil
// only when no autoMode block was configured at all.
func (c *AutoModeConfig) ToSessionConfig() *acp.SessionAutoModeConfig {
	if c == nil {
		return nil
	}
	return &acp.SessionAutoModeConfig{
		Enabled:                  c.Enabled,
		AssessorModel:            c.AssessorModel,
		AssessorProviderURL:      c.AssessorProviderURL,
		AssessorAPIKey:           c.AssessorAPIKey,
		TimeoutMs:                c.TimeoutMs,
		AllowConfidenceThreshold: c.AllowConfidenceThreshold,
		DenyPatterns:             c.DenyPatterns,
	}
}
