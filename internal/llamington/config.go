// Package llamington provides a TUI chat client for ollama-acp.
package llamington

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/aprilzxd/ollama-acp/internal/acp"
)

// ModelConfig defines a model with optional provider URL.
type ModelConfig struct {
	// Name is a short display name for selection (e.g., "granite", "llama3")
	Name string `json:"name"`

	// Model is the full model identifier (e.g., "ollama:granite4:latest")
	Model string `json:"model"`

	// ProviderURL is the base URL for this model's provider (optional)
	ProviderURL string `json:"providerUrl,omitempty"`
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

	// AllowedBashPrefixes is a list of command prefixes that are auto-approved
	// Example: ["git status", "git log", "git diff", "ls", "cat"]
	AllowedBashPrefixes []string `json:"allowedBashPrefixes,omitempty"`

	// selectedIndex tracks the currently active model (runtime only, not persisted)
	selectedIndex int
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

// IsBashCommandAllowed checks if a bash command matches an allowed prefix.
func (c *Config) IsBashCommandAllowed(command string) bool {
	command = strings.TrimSpace(command)
	for _, prefix := range c.AllowedBashPrefixes {
		if strings.HasPrefix(command, prefix) {
			return true
		}
	}
	return false
}

// DefaultConfig returns the default configuration.
func DefaultConfig() *Config {
	return &Config{
		Model: "ollama:granite4:latest",
	}
}

// LoadConfig loads configuration from a file.
// If the file doesn't exist, returns default configuration.
func LoadConfig(path string) (*Config, error) {
	path = expandPath(path)

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return DefaultConfig(), nil
		}
		return nil, err
	}

	cfg := DefaultConfig()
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
