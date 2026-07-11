package symbolextractor

import (
	"regexp"
	"strings"
)

// BuildRubySymbolTree extracts Ruby classes, modules, and method definitions.
//
// It is line-oriented and pattern-based, mirroring the approach of the other
// lightweight extractors (makefile/markdown). Single-line `def`/`class`/`module`
// declarations are recognised; blocks opened with `do`/`{` are not treated as
// symbols. The aim is a navigation outline, not a full parse.
func BuildRubySymbolTree(source []rune) (*Symbol, error) {
	root := &Symbol{
		Name:     "root",
		Type:     SymbolModule,
		Language: LangRuby,
		Position: Position{Line: 1, Column: 1},
		Children: []*Symbol{},
	}
	defer root.SetLanguage(LangRuby)

	lines := strings.Split(string(source), "\n")

	// Stack of containers keyed by indent level so nested classes/modules
	// become children of their enclosing scope.
	type frame struct {
		sym    *Symbol
		indent int
	}
	stack := []frame{{sym: root, indent: -1}}

	// Patterns. `^(\s*)(class|module|def)\s+(...)` captures name and indent.
	classRe := regexp.MustCompile(`^(\s*)(class|module)\s+([A-Za-z0-9_:]+)`)
	defRe := regexp.MustCompile(`^(\s*)def\s+(.*)$`)
	endRe := regexp.MustCompile(`^(\s*)end\b`)

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if m := classRe.FindStringSubmatch(line); m != nil {
			indent := len(m[1])
			name := m[3]
			// Pop frames with >= indent (siblings/parents of new scope).
			for len(stack) > 1 && stack[len(stack)-1].indent >= indent {
				stack = stack[:len(stack)-1]
			}
			parent := stack[len(stack)-1].sym
			typ := SymbolClass
			if m[2] == "module" {
				typ = SymbolNamespace
			}
			sym := &Symbol{
				Name:     name,
				Type:     typ,
				Position: Position{Line: i + 1, Column: indent + 1},
				EndPos:   Position{Line: i + 1, Column: len(line)},
				Children: []*Symbol{},
				Parent:   parent,
			}
			parent.Children = append(parent.Children, sym)
			stack = append(stack, frame{sym: sym, indent: indent})
			continue
		}
		if m := defRe.FindStringSubmatch(line); m != nil {
			indent := len(m[1])
			// Method name: drop any "self." receiver prefix, args, and trailing ';'.
			name := strings.TrimSpace(m[2])
			name = strings.TrimPrefix(name, "self.")
			if idx := strings.IndexAny(name, " (;"); idx >= 0 {
				name = name[:idx]
			}
			for len(stack) > 1 && stack[len(stack)-1].indent >= indent {
				stack = stack[:len(stack)-1]
			}
			parent := stack[len(stack)-1].sym
			sym := &Symbol{
				Name:     name,
				Type:     SymbolFunction,
				Position: Position{Line: i + 1, Column: indent + 1},
				EndPos:   Position{Line: i + 1, Column: len(line)},
				Children: []*Symbol{},
				Parent:   parent,
			}
			parent.Children = append(parent.Children, sym)
			// def bodies don't form a symbol scope we track; don't push.
			continue
		}
		if m := endRe.FindStringSubmatch(line); m != nil {
			indent := len(m[1])
			// Pop the most recent frame at this indent (a class/module).
			if len(stack) > 1 && stack[len(stack)-1].indent == indent {
				stack = stack[:len(stack)-1]
			}
		}
	}
	if n := len(lines); n > 0 {
		root.EndPos = Position{Line: n, Column: len(lines[n-1])}
	}
	return root, nil
}
