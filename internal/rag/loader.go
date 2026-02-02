package rag

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// LoadMarkdownFile parses a LLAMINGTON.md file into fragments.
// Fragments are delimited by ## headers. The # top-level heading is skipped.
func LoadMarkdownFile(path string) ([]Fragment, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var fragments []Fragment
	var currentSection string
	var currentContent strings.Builder
	fragmentIndex := 0

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()

		// Check for ## header (fragment delimiter)
		if strings.HasPrefix(line, "## ") {
			// Save previous fragment if we have content
			if currentSection != "" && currentContent.Len() > 0 {
				content := strings.TrimSpace(currentContent.String())
				if content != "" {
					fragments = append(fragments, Fragment{
						ID:      fmt.Sprintf("%s-%d", filepath.Base(path), fragmentIndex),
						Content: content,
						Source:  path,
						Section: currentSection,
					})
					fragmentIndex++
				}
			}

			// Start new fragment
			currentSection = strings.TrimPrefix(line, "## ")
			currentContent.Reset()
			continue
		}

		// Skip # top-level heading (title only, not embedded)
		if strings.HasPrefix(line, "# ") && !strings.HasPrefix(line, "## ") {
			continue
		}

		// Accumulate content for current section
		if currentSection != "" {
			if currentContent.Len() > 0 {
				currentContent.WriteString("\n")
			}
			currentContent.WriteString(line)
		}
	}

	// Don't forget the last fragment
	if currentSection != "" && currentContent.Len() > 0 {
		content := strings.TrimSpace(currentContent.String())
		if content != "" {
			fragments = append(fragments, Fragment{
				ID:      fmt.Sprintf("%s-%d", filepath.Base(path), fragmentIndex),
				Content: content,
				Source:  path,
				Section: currentSection,
			})
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return fragments, nil
}

// ParseMarkdownString parses markdown content directly (for built-in defaults).
func ParseMarkdownString(content, source string) []Fragment {
	var fragments []Fragment
	var currentSection string
	var currentContent strings.Builder
	fragmentIndex := 0

	lines := strings.Split(content, "\n")
	for _, line := range lines {
		// Check for ## header
		if strings.HasPrefix(line, "## ") {
			// Save previous fragment
			if currentSection != "" && currentContent.Len() > 0 {
				text := strings.TrimSpace(currentContent.String())
				if text != "" {
					fragments = append(fragments, Fragment{
						ID:      fmt.Sprintf("%s-%d", source, fragmentIndex),
						Content: text,
						Source:  source,
						Section: currentSection,
					})
					fragmentIndex++
				}
			}

			currentSection = strings.TrimPrefix(line, "## ")
			currentContent.Reset()
			continue
		}

		// Skip # heading
		if strings.HasPrefix(line, "# ") && !strings.HasPrefix(line, "## ") {
			continue
		}

		if currentSection != "" {
			if currentContent.Len() > 0 {
				currentContent.WriteString("\n")
			}
			currentContent.WriteString(line)
		}
	}

	// Last fragment
	if currentSection != "" && currentContent.Len() > 0 {
		text := strings.TrimSpace(currentContent.String())
		if text != "" {
			fragments = append(fragments, Fragment{
				ID:      fmt.Sprintf("%s-%d", source, fragmentIndex),
				Content: text,
				Source:  source,
				Section: currentSection,
			})
		}
	}

	return fragments
}
