package rag

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// LoadMarkdownFile parses a markdown file into fragments.
// Fragments are delimited by ## and ### headers, so generated references that
// use one ### per entry split into self-contained per-entry fragments. A ###
// under a ## is labeled "H2 › H3". The # top-level heading is skipped.
// YAML frontmatter (a leading --- ... --- block) is stripped.
//
// When the file has no ##/### sections at all, the remaining body is returned
// as one fragment so the file is still ingested. SplitOversizedFragments then
// chunks it to the embedding budget.
func LoadMarkdownFile(path string) ([]Fragment, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseMarkdown(string(data), path, filepath.Base(path)), nil
}

// chunkOverlap is the approximate number of characters carried forward from the
// end of each chunk into the start of the next, so split chunks retain some
// surrounding context. Kept modest to preserve the chunk-size budget.
const chunkOverlap = 200

// SplitOversizedFragments splits any fragment whose content exceeds the
// available budget into smaller sub-fragments. maxChars is the total budget for
// the embedded text; because indexing prepends the section heading (see RAG-2),
// the per-chunk content budget is maxChars minus the heading overhead, so that
// heading + overlap + content stays within maxChars. Adjacent chunks share a
// modest overlap to preserve context across boundaries.
func SplitOversizedFragments(fragments []Fragment, maxChars int) []Fragment {
	if maxChars <= 0 {
		return fragments
	}
	var result []Fragment
	for _, f := range fragments {
		// Reserve room for the section heading that indexing will prepend.
		budget := maxChars - headingOverhead(f.Section)
		if budget < 1 {
			budget = maxChars // heading alone exceeds budget; degrade gracefully
		}
		if len(f.Content) <= budget {
			result = append(result, f)
			continue
		}

		// Leave room for the overlap prefix so overlap + content stays <= budget.
		overlap := chunkOverlap
		if overlap > budget/2 {
			overlap = budget / 2
		}
		coreBudget := budget - overlap
		if coreBudget < 1 {
			coreBudget = budget
			overlap = 0
		}

		chunks := splitContent(f.Content, coreBudget)
		chunks = addOverlap(chunks, overlap, budget)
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

// addOverlap prepends a trailing slice of each chunk onto the following chunk so
// adjacent chunks share context. The carried-forward text is capped so that the
// resulting chunk never exceeds budget characters.
func addOverlap(chunks []string, overlap, budget int) []string {
	if overlap <= 0 || len(chunks) <= 1 {
		return chunks
	}
	out := make([]string, len(chunks))
	out[0] = chunks[0]
	for i := 1; i < len(chunks); i++ {
		core := chunks[i]
		// Room left for overlap after the core and the "\n" separator.
		room := budget - len(core) - 1
		if room <= 0 {
			out[i] = core
			continue
		}
		take := overlap
		if take > room {
			take = room
		}
		tail := chunks[i-1]
		if len(tail) > take {
			tail = tail[len(tail)-take:]
			// Prefer starting the overlap at a word/line boundary.
			if idx := strings.IndexAny(tail, " \n"); idx >= 0 && idx+1 < len(tail) {
				tail = tail[idx+1:]
			}
		}
		out[i] = tail + "\n" + core
	}
	return out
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
	return parseMarkdown(content, source, source)
}

// parseMarkdown is the shared implementation for LoadMarkdownFile and
// ParseMarkdownString. source is stored on each fragment; idBase is used to
// build fragment IDs (filename for files, the caller-supplied label otherwise).
func parseMarkdown(content, source, idBase string) []Fragment {
	content = stripFrontmatter(content)

	var fragments []Fragment
	var currentH2 string // enclosing ## heading, labels nested ### sections
	var currentSection string
	var currentContent strings.Builder
	fragmentIndex := 0
	var preamble strings.Builder

	flush := func() {
		if currentSection == "" || currentContent.Len() == 0 {
			return
		}
		text := strings.TrimSpace(currentContent.String())
		if text == "" {
			return
		}
		fragments = append(fragments, Fragment{
			ID:      fmt.Sprintf("%s-%d", idBase, fragmentIndex),
			Content: text,
			Source:  source,
			Section: currentSection,
		})
		fragmentIndex++
	}

	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, "## ") {
			flush()
			currentH2 = strings.TrimPrefix(line, "## ")
			currentSection = currentH2
			currentContent.Reset()
			continue
		}

		// A ### also delimits a fragment — command references generated as one
		// ### per entry must split per entry, not collapse into one giant
		// fragment that gets blindly size-chunked mid-entry. Deeper headings
		// (####+) remain content.
		if strings.HasPrefix(line, "### ") {
			flush()
			sub := strings.TrimPrefix(line, "### ")
			if currentH2 != "" {
				currentSection = currentH2 + " › " + sub
			} else {
				currentSection = sub
			}
			currentContent.Reset()
			continue
		}

		// Skip # top-level heading (title only, not embedded).
		if strings.HasPrefix(line, "# ") && !strings.HasPrefix(line, "## ") {
			continue
		}

		if currentSection != "" {
			if currentContent.Len() > 0 {
				currentContent.WriteString("\n")
			}
			currentContent.WriteString(line)
			continue
		}

		if preamble.Len() > 0 {
			preamble.WriteString("\n")
		}
		preamble.WriteString(line)
	}
	flush()

	// No ##/### sections: ingest the whole body as one fragment so heading-less
	// project RAG docs are not silently dropped.
	if len(fragments) == 0 {
		body := strings.TrimSpace(preamble.String())
		if body == "" {
			return nil
		}
		section := strings.TrimSuffix(filepath.Base(idBase), filepath.Ext(idBase))
		if section == "" || section == "." {
			section = idBase
		}
		return []Fragment{{
			ID:      fmt.Sprintf("%s-0", filepath.Base(idBase)),
			Content: body,
			Source:  source,
			Section: section,
		}}
	}

	return fragments
}

// stripFrontmatter removes a leading YAML frontmatter block ("---" ... "---").
// If the file does not start with ---, it is returned unchanged.
func stripFrontmatter(content string) string {
	s := strings.TrimLeft(content, "\uFEFF")
	if !strings.HasPrefix(s, "---") {
		return s
	}
	rest := s[3:]
	// Opening --- must be on its own line.
	if i := strings.IndexAny(rest, "\r\n"); i >= 0 {
		if strings.TrimSpace(rest[:i]) != "" {
			return s
		}
		rest = rest[i+1:]
	} else {
		return s
	}
	// Find the closing --- (or ...) on its own line.
	lines := strings.Split(rest, "\n")
	for i, line := range lines {
		trim := strings.TrimRight(line, "\r")
		if trim == "---" || trim == "..." {
			return strings.Join(lines[i+1:], "\n")
		}
	}
	// Unterminated frontmatter: leave the file as-is rather than dropping it.
	return s
}
