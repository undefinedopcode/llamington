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

// SplitOversizedFragments splits any fragment whose content exceeds maxChars
// into smaller sub-fragments. It splits on paragraph boundaries first, then
// on line boundaries if a single paragraph is too large.
func SplitOversizedFragments(fragments []Fragment, maxChars int) []Fragment {
	if maxChars <= 0 {
		return fragments
	}
	var result []Fragment
	for _, f := range fragments {
		if len(f.Content) <= maxChars {
			result = append(result, f)
			continue
		}
		chunks := splitContent(f.Content, maxChars)
		for i, chunk := range chunks {
			result = append(result, Fragment{
				ID:      fmt.Sprintf("%s-chunk%d", f.ID, i),
				Content: chunk,
				Source:  f.Source,
				Section: f.Section,
			})
		}
	}
	return result
}

// splitContent breaks text into chunks of at most maxChars.
// It tries to split on paragraph boundaries (double newline), then on
// single newlines, and finally does a hard cut as a last resort.
func splitContent(text string, maxChars int) []string {
	if len(text) <= maxChars {
		return []string{text}
	}

	var chunks []string

	// First pass: split into paragraphs
	paragraphs := strings.Split(text, "\n\n")
	var current strings.Builder

	for _, para := range paragraphs {
		para = strings.TrimSpace(para)
		if para == "" {
			continue
		}

		// If a single paragraph is too large, split it on line boundaries
		if len(para) > maxChars {
			// Flush current buffer first
			if current.Len() > 0 {
				chunks = append(chunks, strings.TrimSpace(current.String()))
				current.Reset()
			}
			chunks = append(chunks, splitByLines(para, maxChars)...)
			continue
		}

		// Check if adding this paragraph would exceed the limit
		needed := len(para)
		if current.Len() > 0 {
			needed += 2 // for "\n\n" separator
		}
		if current.Len()+needed > maxChars {
			chunks = append(chunks, strings.TrimSpace(current.String()))
			current.Reset()
		}

		if current.Len() > 0 {
			current.WriteString("\n\n")
		}
		current.WriteString(para)
	}

	if current.Len() > 0 {
		chunks = append(chunks, strings.TrimSpace(current.String()))
	}

	return chunks
}

// splitByLines splits text on line boundaries to stay under maxChars.
func splitByLines(text string, maxChars int) []string {
	lines := strings.Split(text, "\n")
	var chunks []string
	var current strings.Builder

	for _, line := range lines {
		needed := len(line)
		if current.Len() > 0 {
			needed++ // for "\n" separator
		}
		if current.Len()+needed > maxChars && current.Len() > 0 {
			chunks = append(chunks, strings.TrimSpace(current.String()))
			current.Reset()
		}
		if current.Len() > 0 {
			current.WriteString("\n")
		}
		current.WriteString(line)
	}

	if current.Len() > 0 {
		chunks = append(chunks, strings.TrimSpace(current.String()))
	}

	return chunks
}

// LoadTextFile reads a plain text file as a single fragment.
// The filename (without extension) is used as the section name.
func LoadTextFile(path string) ([]Fragment, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	content := strings.TrimSpace(string(data))
	if content == "" {
		return nil, nil
	}
	name := filepath.Base(path)
	section := strings.TrimSuffix(name, filepath.Ext(name))
	return []Fragment{{
		ID:      fmt.Sprintf("%s-0", name),
		Content: content,
		Source:  path,
		Section: section,
	}}, nil
}

// LoadDocDir loads all supported files (.md, .txt) from a directory into fragments.
func LoadDocDir(dir string) ([]Fragment, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var all []Fragment
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		var fragments []Fragment
		var err error
		switch ext {
		case ".md":
			fragments, err = LoadMarkdownFile(path)
		case ".txt":
			fragments, err = LoadTextFile(path)
		default:
			continue
		}
		if err != nil {
			continue // skip unreadable files
		}
		all = append(all, fragments...)
	}
	return all, nil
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
