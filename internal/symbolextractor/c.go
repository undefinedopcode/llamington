package symbolextractor

import (
	"regexp"
	"strings"
)

// BuildCSymbolTree extracts C top-level functions, structs, unions, enums, and
// typedefs. Line-oriented regex; preprocessor directives and comments are
// skipped. The outline is for navigation, not a full parse.
func BuildCSymbolTree(source []rune) (*Symbol, error) {
	return buildCFamily(source, LangC, false)
}

// BuildCppSymbolTree extracts C++ items. It reuses the C extractor and adds
// recognition of class/namespace/template headers so the outline reflects
// object-oriented structure.
func BuildCppSymbolTree(source []rune) (*Symbol, error) {
	return buildCFamily(source, LangCPP, true)
}

func buildCFamily(source []rune, lang LanguageID, cpp bool) (*Symbol, error) {
	root := &Symbol{
		Name:     "root",
		Type:     SymbolModule,
		Language: lang,
		Position: Position{Line: 1, Column: 1},
		Children: []*Symbol{},
	}
	defer root.SetLanguage(lang)

	lines := splitCSource(string(source))

	addChild := func(parent *Symbol, sym *Symbol) {
		sym.Parent = parent
		parent.Children = append(parent.Children, sym)
	}

	// C-only patterns.
	reTypedef := regexp.MustCompile(`^\s*typedef\s+.*?\b([A-Za-z_][A-Za-z0-9_]*)\s*;\s*$`)
	reStructC := regexp.MustCompile(`^\s*(?:typedef\s+)?struct\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reUnionC := regexp.MustCompile(`^\s*(?:typedef\s+)?union\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reEnumC := regexp.MustCompile(`^\s*(?:typedef\s+)?enum\s+([A-Za-z_][A-Za-z0-9_]*)`)
	// Function definition: storage? ret-type name(args) {
	reFuncC := regexp.MustCompile(`^\s*(?:static\s+|inline\s+|extern\s+)*[A-Za-z_][A-Za-z0-9_\s\*]*?\b([A-Za-z_][A-Za-z0-9_]*)\s*\([^;]*\)\s*\{`)

	// C++ extras.
	reClass := regexp.MustCompile(`^\s*(?:template\s*<[^>]*>\s*)?(?:class|struct)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reNamespace := regexp.MustCompile(`^\s*namespace\s+([A-Za-z_][A-Za-z0-9_]*)`)

	type scope struct {
		sym   *Symbol
		brace int
	}
	var scopes []scope
	depth := 0

	current := func() *Symbol {
		if len(scopes) > 0 {
			return scopes[len(scopes)-1].sym
		}
		return root
	}

	for _, ln := range lines {
		line := ln.text
		opens := strings.Count(line, "{")
		closes := strings.Count(line, "}")
		_ = ln // keep line number handy if needed later

		if cpp {
			if m := reNamespace.FindStringSubmatch(line); m != nil && strings.HasSuffix(strings.TrimSpace(line), "{") {
				sym := &Symbol{Name: m[1], Type: SymbolNamespace, Position: Position{Line: ln.num, Column: 1}, EndPos: Position{Line: ln.num, Column: len(line)}, Children: []*Symbol{}}
				addChild(current(), sym)
				scopes = append(scopes, scope{sym: sym, brace: depth})
				depth += opens - closes
				continue
			}
			if m := reClass.FindStringSubmatch(line); m != nil && strings.Contains(line, "{") {
				sym := &Symbol{Name: m[1], Type: SymbolClass, Position: Position{Line: ln.num, Column: 1}, EndPos: Position{Line: ln.num, Column: len(line)}, Children: []*Symbol{}}
				addChild(current(), sym)
				if opens > closes {
					scopes = append(scopes, scope{sym: sym, brace: depth})
				}
				depth += opens - closes
				continue
			}
		}
		if m := reTypedef.FindStringSubmatch(line); m != nil {
			sym := &Symbol{Name: m[1], Type: SymbolTypeDecl, Position: Position{Line: ln.num, Column: 1}, EndPos: Position{Line: ln.num, Column: len(line)}, Children: []*Symbol{}}
			addChild(current(), sym)
			depth += opens - closes
			continue
		}
		if m := reStructC.FindStringSubmatch(line); m != nil && strings.Contains(line, "{") {
			sym := &Symbol{Name: m[1], Type: SymbolStruct, Position: Position{Line: ln.num, Column: 1}, EndPos: Position{Line: ln.num, Column: len(line)}, Children: []*Symbol{}}
			addChild(current(), sym)
			if opens > closes {
				scopes = append(scopes, scope{sym: sym, brace: depth})
			}
			depth += opens - closes
			continue
		}
		if m := reUnionC.FindStringSubmatch(line); m != nil && strings.Contains(line, "{") {
			sym := &Symbol{Name: m[1], Type: SymbolStruct, Position: Position{Line: ln.num, Column: 1}, EndPos: Position{Line: ln.num, Column: len(line)}, Children: []*Symbol{}}
			addChild(current(), sym)
			if opens > closes {
				scopes = append(scopes, scope{sym: sym, brace: depth})
			}
			depth += opens - closes
			continue
		}
		if m := reEnumC.FindStringSubmatch(line); m != nil && strings.Contains(line, "{") {
			sym := &Symbol{Name: m[1], Type: SymbolEnum, Position: Position{Line: ln.num, Column: 1}, EndPos: Position{Line: ln.num, Column: len(line)}, Children: []*Symbol{}}
			addChild(current(), sym)
			if opens > closes {
				scopes = append(scopes, scope{sym: sym, brace: depth})
			}
			depth += opens - closes
			continue
		}
		if m := reFuncC.FindStringSubmatch(line); m != nil {
			name := m[1]
			if name == "if" || name == "for" || name == "while" || name == "switch" || name == "return" || name == "sizeof" {
				continue
			}
			sym := &Symbol{Name: name, Type: SymbolFunction, Position: Position{Line: ln.num, Column: 1}, EndPos: Position{Line: ln.num, Column: len(line)}, Children: []*Symbol{}}
			addChild(current(), sym)
		}
		depth += opens - closes
		for len(scopes) > 0 && depth <= scopes[len(scopes)-1].brace {
			scopes = scopes[:len(scopes)-1]
		}
	}
	if n := len(lines); n > 0 {
		root.EndPos = Position{Line: lines[n-1].num, Column: len(lines[n-1].text)}
	}
	return root, nil
}

// cLine is a preprocessed source line with its original 1-based number.
type cLine struct {
	num  int
	text string
}

// splitCSource strips block comments and preprocessor directives and returns
// the remaining lines with their original numbering. Single-line // comments
// are trimmed per line. This keeps the regex extractors simple.
func splitCSource(src string) []cLine {
	var out []cLine
	lines := strings.Split(src, "\n")
	inBlock := false
	for i, raw := range lines {
		num := i + 1
		line := raw
		// Handle block comment continuation.
		if inBlock {
			if idx := strings.Index(line, "*/"); idx >= 0 {
				line = line[idx+2:]
				inBlock = false
			} else {
				continue
			}
		}
		// Strip block comments that start and end on the same line.
		for {
			start := strings.Index(line, "/*")
			if start < 0 {
				break
			}
			end := strings.Index(line[start+2:], "*/")
			if end < 0 {
				line = line[:start]
				inBlock = true
				break
			}
			line = line[:start] + line[start+2+end+2:]
		}
		// Strip line comments.
		if idx := strings.Index(line, "//"); idx >= 0 && !inStringBefore(line, idx) {
			line = line[:idx]
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		// Skip preprocessor directives.
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		out = append(out, cLine{num: num, text: line})
	}
	return out
}
