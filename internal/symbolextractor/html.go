package symbolextractor

import (
	"regexp"
	"strings"
)

// BuildHTMLSymbolTree extracts a navigation outline from an HTML document.
//
// It surfaces <head> metadata (title), headings (h1-h6), and elements carrying
// an id or class attribute as symbols, nesting headings by level (like the
// markdown extractor). This gives the agent a structural map of a page without
// dumping raw markup.
func BuildHTMLSymbolTree(source []rune) (*Symbol, error) {
	root := &Symbol{
		Name:     "document",
		Type:     SymbolModule,
		Language: LangHTML,
		Position: Position{Line: 1, Column: 1},
		Children: []*Symbol{},
	}
	defer root.SetLanguage(LangHTML)

	lines := strings.Split(string(source), "\n")

	type stackEntry struct {
		sym   *Symbol
		level int
	}
	stack := []stackEntry{{sym: root, level: 0}}

	tagRe := regexp.MustCompile(`<\s*(h[1-6])(?:\s[^>]*)?>`)
	idRe := regexp.MustCompile(`\bid\s*=\s*"([^"]*)"`)
	titleRe := regexp.MustCompile(`<\s*title\s*>(.*?)<\s*/\s*title\s*>`)

	// First pass: <title> for a top-level symbol.
	for i, line := range lines {
		if m := titleRe.FindStringSubmatch(line); m != nil {
			sym := &Symbol{
				Name:     "title: " + strings.TrimSpace(strings.TrimSpace(m[1])),
				Type:     SymbolHeading1,
				Position: Position{Line: i + 1, Column: 1},
				EndPos:   Position{Line: i + 1, Column: len(line)},
				Children: []*Symbol{},
				Parent:   root,
			}
			root.Children = append(root.Children, sym)
			break
		}
	}

	// Second pass: headings + id-bearing elements.
	for i, line := range lines {
		// Headings: find <hN ...> opening tags and capture text up to </hN>.
		for _, m := range tagRe.FindAllStringSubmatchIndex(line, -1) {
			tagStart := m[0]
			tagEnd := m[1]
			tag := line[m[2]:m[3]]
			level := int(tag[1] - '0')
			// Find the matching closing tag </hN> after the opening tag.
			closeTag := "</" + tag
			closeIdx := strings.Index(strings.ToLower(line[tagEnd:]), strings.ToLower(closeTag))
			if closeIdx < 0 {
				continue
			}
			inner := line[tagEnd : tagEnd+closeIdx]
			text := strings.TrimSpace(inner)
			// Strip nested tags for a readable heading label.
			text = stripHTMLTags(text)
			text = strings.TrimSpace(text)
			if text == "" {
				continue
			}
			for len(stack) > 1 && stack[len(stack)-1].level >= level {
				stack = stack[:len(stack)-1]
			}
			parent := stack[len(stack)-1].sym
			sym := &Symbol{
				Name:     text,
				Type:     getHeadingSymbolType(level),
				Position: Position{Line: i + 1, Column: tagStart + 1},
				EndPos:   Position{Line: i + 1, Column: len(line)},
				Children: []*Symbol{},
				Parent:   parent,
			}
			parent.Children = append(parent.Children, sym)
			stack = append(stack, stackEntry{sym: sym, level: level})
		}
		// id-bearing block elements: surface as flat anchors under root.
		if idm := idRe.FindStringSubmatch(line); idm != nil {
			// Avoid duplicating a heading already added on this line.
			id := idm[1]
			if id == "" {
				continue
			}
			sym := &Symbol{
				Name:     "#" + id,
				Type:     SymbolVar,
				Position: Position{Line: i + 1, Column: 1},
				EndPos:   Position{Line: i + 1, Column: len(line)},
				Children: []*Symbol{},
				Parent:   root,
			}
			root.Children = append(root.Children, sym)
		}
	}
	if n := len(lines); n > 0 {
		root.EndPos = Position{Line: n, Column: len(lines[n-1])}
	}
	return root, nil
}

// stripHTMLTags removes <...> sequences from s, leaving only text content.
// Crude but sufficient for producing readable heading labels.
func stripHTMLTags(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch {
		case r == '<':
			depth++
		case r == '>':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}
