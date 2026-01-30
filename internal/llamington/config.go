// Package llamington provides a TUI chat client for ollama-acp.
package llamington

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/aprilzxd/ollama-acp/internal/acp"
)

// Config holds llamington configuration.
type Config struct {
	// Model to use (e.g., "ollama:granite4:latest")
	Model string `json:"model"`

	// MCPServers to connect in each session
	MCPServers []acp.MCPServer `json:"mcpServers,omitempty"`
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
