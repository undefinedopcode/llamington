package symbolextractor

import (
	"encoding/json"
	"strings"
)

// BuildJSONSymbolTree extracts top-level keys from a JSON document.
//
// Arrays and nested objects are reported as a single symbol per top-level key
// (with the value's kind — object/array/scalar — captured in DataType) rather
// than recursing fully. This keeps the outline compact while still letting the
// agent navigate config-shaped JSON. The JSON is parsed canonically so keys
// inside string values can't be mistaken for structural keys.
func BuildJSONSymbolTree(source []rune) (*Symbol, error) {
	root := &Symbol{
		Name:     "root",
		Type:     SymbolModule,
		Language: LangJSON,
		Position: Position{Line: 1, Column: 1},
		Children: []*Symbol{},
	}
	defer root.SetLanguage(LangJSON)

	dec := json.NewDecoder(strings.NewReader(string(source)))
	// Read the opening token — the document must be an object for keys to exist.
	tok, err := dec.Token()
	if err != nil {
		return root, nil // not valid JSON; empty tree
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		// Top level is not an object (e.g. an array) — nothing to outline.
		return root, nil
	}

	lineOf := indexLineStarts(string(source))

	for dec.More() {
		// Each map entry is: key (string) then value.
		keyTok, err := dec.Token()
		if err != nil {
			break
		}
		key, ok := keyTok.(string)
		if !ok {
			break
		}
		// Read the value, but capture its top-level kind without consuming the
		// whole nested structure: peek the next token.
		var v any
		if err := dec.Decode(&v); err != nil {
			break
		}
		sym := &Symbol{
			Name:     key,
			Position: Position{Line: lineOf(key), Column: 1},
			EndPos:   Position{Line: lineOf(key), Column: len(key) + 2},
			Children: []*Symbol{},
			Parent:   root,
		}
		sym.DataType = jsonKind(v)
		switch sym.DataType {
		case "object":
			sym.Type = SymbolStruct
		case "array":
			sym.Type = SymbolVar
		default:
			sym.Type = SymbolConst
		}
		root.Children = append(root.Children, sym)
	}

	if len(root.Children) > 0 {
		last := root.Children[len(root.Children)-1]
		root.EndPos = Position{Line: last.EndPos.Line, Column: last.EndPos.Column}
	}
	return root, nil
}

// indexLineStarts returns a function mapping a top-level JSON key to the 1-based
// line number where its `"key":` appears. Scans line by line; first match wins.
func indexLineStarts(src string) func(string) int {
	cached := make(map[string]int)
	return func(key string) int {
		if l, ok := cached[key]; ok {
			return l
		}
		needle := "\"" + jsonEscape(key) + "\":"
		lines := strings.Split(src, "\n")
		for i, line := range lines {
			if strings.Contains(line, needle) {
				cached[key] = i + 1
				return i + 1
			}
		}
		cached[key] = 1
		return 1
	}
}

func jsonEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString("\\\"")
		case '\\':
			b.WriteString("\\\\")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func jsonKind(v any) string {
	switch v.(type) {
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	case nil:
		return "null"
	}
	return "unknown"
}
