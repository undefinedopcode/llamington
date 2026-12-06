// Package llamington implements the TUI frontend and in-process client for
// the engine.
package llamington

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/undefinedopcode/ollama-acp/internal/config"
)

// The configuration types are owned by internal/config (the single config
// package). These aliases keep the TUI code reading naturally while the one
// source of truth lives in config.
type (
	Config              = config.Config
	ModelConfig         = config.ModelConfig
	RAGConfig           = config.RAGConfig
	AutoModeConfig      = config.AutoModeConfig
	TUIConfig           = config.TUIConfig
	MemoryConfig        = config.MemoryConfig
	BrowserConfig       = config.BrowserConfig
	VisionProxyConfig   = config.VisionProxyConfig
	ArtifactsConfig     = config.ArtifactsConfig
	CronConfig          = config.CronConfig
	WorkflowsConfig     = config.WorkflowsConfig
	NotificationsConfig = config.NotificationsConfig
)

// LoadConfig loads the unified configuration for the TUI, applying the legacy
// resolution/migration chain (see config.LoadTUI).
func LoadConfig(path string) (*Config, error) {
	return config.LoadTUI(path)
}

// DefaultConfig returns the default configuration.
func DefaultConfig() *Config {
	return config.DefaultConfig()
}

// FinalizedDefaults returns the configuration a user gets with no config file
// on disk — DefaultConfig after the load-time defaulting pass. It is the
// baseline the settings dialog compares against; see config.FinalizedDefaults.
func FinalizedDefaults() *Config {
	return config.FinalizedDefaults()
}

// DefaultConfigPath returns the canonical unified config file path.
func DefaultConfigPath() string {
	return config.TUIConfigPath()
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
