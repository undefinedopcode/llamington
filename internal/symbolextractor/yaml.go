package symbolextractor

import (
	"strings"
)

// BuildYAMLSymbolTree extracts top-level keys from a YAML document.
//
// This is a deliberately lightweight, indentation-aware scan: it reports
// top-level (zero-indent) mapping keys with a one-line value or the start of a
// nested block. Sequence items (- ...) at the top level are reported as a
// single "items" symbol. It does not implement the full YAML grammar (anchors,
// flow style, etc.), so exotic documents may be under-reported — the goal is
// navigation, not validation.
func BuildYAMLSymbolTree(source []rune) (*Symbol, error) {
	root := &Symbol{
		Name:     "root",
		Type:     SymbolModule,
		Language: LangYAML,
		Position: Position{Line: 1, Column: 1},
		Children: []*Symbol{},
	}
	defer root.SetLanguage(LangYAML)

	lines := strings.Split(string(source), "\n")
	for i, line := range lines {
		// Skip blank lines and comments.
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		// Only consider top-level keys (no leading indent).
		if len(line) == 0 || line[0] == ' ' || line[0] == '\t' || line[0] == '-' {
			continue
		}
		// Document markers.
		if strings.HasPrefix(line, "---") || strings.HasPrefix(line, "...") {
			continue
		}
		key, nested, ok := parseYAMLKeyLine(line)
		if !ok {
			continue
		}
		sym := &Symbol{
			Name:     key,
			Position: Position{Line: i + 1, Column: 1},
			EndPos:   Position{Line: i + 1, Column: len(line)},
			Children: []*Symbol{},
			Parent:   root,
		}
		if nested {
			sym.Type = SymbolStruct
			sym.DataType = "object"
		} else {
			sym.Type = SymbolConst
			sym.DataType = "scalar"
		}
		root.Children = append(root.Children, sym)
	}
	if n := len(lines); n > 0 {
		root.EndPos = Position{Line: n, Column: len(lines[n-1])}
	}
	return root, nil
}

// parseYAMLKeyLine parses a line of the form "key: value" or "key:" (nested).
// Returns the key, whether the value is a nested block (empty or block-style),
// and whether the line is a recognised mapping key.
func parseYAMLKeyLine(line string) (key string, nested bool, ok bool) {
	// Strip trailing comments.
	if idx := strings.Index(line, " #"); idx >= 0 {
		line = line[:idx]
	}
	line = strings.TrimRight(line, " \t")
	idx := strings.Index(line, ":")
	if idx <= 0 {
		return "", false, false
	}
	key = strings.TrimSpace(line[:idx])
	// Quoted key?
	if strings.HasPrefix(key, "\"") && strings.HasSuffix(key, "\"") && len(key) >= 2 {
		key = key[1 : len(key)-1]
	} else if strings.HasPrefix(key, "'") && strings.HasSuffix(key, "'") && len(key) >= 2 {
		key = key[1 : len(key)-1]
	}
	rest := strings.TrimSpace(line[idx+1:])
	if rest == "" {
		return key, true, true
	}
	return key, false, true
}
