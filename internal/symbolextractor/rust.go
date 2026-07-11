package symbolextractor

import (
	"regexp"
	"strings"
)

// BuildRustSymbolTree extracts Rust items: functions, structs, enums, traits,
// impls, and mod/const/static declarations.
//
// It uses line-oriented regex matching, ignoring comments. Impl blocks are
// containers whose children are the methods defined inside. The goal is a
// navigable outline, not a borrow-checked AST.
func BuildRustSymbolTree(source []rune) (*Symbol, error) {
	root := &Symbol{
		Name:     "root",
		Type:     SymbolModule,
		Language: LangRust,
		Position: Position{Line: 1, Column: 1},
		Children: []*Symbol{},
	}
	defer root.SetLanguage(LangRust)

	lines := strings.Split(string(source), "\n")

	// Track brace depth per line so we can attach methods to their impl and
	// pop impl scope when braces close. Simpler than full lexing for an outline.
	type scope struct {
		sym   *Symbol
		brace int // depth at which this scope was opened
	}
	var scopes []scope
	depth := 0

	addChild := func(parent *Symbol, sym *Symbol) {
		sym.Parent = parent
		parent.Children = append(parent.Children, sym)
	}

	reFn := regexp.MustCompile(`^\s*(pub(\([^)]*\))?\s+)?(async\s+)?(unsafe\s+)?fn\s+([A-Za-z0-9_]+)`)
	reStruct := regexp.MustCompile(`^\s*(pub(\([^)]*\))?\s+)?struct\s+([A-Za-z0-9_]+)`)
	reEnum := regexp.MustCompile(`^\s*(pub(\([^)]*\))?\s+)?enum\s+([A-Za-z0-9_]+)`)
	reTrait := regexp.MustCompile(`^\s*(pub(\([^)]*\))?\s+)?trait\s+([A-Za-z0-9_]+)`)
	reImpl := regexp.MustCompile(`^\s*impl\s+.*?\{`)
	reMod := regexp.MustCompile(`^\s*(pub(\([^)]*\))?\s+)?mod\s+([A-Za-z0-9_]+)`)
	reConst := regexp.MustCompile(`^\s*(pub(\([^)]*\))?\s+)?(const|static)\s+([A-Za-z0-9_]+)`)

	current := func() *Symbol {
		if len(scopes) > 0 {
			return scopes[len(scopes)-1].sym
		}
		return root
	}

	for i, line := range lines {
		// Strip line comments (naive but sufficient for outlines).
		if idx := strings.Index(line, "//"); idx >= 0 {
			// Avoid stripping "//" inside a string literal — simple heuristic:
			// only strip if a double-quote isn't open before it.
			if !inStringBefore(line, idx) {
				line = line[:idx]
			}
		}
		// Net brace delta for this line.
		opens := strings.Count(line, "{")
		closes := strings.Count(line, "}")
		// Depth BEFORE this line's braces are applied.
		depthBefore := depth
		depth += opens - closes

		// Pop any scopes whose closing brace landed on/after this line.
		// A scope opened at brace level B closes when depth drops back to B,
		// i.e. when depth <= B after the delta.
		for len(scopes) > 0 && depth <= scopes[len(scopes)-1].brace && depth < depthBefore+opens {
			scopes = scopes[:len(scopes)-1]
		}

		// Impl block opens a scope (only when this line introduces a new '{').
		if m := reImpl.FindString(line); m != "" && opens > closes {
			sym := &Symbol{
				Name:     strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(m, " "), "{")),
				Type:     SymbolClass,
				Position: Position{Line: i + 1, Column: 1},
				EndPos:   Position{Line: i + 1, Column: len(line)},
				Children: []*Symbol{},
			}
			addChild(current(), sym)
			// The scope opens at the brace level that the '{' on this line
			// introduced, i.e. depthBefore (before any braces this line).
			scopes = append(scopes, scope{sym: sym, brace: depthBefore})
			continue
		}
		// Items.
		if m := reFn.FindStringSubmatch(line); m != nil {
			sym := &Symbol{Name: m[len(m)-1], Type: SymbolFunction, Position: Position{Line: i + 1, Column: 1}, EndPos: Position{Line: i + 1, Column: len(line)}, Children: []*Symbol{}}
			addChild(current(), sym)
			continue
		}
		if m := reStruct.FindStringSubmatch(line); m != nil {
			sym := &Symbol{Name: m[len(m)-1], Type: SymbolStruct, Position: Position{Line: i + 1, Column: 1}, EndPos: Position{Line: i + 1, Column: len(line)}, Children: []*Symbol{}}
			addChild(current(), sym)
			continue
		}
		if m := reEnum.FindStringSubmatch(line); m != nil {
			sym := &Symbol{Name: m[len(m)-1], Type: SymbolEnum, Position: Position{Line: i + 1, Column: 1}, EndPos: Position{Line: i + 1, Column: len(line)}, Children: []*Symbol{}}
			addChild(current(), sym)
			continue
		}
		if m := reTrait.FindStringSubmatch(line); m != nil {
			sym := &Symbol{Name: m[len(m)-1], Type: SymbolInterface, Position: Position{Line: i + 1, Column: 1}, EndPos: Position{Line: i + 1, Column: len(line)}, Children: []*Symbol{}}
			addChild(current(), sym)
			continue
		}
		if m := reMod.FindStringSubmatch(line); m != nil {
			sym := &Symbol{Name: m[len(m)-1], Type: SymbolModule, Position: Position{Line: i + 1, Column: 1}, EndPos: Position{Line: i + 1, Column: len(line)}, Children: []*Symbol{}}
			addChild(current(), sym)
			continue
		}
		if m := reConst.FindStringSubmatch(line); m != nil {
			sym := &Symbol{Name: m[len(m)-1], Type: SymbolConst, Position: Position{Line: i + 1, Column: 1}, EndPos: Position{Line: i + 1, Column: len(line)}, Children: []*Symbol{}}
			addChild(current(), sym)
			continue
		}
	}
	if n := len(lines); n > 0 {
		root.EndPos = Position{Line: n, Column: len(lines[n-1])}
	}
	return root, nil
}

// inStringBefore reports whether a double-quoted string is open at position
// pos in line (naive, ignores escapes/other quotes — sufficient to avoid
// stripping "//" inside a common string literal).
func inStringBefore(line string, pos int) bool {
	inStr := false
	for i := 0; i < pos && i < len(line); i++ {
		if line[i] == '"' {
			inStr = !inStr
		}
	}
	return inStr
}
