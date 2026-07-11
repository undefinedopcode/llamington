package symbolextractor

import (
	"strings"
)

// BuildCSSSymbolTree extracts CSS selectors and at-rules.
//
// Each top-level selector (anything outside a nested block) becomes a symbol;
// @-rules (e.g. @media, @keyframes, @font-face) become container symbols whose
// children are the rules nested inside them. This mirrors how a developer
// scans a stylesheet by its selectors rather than individual properties.
func BuildCSSSymbolTree(source []rune) (*Symbol, error) {
	root := &Symbol{
		Name:     "root",
		Type:     SymbolModule,
		Language: LangCSS,
		Position: Position{Line: 1, Column: 1},
		Children: []*Symbol{},
	}
	defer root.SetLanguage(LangCSS)

	lines := strings.Split(string(source), "\n")
	// Stack of containers (root, then nested at-rule blocks).
	type frame struct {
		sym  *Symbol
		decl bool // true once we've committed this frame's symbol as a child
	}
	stack := []frame{{sym: root}}

	lineNum := 0
	for i := 0; i < len(lines); i++ {
		lineNum++
		raw := lines[i]
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "/*") || strings.HasPrefix(line, "//") {
			continue
		}
		// Close braces pop frames.
		for strings.HasPrefix(line, "}") {
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
			line = strings.TrimSpace(strings.TrimPrefix(line, "}"))
		}
		if line == "" {
			continue
		}
		// @-rule opening a block.
		if strings.HasPrefix(line, "@") && strings.HasSuffix(line, "{") {
			name := strings.TrimSpace(strings.TrimSuffix(line, "{"))
			sym := &Symbol{
				Name:     name,
				Type:     SymbolNamespace,
				Position: Position{Line: lineNum, Column: indentOf(raw) + 1},
				EndPos:   Position{Line: lineNum, Column: len(raw)},
				Children: []*Symbol{},
				Parent:   stack[len(stack)-1].sym,
			}
			stack[len(stack)-1].sym.Children = append(stack[len(stack)-1].sym.Children, sym)
			stack = append(stack, frame{sym: sym})
			continue
		}

		// Rule block: "selector {" or one-line "selector { props }".
		// Extract the selector as the text before the first '{'.
		if braceIdx := strings.Index(line, "{"); braceIdx > 0 {
			sel := strings.TrimSpace(line[:braceIdx])
			if sel != "" && !strings.HasPrefix(sel, "@") {
				sym := &Symbol{
					Name:     sel,
					Type:     SymbolVar,
					Position: Position{Line: lineNum, Column: indentOf(raw) + 1},
					EndPos:   Position{Line: lineNum, Column: len(raw)},
					Children: []*Symbol{},
					Parent:   stack[len(stack)-1].sym,
				}
				stack[len(stack)-1].sym.Children = append(stack[len(stack)-1].sym.Children, sym)
				// Rule blocks contain properties, not nested symbols; don't push.
			}
		}

		// Standalone line (e.g. closing comments) — ignore.
	}
	if n := len(lines); n > 0 {
		root.EndPos = Position{Line: n, Column: len(lines[n-1])}
	}
	return root, nil
}

func indentOf(line string) int {
	for i, r := range line {
		if r != ' ' && r != '\t' {
			return i
		}
	}
	return len(line)
}
