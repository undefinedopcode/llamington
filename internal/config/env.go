// Package config provides configuration loading for ollama-acp.
package config

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// LoadEnvFile reads a .env file and sets environment variables.
// Lines starting with # and blank lines are skipped.
// Format: KEY=VALUE (quotes around values are stripped).
// If the file doesn't exist, no error is returned.
func LoadEnvFile(path string) error {
	path = expandPath(path)

	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // No .env file is fine
		}
		return err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}

		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)

		// Strip surrounding quotes
		if len(value) >= 2 {
			if (value[0] == '"' && value[len(value)-1] == '"') ||
				(value[0] == '\'' && value[len(value)-1] == '\'') {
				value = value[1 : len(value)-1]
			}
		}

		os.Setenv(key, value)
	}

	return scanner.Err()
}

// expandPath expands a path starting with ~/ to the user's home directory.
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

// ExpandPath is the exported version of expandPath. It expands a leading ~/
// into the user's home directory.
func ExpandPath(path string) string {
	return expandPath(path)
}
