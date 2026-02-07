package llamington

import (
	"bufio"
	"os"
	"strings"
)

// LoadEnvFile reads a .env file and sets environment variables.
// Lines starting with # and blank lines are skipped.
// Format: KEY=VALUE (quotes around values are stripped).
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
