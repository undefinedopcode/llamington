package symbolextractor

import (
	"regexp"
	"strings"
)

// BuildJavaSymbolTree extracts Java classes, interfaces, enums, records, and
// methods (including annotations and modifiers).
//
// Line-oriented regex; the outline goal is navigation. Methods inside a
// class/interface become children of that type symbol.
func BuildJavaSymbolTree(source []rune) (*Symbol, error) {
	root := &Symbol{
		Name:     "root",
		Type:     SymbolModule,
		Language: LangJava,
		Position: Position{Line: 1, Column: 1},
		Children: []*Symbol{},
	}
	defer root.SetLanguage(LangJava)

	lines := strings.Split(string(source), "\n")

	type scope struct {
		sym   *Symbol
		brace int
	}
	var scopes []scope
	depth := 0

	addChild := func(parent *Symbol, sym *Symbol) {
		sym.Parent = parent
		parent.Children = append(parent.Children, sym)
	}

	typeRe := regexp.MustCompile(`^\s*(?:@\w+(?:\([^)]*\))?\s*)*(?:public|private|protected|static|final|abstract|sealed|non-sealed|\s)*\s*(class|interface|enum|record)\s+([A-Za-z0-9_]+)`)
	methodRe := regexp.MustCompile(`^\s*(?:@\w+(?:\([^)]*\))?\s*)*(?:public|private|protected|static|final|abstract|synchronized|native|default|\s)*\s+[A-Za-z0-9_<>\[\],\s.]+\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)

	current := func() *Symbol {
		if len(scopes) > 0 {
			return scopes[len(scopes)-1].sym
		}
		return root
	}

	for i, line := range lines {
		// Strip // comments (naive).
		if idx := strings.Index(line, "//"); idx >= 0 && !inStringBefore(line, idx) {
			line = line[:idx]
		}
		opens := strings.Count(line, "{")
		closes := strings.Count(line, "}")

		if m := typeRe.FindStringSubmatch(line); m != nil {
			sym := &Symbol{Name: m[2], Position: Position{Line: i + 1, Column: 1}, EndPos: Position{Line: i + 1, Column: len(line)}, Children: []*Symbol{}}
			switch m[1] {
			case "interface":
				sym.Type = SymbolInterface
			case "enum":
				sym.Type = SymbolEnum
			case "record":
				sym.Type = SymbolStruct
			default:
				sym.Type = SymbolClass
			}
			addChild(current(), sym)
			// Only open a scope when this line introduces an unclosed brace;
			// a one-line type like `enum Dir { A, B }` is self-contained.
			if strings.Contains(line, "{") && opens > closes {
				scopes = append(scopes, scope{sym: sym, brace: depth})
			}
			depth += opens - closes
			continue
		}
		depth += opens - closes
		// Pop scopes whose closing brace brought us back to their open depth.
		for len(scopes) > 0 && depth <= scopes[len(scopes)-1].brace {
			scopes = scopes[:len(scopes)-1]
		}
		// Method definition (only inside a type).
		if len(scopes) > 0 {
			if m := methodRe.FindStringSubmatch(line); m != nil {
				name := m[1]
				if name == "if" || name == "for" || name == "while" || name == "switch" || name == "catch" || name == "return" || name == "new" {
					// control-flow keyword with paren — not a method.
					continue
				}
				sym := &Symbol{Name: name, Type: SymbolMethod, Position: Position{Line: i + 1, Column: 1}, EndPos: Position{Line: i + 1, Column: len(line)}, Children: []*Symbol{}}
				addChild(current(), sym)
			}
		}
	}
	if n := len(lines); n > 0 {
		root.EndPos = Position{Line: n, Column: len(lines[n-1])}
	}
	return root, nil
}
