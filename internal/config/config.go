// Package config provides configuration loading for ollama-acp.
package config

import (
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// RAGConfig holds RAG-specific configuration.
type RAGConfig struct {
	// Enabled controls whether RAG is active
	Enabled bool `yaml:"enabled"`

	// EmbeddingModel is the Ollama model to use for embeddings
	EmbeddingModel string `yaml:"embeddingModel"`

	// EmbeddingURL is the Ollama URL for embeddings (defaults to localhost)
	// This allows using local embeddings while chat uses a remote provider
	EmbeddingURL string `yaml:"embeddingUrl"`

	// MaxFragments is the maximum number of fragments to retrieve per query
	MaxFragments int `yaml:"maxFragments"`

	// MinSimilarity is the minimum similarity threshold for retrieved fragments
	MinSimilarity float32 `yaml:"minSimilarity"`

	// ChunkSize is the maximum fragment size in characters before splitting
	ChunkSize int `yaml:"chunkSize"`
}

// MemoryConfig holds configuration for the persistent agent memory store.
// Memory is a writable, cross-session store the model populates via tools
// (memory.remember/recall/update/forget), distinct from RAG's read-only
// knowledge fragments.
type MemoryConfig struct {
	// Enabled controls whether the memory store is active
	Enabled bool `yaml:"enabled"`

	// EmbeddingModel is the Ollama model to use for embeddings. Defaults to the
	// RAG embedding model when empty.
	EmbeddingModel string `yaml:"embeddingModel"`

	// EmbeddingURL is the Ollama URL for embeddings. Defaults to the RAG
	// embedding URL when empty.
	EmbeddingURL string `yaml:"embeddingUrl"`

	// AutoRecall, when true, automatically injects the top relevant memories
	// before each chat call (in addition to the explicit memory.recall tool).
	AutoRecall bool `yaml:"autoRecall"`

	// MaxResults is the default number of memories to retrieve per recall
	MaxResults int `yaml:"maxResults"`

	// MinSimilarity is the minimum similarity threshold for retrieved memories
	MinSimilarity float32 `yaml:"minSimilarity"`

	// HalfLifeDays is the recency-decay half-life for decaying memory kinds
	// (episodes). Facts, preferences, and decisions do not decay.
	HalfLifeDays float64 `yaml:"halfLifeDays"`

	// TaskHalfLifeDays is the faster decay half-life for task-type memories.
	TaskHalfLifeDays float64 `yaml:"taskHalfLifeDays"`

	// DedupSimilarity is the similarity above which memory.remember nudges the
	// caller to update an existing entry instead of creating a duplicate.
	DedupSimilarity float32 `yaml:"dedupSimilarity"`

	// MaxEntries is the soft cap on stored memories; oldest low-importance
	// entries are pruned beyond this.
	MaxEntries int `yaml:"maxEntries"`
}

// Config holds application configuration.
type Config struct {
	// Model to use (e.g., "ollama:llama3.1" or "openai:gpt-4")
	Model string `yaml:"model"`

	// ProviderURL is the base URL for the provider API (for OpenAI-compatible endpoints like LM Studio)
	ProviderURL string `yaml:"providerUrl"`

	// APIKey is the API key for the provider (for authenticated APIs like Mistral, OpenAI)
	APIKey string `yaml:"apiKey"`

	// ContextSize overrides the model's context window size (in tokens).
	// If 0, auto-detected from the provider or defaults to 32768.
	ContextSize int `yaml:"contextSize"`

	// ModelContextSizes provides per-model context size overrides (in tokens).
	// Keys are model names (e.g. "glm-5:cloud"), values are context sizes.
	// These take precedence over auto-detection but not the global ContextSize.
	ModelContextSizes map[string]int `yaml:"modelContextSizes"`

	// TranscriptDir is the directory for session transcripts
	TranscriptDir string `yaml:"transcriptDir"`

	// RAG holds retrieval-augmented generation settings
	RAG *RAGConfig `yaml:"rag"`

	// Memory holds persistent agent memory settings
	Memory *MemoryConfig `yaml:"memory"`
}

// DefaultConfig returns the default configuration.
func DefaultConfig() *Config {
	return &Config{
		Model:         "ollama:granite4:latest",
		TranscriptDir: "~/.ollama-acp/transcripts",
		RAG: &RAGConfig{
			Enabled:        true,
			EmbeddingModel: "nomic-embed-text",
			EmbeddingURL:   "http://localhost:11434/api", // chromem-go appends /embed
			MaxFragments:   3,
			MinSimilarity:  0.4,
			ChunkSize:      2000,
		},
		Memory: &MemoryConfig{
			Enabled:          true,
			AutoRecall:       false,
			MaxResults:       5,
			MinSimilarity:    0.35,
			HalfLifeDays:     14,
			TaskHalfLifeDays: 2,
			DedupSimilarity:  0.85,
			MaxEntries:       1000,
		},
	}
}

// Load loads configuration from a file.
// If the file doesn't exist, returns default configuration.
func Load(path string) (*Config, error) {
	// Expand ~ in path
	if len(path) >= 2 && path[:2] == "~/" {
		home, err := os.UserHomeDir()
		if err != nil {
			return DefaultConfig(), nil
		}
		path = filepath.Join(home, path[2:])
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return DefaultConfig(), nil
		}
		return nil, err
	}

	cfg := DefaultConfig()
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, err
	}

	// Apply RAG defaults if not specified in config
	if cfg.RAG == nil {
		cfg.RAG = DefaultConfig().RAG
	} else {
		// Fill in missing RAG fields with defaults
		defaults := DefaultConfig().RAG
		if cfg.RAG.EmbeddingModel == "" {
			cfg.RAG.EmbeddingModel = defaults.EmbeddingModel
		}
		if cfg.RAG.EmbeddingURL == "" {
			cfg.RAG.EmbeddingURL = defaults.EmbeddingURL
		}
		if cfg.RAG.MaxFragments == 0 {
			cfg.RAG.MaxFragments = defaults.MaxFragments
		}
		if cfg.RAG.MinSimilarity == 0 {
			cfg.RAG.MinSimilarity = defaults.MinSimilarity
		}
		if cfg.RAG.ChunkSize == 0 {
			cfg.RAG.ChunkSize = defaults.ChunkSize
		}
	}

	// Apply memory defaults if not specified in config
	if cfg.Memory == nil {
		cfg.Memory = DefaultConfig().Memory
	} else {
		memDefaults := DefaultConfig().Memory
		if memDefaults != nil {
			if cfg.Memory.MaxResults == 0 {
				cfg.Memory.MaxResults = memDefaults.MaxResults
			}
			if cfg.Memory.MinSimilarity == 0 {
				cfg.Memory.MinSimilarity = memDefaults.MinSimilarity
			}
			if cfg.Memory.HalfLifeDays == 0 {
				cfg.Memory.HalfLifeDays = memDefaults.HalfLifeDays
			}
			if cfg.Memory.TaskHalfLifeDays == 0 {
				cfg.Memory.TaskHalfLifeDays = memDefaults.TaskHalfLifeDays
			}
			if cfg.Memory.DedupSimilarity == 0 {
				cfg.Memory.DedupSimilarity = memDefaults.DedupSimilarity
			}
			if cfg.Memory.MaxEntries == 0 {
				cfg.Memory.MaxEntries = memDefaults.MaxEntries
			}
		}
	}

	// Resolve API key from environment if not set in config
	cfg.APIKey = ResolveAPIKey(cfg.Model, cfg.APIKey)

	return cfg, nil
}

// DefaultConfigPath returns the default configuration file path.
func DefaultConfigPath() string {
	return "~/.ollama-acp/config.yaml"
}

// APIKeyEnvVar is a provider-agnostic environment variable for the API key.
// The llamington TUI uses it to pass the key to the spawned server via the
// child's environment instead of argv, keeping it out of ps / /proc/*/cmdline.
const APIKeyEnvVar = "OLLAMA_ACP_API_KEY"

// ResolveAPIKey returns the API key for a model.
// If apiKey is provided, it is returned directly. Otherwise, falls back to
// environment variables based on model prefix:
//   - anthropic:* -> ANTHROPIC_API_KEY
//   - mistral:* -> MISTRAL_API_KEY
//   - openai:* -> OPENAI_API_KEY
//
// As a final, provider-agnostic fallback it reads OLLAMA_ACP_API_KEY, which the
// TUI spawn path uses to hand the key to the child process via its environment.
func ResolveAPIKey(model, apiKey string) string {
	if apiKey != "" {
		return apiKey
	}
	switch {
	case strings.HasPrefix(model, "anthropic:"):
		if v := os.Getenv("ANTHROPIC_API_KEY"); v != "" {
			return v
		}
	case strings.HasPrefix(model, "mistral:"):
		if v := os.Getenv("MISTRAL_API_KEY"); v != "" {
			return v
		}
	case strings.HasPrefix(model, "openai:"):
		if v := os.Getenv("OPENAI_API_KEY"); v != "" {
			return v
		}
	}
	return os.Getenv(APIKeyEnvVar)
}
