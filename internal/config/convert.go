package config

import (
	"os"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/artifacts"
	"github.com/undefinedopcode/ollama-acp/internal/browser"
	"github.com/undefinedopcode/ollama-acp/internal/cron"
	"github.com/undefinedopcode/ollama-acp/internal/memory"
	"github.com/undefinedopcode/ollama-acp/internal/rag"
	"github.com/undefinedopcode/ollama-acp/internal/workflows"
)

// ToRAG converts the unified RAG settings into the internal rag.Config used to
// construct a rag.Manager. This is the single place the two structs are mapped.
func (c *RAGConfig) ToRAG() rag.Config {
	if c == nil {
		return rag.Config{}
	}
	return rag.Config{
		Enabled:          c.Enabled,
		EmbeddingModel:   c.EmbeddingModel,
		EmbeddingURL:     c.EmbeddingURL,
		EmbeddingBackend: c.EmbeddingBackend,
		EmbeddingAPIKey:  c.EmbeddingAPIKey,
		MaxFragments:     c.MaxFragments,
		MinSimilarity:    c.MinSimilarity,
		ChunkSize:        c.ChunkSize,
		CacheDir:         c.CacheDir,
		EmbedConcurrency: c.EmbedConcurrency,
	}
}

// ToSession converts the unified RAG settings into the wire SessionRAGConfig
// forwarded to the server on session/new. Returns nil for a nil receiver. The
// embedding backend, URL, and API key are forwarded too: the server derives
// memory's embedding config from the effective RAG config, so omitting them
// would revert a cloud engine (voyage, openai-compat) to Ollama defaults on
// every session rebuild (e.g. after a /model switch).
func (c *RAGConfig) ToSession() *acp.SessionRAGConfig {
	if c == nil {
		return nil
	}
	return &acp.SessionRAGConfig{
		Enabled:          c.Enabled,
		EmbeddingModel:   c.EmbeddingModel,
		MaxFragments:     c.MaxFragments,
		MinSimilarity:    c.MinSimilarity,
		ChunkSize:        c.ChunkSize,
		EmbeddingBackend: c.EmbeddingBackend,
		EmbeddingURL:     c.EmbeddingURL,
		EmbeddingAPIKey:  c.EmbeddingAPIKey,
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
		EmbeddingBackend: c.EmbeddingBackend,
		EmbeddingAPIKey:  c.EmbeddingAPIKey,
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
		EnabledKinds:             c.EnabledKinds,
	}
}

// ToArtifacts converts the unified artifacts settings into the internal
// artifacts.Config. Returns the zero config for a nil receiver.
func (c *ArtifactsConfig) ToArtifacts() artifacts.Config {
	if c == nil {
		return artifacts.Config{}
	}
	return artifacts.Config{
		Enabled:   c.Enabled,
		Dir:       c.Dir,
		MaxSizeKB: c.MaxSizeKB,
	}
}

// ToCron converts the unified cron settings into the internal cron.Config.
// Returns the zero config for a nil receiver.
func (c *CronConfig) ToCron() cron.Config {
	if c == nil {
		return cron.Config{}
	}
	return cron.Config{
		Enabled:          c.Enabled,
		Dir:              c.Dir,
		MaxSchedules:     c.MaxSchedules,
		MaxQueueDepth:    c.MaxQueueDepth,
		AllowInterrupt:   c.AllowInterrupt,
		CatchUpOnRestart: c.CatchUpOnRestart,
	}
}

// ToWorkflows converts the unified workflows settings into the internal
// workflows.Config. Returns the zero config for a nil receiver.
func (c *WorkflowsConfig) ToWorkflows() workflows.Config {
	if c == nil {
		return workflows.Config{}
	}
	return workflows.Config{
		Enabled:       c.Enabled,
		Dir:           c.Dir,
		MaxConcurrent: c.MaxConcurrent,
	}
}

// ToBrowser converts the unified browser settings into the internal
// browser.Config. Returns the zero config for a nil receiver.
func (c *BrowserConfig) ToBrowser() browser.Config {
	if c == nil {
		return browser.Config{}
	}
	return browser.Config{
		Enabled:           c.Enabled,
		ChromePath:        c.ChromePath,
		Headless:          c.Headless,
		UserDataDir:       c.UserDataDir,
		ViewportWidth:     c.ViewportWidth,
		ViewportHeight:    c.ViewportHeight,
		NavTimeoutMs:      c.NavTimeoutMs,
		EvaluateTimeoutMs: c.EvaluateTimeoutMs,
		ScreenshotDir:     c.ScreenshotDir,
		// BROWSER_HEADED=1 forces headed mode regardless of config.
		Headed: c.Headed || os.Getenv("BROWSER_HEADED") != "",
	}
}

// ToSessionConfig converts the vision-proxy settings into the wire
// SessionVisionProxyConfig. It forwards the config (with Enabled reflecting
// c.Enabled) even when the proxy is disabled, so the /vision slash command can
// enable it at runtime without re-supplying the captioner settings. Returns nil
// only when no visionProxy block was configured at all.
func (c *VisionProxyConfig) ToSessionConfig() *acp.SessionVisionProxyConfig {
	if c == nil {
		return nil
	}
	return &acp.SessionVisionProxyConfig{
		Enabled:            c.Enabled,
		CaptionModel:       c.CaptionModel,
		CaptionProviderURL: c.CaptionProviderURL,
		CaptionAPIKey:      c.CaptionAPIKey,
		Prompt:             c.Prompt,
		MaxImages:          c.MaxImages,
		AlwaysProxy:        c.AlwaysProxy,
	}
}
