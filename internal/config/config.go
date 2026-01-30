// Package config provides configuration loading for ollama-acp.
package config

import (
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Config holds application configuration.
type Config struct {
	// Model to use (e.g., "ollama:llama3.1" or "openai:gpt-4")
	Model string `yaml:"model"`

	// ProviderURL is the base URL for the provider API (for OpenAI-compatible endpoints like LM Studio)
	ProviderURL string `yaml:"providerUrl"`

	// TranscriptDir is the directory for session transcripts
	TranscriptDir string `yaml:"transcriptDir"`
}

// DefaultConfig returns the default configuration.
func DefaultConfig() *Config {
	return &Config{
		Model:         "ollama:granite4:latest",
		TranscriptDir: "~/.ollama-acp/transcripts",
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

	return cfg, nil
}

// DefaultConfigPath returns the default configuration file path.
func DefaultConfigPath() string {
	return "~/.ollama-acp/config.yaml"
}
