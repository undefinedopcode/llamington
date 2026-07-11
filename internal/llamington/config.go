// Package llamington provides a TUI chat client for ollama-acp.
package llamington

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// ModelConfig defines a model with optional provider URL.
type ModelConfig struct {
	// Name is a short display name for selection (e.g., "granite", "llama3")
	Name string `json:"name"`

	// Model is the full model identifier (e.g., "ollama:granite4:latest")
	Model string `json:"model"`

	// ProviderURL is the base URL for this model's provider (optional)
	ProviderURL string `json:"providerUrl,omitempty"`

	// APIKey is the API key for this model's provider (optional)
	APIKey string `json:"apiKey,omitempty"`

	// ContextSize overrides the model's context window size (in tokens).
	// If 0, auto-detected from the provider (Ollama) or defaults to 32768.
	ContextSize int `json:"contextSize,omitempty"`
}

// ResolveAPIKey returns the API key to use for this model.
// If APIKey is set, it is returned directly. Otherwise, falls back to
// environment variables based on model prefix: MISTRAL_API_KEY for mistral:,
// OPENAI_API_KEY for openai:.
func (m ModelConfig) ResolveAPIKey() string {
	if m.APIKey != "" {
		return m.APIKey
	}
	switch {
	case strings.HasPrefix(m.Model, "mistral:"):
		return os.Getenv("MISTRAL_API_KEY")
	case strings.HasPrefix(m.Model, "openai:"):
		return os.Getenv("OPENAI_API_KEY")
	case strings.HasPrefix(m.Model, "anthropic:"):
		return os.Getenv("ANTHROPIC_API_KEY")
	default:
		return ""
	}
}

// RAGConfig holds RAG-specific configuration.
type RAGConfig struct {
	// Enabled controls whether RAG is active
	Enabled bool `json:"enabled"`

	// EmbeddingModel is the Ollama model to use for embeddings
	EmbeddingModel string `json:"embeddingModel,omitempty"`

	// MaxFragments is the maximum number of fragments to retrieve per query
	MaxFragments int `json:"maxFragments,omitempty"`

	// MinSimilarity is the minimum similarity threshold for retrieved fragments
	MinSimilarity float32 `json:"minSimilarity,omitempty"`

	// ChunkSize is the maximum fragment size in characters before splitting
	ChunkSize int `json:"chunkSize,omitempty"`

	// DynamicReasoning enables RAG lookups based on detected intent statements
	// in the model's streaming output (experimental)
	DynamicReasoning bool `json:"dynamicReasoning,omitempty"`
}

// Config holds llamington configuration.
type Config struct {
	// Models is an array of available models
	Models []ModelConfig `json:"models,omitempty"`

	// Model to use (e.g., "ollama:granite4:latest") - deprecated, use Models instead
	Model string `json:"model,omitempty"`

	// ProviderURL is the base URL for the provider API - deprecated, use Models instead
	ProviderURL string `json:"providerUrl,omitempty"`

	// MCPServers to connect in each session
	MCPServers []acp.MCPServer `json:"mcpServers,omitempty"`

	// AllowedBashPrefixes is a list of command prefixes that are auto-approved.
	// Example: ["git status", "git log", "git diff", "ls", "cat"]
	// Matching is conservative: prefixes match only at a token boundary, and a
	// command containing shell metacharacters (; | & > ` $() etc.) is never
	// auto-approved — it must be confirmed interactively. See internal/permcheck.
	AllowedBashPrefixes []string `json:"allowedBashPrefixes,omitempty"`

	// Theme is the UI color theme name
	Theme string `json:"theme,omitempty"`

	// RAG holds retrieval-augmented generation settings
	RAG *RAGConfig `json:"rag,omitempty"`

	// HiddenTools is a list of tool names to hide from the LLM
	// Example: ["edit"] to disable the edit tool
	HiddenTools []string `json:"hiddenTools,omitempty"`

	// MaxTurns is the maximum number of agent turns per prompt (default: 300)
	MaxTurns int `json:"maxTurns,omitempty"`

	// AutoMode configures the LLM risk-assessment auto-approval mode. When
	// enabled, bash commands that aren't auto-approved by allowedBashPrefixes
	// are classified by an LLM risk assessor: safe commands run automatically,
	// unsafe ones are blocked with a reason, and uncertain ones still prompt.
	// See internal/riskcheck.
	AutoMode *AutoModeConfig `json:"autoMode,omitempty"`

	// selectedIndex tracks the currently active model (runtime only, not persisted)
	selectedIndex int

	// configPath stores where this config was loaded from (for saving)
	configPath string
}

// AutoModeConfig holds client-side auto-mode settings, forwarded to the server
// on session creation.
type AutoModeConfig struct {
	Enabled                  bool     `json:"enabled"`
	AssessorModel            string   `json:"assessorModel,omitempty"`
	AssessorProviderURL      string   `json:"assessorProviderUrl,omitempty"`
	AssessorAPIKey           string   `json:"assessorApiKey,omitempty"`
	TimeoutMs                int      `json:"timeoutMs,omitempty"`
	AllowConfidenceThreshold float64  `json:"allowConfidenceThreshold,omitempty"`
	DenyPatterns             []string `json:"denyPatterns,omitempty"`
}

// ToSessionConfig converts the client config to the ACP session config. It
// forwards the config (with Enabled reflecting c.Enabled) even when auto mode
// is disabled, so the /auto slash command can enable it at runtime without a
// model argument — the assessorModel and other settings are already present.
// Returns nil only when no autoMode block was configured at all.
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

// ActiveModel returns the currently selected model config.
// Falls back to legacy Model/ProviderURL fields if Models array is empty.
func (c *Config) ActiveModel() ModelConfig {
	if len(c.Models) > 0 {
		if c.selectedIndex >= 0 && c.selectedIndex < len(c.Models) {
			return c.Models[c.selectedIndex]
		}
		return c.Models[0]
	}
	// Fallback to legacy fields
	name := c.Model
	if idx := lastIndex(name, ':'); idx > 0 {
		name = name[idx+1:] // Use last part as short name
	}
	return ModelConfig{
		Name:        name,
		Model:       c.Model,
		ProviderURL: c.ProviderURL,
	}
}

// SetActiveModel sets the active model by index.
func (c *Config) SetActiveModel(index int) {
	if index >= 0 && index < len(c.Models) {
		c.selectedIndex = index
	}
}

// SelectedIndex returns the currently selected model index.
func (c *Config) SelectedIndex() int {
	return c.selectedIndex
}

func lastIndex(s string, c byte) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == c {
			return i
		}
	}
	return -1
}

// DefaultConfig returns the default configuration.
func DefaultConfig() *Config {
	return &Config{
		Model: "ollama:granite4:latest",
		RAG: &RAGConfig{
			Enabled:        true,
			EmbeddingModel: "nomic-embed-text",
			MaxFragments:   3,
			MinSimilarity:  0.4,
			ChunkSize:      2000,
		},
	}
}

// LoadConfig loads configuration from a file.
// If the file doesn't exist, returns default configuration.
func LoadConfig(path string) (*Config, error) {
	path = expandPath(path)

	cfg := DefaultConfig()
	cfg.configPath = path

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return nil, err
	}

	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, err
	}

	// Migrate legacy single model to Models array if needed
	if len(cfg.Models) == 0 && cfg.Model != "" {
		name := cfg.Model
		if idx := lastIndex(name, ':'); idx > 0 {
			name = name[idx+1:] // Use last part as short name
		}
		cfg.Models = []ModelConfig{{
			Name:        name,
			Model:       cfg.Model,
			ProviderURL: cfg.ProviderURL,
		}}
	}

	return cfg, nil
}

// Save persists the configuration to its original file.
func (c *Config) Save() error {
	if c.configPath == "" {
		c.configPath = expandPath(DefaultConfigPath())
	}

	// Ensure directory exists
	dir := filepath.Dir(c.configPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(c.configPath, data, 0644)
}

// SetTheme sets the theme and saves the config.
func (c *Config) SetTheme(theme string) error {
	c.Theme = theme
	return c.Save()
}

// DefaultConfigPath returns the default configuration file path.
func DefaultConfigPath() string {
	return "~/.llamington/settings.json"
}

// expandPath expands ~ to the user's home directory.
func expandPath(path string) string {
	if len(path) >= 2 && path[:2] == "~/" {
		home, err := os.UserHomeDir()
		if err != nil {
			return path
		}
		return filepath.Join(home, path[2:])
	}
	return path
}

// History manages persistent input history.
type History struct {
	entries []string
	index   int    // Current position (-1 = new input)
	saved   string // Saved current input when navigating
	maxSize int
	path    string
}

// NewHistory creates a new history manager.
func NewHistory(maxSize int) *History {
	return &History{
		entries: []string{},
		index:   -1,
		maxSize: maxSize,
		path:    expandPath("~/.llamington/history"),
	}
}

// Load reads history from disk.
func (h *History) Load() error {
	data, err := os.ReadFile(h.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	lines := strings.Split(string(data), "\n")
	h.entries = make([]string, 0, len(lines))
	for _, line := range lines {
		if line != "" {
			h.entries = append(h.entries, line)
		}
	}

	// Trim to max size (keep most recent)
	if len(h.entries) > h.maxSize {
		h.entries = h.entries[len(h.entries)-h.maxSize:]
	}

	return nil
}

// Save writes history to disk.
func (h *History) Save() error {
	dir := filepath.Dir(h.path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	data := strings.Join(h.entries, "\n")
	if len(h.entries) > 0 {
		data += "\n"
	}
	return os.WriteFile(h.path, []byte(data), 0644)
}

// Add adds an entry to history (deduplicates consecutive entries).
func (h *History) Add(entry string) {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return
	}

	// Don't add if same as last entry
	if len(h.entries) > 0 && h.entries[len(h.entries)-1] == entry {
		h.Reset()
		return
	}

	h.entries = append(h.entries, entry)

	// Trim to max size
	if len(h.entries) > h.maxSize {
		h.entries = h.entries[1:]
	}

	h.Reset()
	h.Save() // Save after each addition
}

// Reset resets navigation state.
func (h *History) Reset() {
	h.index = -1
	h.saved = ""
}

// Up moves up in history (older entries). Returns new input text.
// currentInput is saved on first navigation.
func (h *History) Up(currentInput string) (string, bool) {
	if len(h.entries) == 0 {
		return currentInput, false
	}

	if h.index == -1 {
		// First navigation - save current input
		h.saved = currentInput
		h.index = len(h.entries) - 1
	} else if h.index > 0 {
		h.index--
	} else {
		// Already at oldest
		return h.entries[0], false
	}

	return h.entries[h.index], true
}

// Down moves down in history (newer entries). Returns new input text.
func (h *History) Down(currentInput string) (string, bool) {
	if h.index == -1 {
		// Not navigating
		return currentInput, false
	}

	if h.index < len(h.entries)-1 {
		h.index++
		return h.entries[h.index], true
	}

	// At end - restore saved input
	h.index = -1
	return h.saved, true
}
