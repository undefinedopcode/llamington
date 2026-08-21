// Package workflows — expression evaluator and template helpers.
//
// The condition evaluator is a small, deterministic, sandboxed evaluator for
// transition when-conditions. It supports a minimal expression language over
// the instance context and inputs:
//
//	len(x)          — length of a slice/map/string
//	x == y, x != y  — equality (numbers, strings, bools)
//	x > y, x >= y, x < y, x <= y — comparison (numbers)
//	a && b, a || b  — boolean AND/OR
//	!a              — boolean NOT
//	( ... )         — grouping
//	"context.key"   — context bag lookup (quoted dotted path)
//	"inputs.name"   — input lookup (quoted dotted path)
//	true, false     — boolean literals
//	42, 3.14        — numeric literals
//	"literal"       — string literals
//
// References are quoted dotted paths so they cannot be confused with Go
// identifiers — keeping the evaluator tiny and unambiguous. The design doc
// proposes richer semantics later; this is the Phase 1 deterministic core.
package workflows

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/template"
)

// evalCondition evaluates a when-condition string against the context bag and
// inputs. Returns (matched, error). An empty condition always matches (handled
// by the caller, not here).
func evalCondition(expr string, ctxBag, inputs map[string]any) (bool, error) {
	return evalConditionWithItems(expr, ctxBag, inputs, nil)
}

// evalConditionWithItems is like evalCondition but also accepts a map of
// foreach item bindings. Keys are the binding names (e.g. "card"); values are
// the current items. Bare refs that match a binding name are resolved from
// this map.
func evalConditionWithItems(expr string, ctxBag, inputs, items map[string]any) (bool, error) {
	p := &parser{src: strings.TrimSpace(expr), ctx: ctxBag, inputs: inputs, items: items}
	val, err := p.parseExpr()
	if err != nil {
		return false, err
	}
	if p.pos != len(p.src) {
		return false, fmt.Errorf("unexpected trailing input at pos %d", p.pos)
	}
	return toBool(val), nil
}

// --- tiny recursive-descent parser/evaluator ---

type parser struct {
	src    string
	pos    int
	ctx    map[string]any
	inputs map[string]any
	items  map[string]any // foreach item bindings (binding name → item value)
}

func (p *parser) peek() byte {
	if p.pos >= len(p.src) {
		return 0
	}
	return p.src[p.pos]
}

func (p *parser) skipSpaces() {
	for p.pos < len(p.src) && (p.src[p.pos] == ' ' || p.src[p.pos] == '\t') {
		p.pos++
	}
}

// parseExpr: orExpr
func (p *parser) parseExpr() (any, error) {
	return p.parseOr()
}

func (p *parser) parseOr() (any, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for {
		p.skipSpaces()
		if !p.consume("||") {
			break
		}
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = toBool(left) || toBool(right)
	}
	return left, nil
}

func (p *parser) parseAnd() (any, error) {
	left, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	for {
		p.skipSpaces()
		if !p.consume("&&") {
			break
		}
		right, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		left = toBool(left) && toBool(right)
	}
	return left, nil
}

func (p *parser) parseNot() (any, error) {
	p.skipSpaces()
	if p.consume("!") {
		val, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		return !toBool(val), nil
	}
	return p.parseCmp()
}

func (p *parser) parseCmp() (any, error) {
	left, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	p.skipSpaces()
	for {
		var op string
		switch {
		case p.consume(">="):
			op = ">="
		case p.consume("<="):
			op = "<="
		case p.consume("=="):
			op = "=="
		case p.consume("!="):
			op = "!="
		case p.consume(">"):
			op = ">"
		case p.consume("<"):
			op = "<"
		default:
			return left, nil
		}
		right, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		res, err := p.compare(op, left, right)
		if err != nil {
			return nil, err
		}
		left = res
	}
}

func (p *parser) parsePrimary() (any, error) {
	p.skipSpaces()
	c := p.peek()
	switch c {
	case '(':
		p.pos++
		val, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		p.skipSpaces()
		if !p.consume(")") {
			return nil, fmt.Errorf("expected ')' at pos %d", p.pos)
		}
		return val, nil
	case '"', '\'':
		return p.parseString()
	}
	if isDigit(c) {
		return p.parseNumber()
	}
	if isAlpha(c) {
		return p.parseIdentOrFunc()
	}
	return nil, fmt.Errorf("unexpected %q at pos %d", c, p.pos)
}

// parseIdentOrFunc parses a bare identifier. It may be:
//   - true / false (boolean literals)
//   - len(...) (function call)
//   - context or context.path (context bag ref)
//   - inputs or inputs.path (inputs ref)
//
// Bare refs (context.x, inputs.x) are resolved immediately against the
// parser's bags so compare/len see the actual values.
func (p *parser) parseIdentOrFunc() (any, error) {
	start := p.pos
	for p.pos < len(p.src) && isAlpha(p.src[p.pos]) {
		p.pos++
	}
	name := p.src[start:p.pos]

	// Check for a dotted ref: context.*, inputs.*, or a foreach binding name.
	if name == "context" || name == "inputs" {
		ref := name
		for p.pos < len(p.src) && p.src[p.pos] == '.' {
			ref += "."
			p.pos++ // skip dot
			fieldStart := p.pos
			for p.pos < len(p.src) && (isAlpha(p.src[p.pos]) || isDigit(p.src[p.pos])) {
				p.pos++
			}
			ref += p.src[fieldStart:p.pos]
		}
		return p.resolveRef(ref), nil
	}
	// Check if this is a foreach item binding name (e.g. "card" in "card.kind").
	if p.items != nil {
		if _, ok := p.items[name]; ok {
			ref := name
			for p.pos < len(p.src) && p.src[p.pos] == '.' {
				ref += "."
				p.pos++ // skip dot
				fieldStart := p.pos
				for p.pos < len(p.src) && (isAlpha(p.src[p.pos]) || isDigit(p.src[p.pos])) {
					p.pos++
				}
				ref += p.src[fieldStart:p.pos]
			}
			return lookup(ref, p.items), nil
		}
	}

	p.skipSpaces()
	if p.consume("(") {
		// Parse comma-separated or whitespace-separated arguments (each a
		// primary expression). Comma is conventional but whitespace is tolerated
		// so `contains(context.labels "bug")` reads naturally.
		var args []any
		for {
			p.skipSpaces()
			if p.peek() == ')' {
				p.pos++
				break
			}
			arg, err := p.parsePrimary()
			if err != nil {
				return nil, err
			}
			args = append(args, arg)
			p.skipSpaces()
			if p.consume(")") {
				break
			}
			if p.consume(",") {
				continue
			}
			if p.pos >= len(p.src) {
				return nil, fmt.Errorf("expected ')' after %s( at pos %d", name, p.pos)
			}
			// Not a comma and not ')': whitespace-separated next argument.
			continue
		}
		switch name {
		case "len":
			if len(args) != 1 {
				return nil, fmt.Errorf("len takes 1 argument, got %d", len(args))
			}
			return lengthOf(args[0]), nil
		case "contains":
			if len(args) != 2 {
				return nil, fmt.Errorf("contains takes 2 arguments, got %d", len(args))
			}
			return p.contains(args[0], args[1]), nil
		default:
			return nil, fmt.Errorf("unknown function %q", name)
		}
	}
	switch name {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return nil, fmt.Errorf("unexpected identifier %q (did you mean a quoted ref?)", name)
}

func (p *parser) parseString() (any, error) {
	quote := p.src[p.pos]
	p.pos++
	start := p.pos
	for p.pos < len(p.src) && p.src[p.pos] != quote {
		p.pos++
	}
	if p.pos >= len(p.src) {
		return nil, fmt.Errorf("unterminated string at pos %d", start)
	}
	s := p.src[start:p.pos]
	p.pos++ // skip closing quote
	// A string that is a dotted path (e.g. "context.outdated") resolves to the
	// referenced context/inputs value; otherwise it's a literal string.
	return p.resolveRef(s), nil
}

func (p *parser) resolveRef(path string) any {
	if strings.HasPrefix(path, "context.") || path == "context" {
		return lookup(strings.TrimPrefix(path, "context."), p.ctx)
	}
	if strings.HasPrefix(path, "inputs.") || path == "inputs" {
		return lookup(strings.TrimPrefix(path, "inputs."), p.inputs)
	}
	return path // literal string
}

func lookup(key string, m map[string]any) any {
	if key == "" {
		return m
	}
	parts := strings.Split(key, ".")
	var cur any = m
	for _, part := range parts {
		next, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = next[part]
	}
	return cur
}

func (p *parser) parseNumber() (any, error) {
	start := p.pos
	for p.pos < len(p.src) && (isDigit(p.src[p.pos]) || p.src[p.pos] == '.') {
		p.pos++
	}
	s := p.src[start:p.pos]
	if strings.Contains(s, ".") {
		f, err := strconv.ParseFloat(s, 64)
		return f, err
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err
}

// consume checks if the next chars match s and advances past them.
func (p *parser) consume(s string) bool {
	if strings.HasPrefix(p.src[p.pos:], s) {
		p.pos += len(s)
		return true
	}
	return false
}

// contains reports whether the value on the right is contained in the value on
// the left. For strings it is a case-insensitive substring match; for a slice
// it is membership (element equality); for a map it is key presence. String
// refs (context.*, inputs.*, foreach item refs) are resolved against the
// parser's bags before matching, so `contains(.card.labels "bug")` inspects the
// actual labels list rather than a literal path.
func (p *parser) contains(container, needle any) bool {
	cont := p.resolveRefValue(container)
	ndl := p.resolveRefValue(needle)
	switch c := cont.(type) {
	case string:
		return strings.Contains(strings.ToLower(c), strings.ToLower(toStr(ndl)))
	case []any:
		for _, el := range c {
			if equalVal(el, ndl) {
				return true
			}
		}
		return false
	case map[string]any:
		_, ok := c[toStr(ndl)]
		return ok
	}
	return false
}

// resolveRefValue resolves a value if it is a bare path string (context.*,
// inputs.*) or a refValue; otherwise returns it unchanged.
func (p *parser) resolveRefValue(v any) any {
	if s, ok := v.(refValue); ok {
		return p.resolveRef(string(s))
	}
	if s, ok := v.(string); ok {
		if strings.HasPrefix(s, "context.") || strings.HasPrefix(s, "inputs.") {
			return p.resolveRef(s)
		}
		// A string that names a foreach item binding resolves to the item.
		if p.items != nil {
			if _, isItem := p.items[s]; isItem {
				return p.items[s]
			}
		}
	}
	return v
}

// toStr coerces a value to a string for membership/substring comparison.
func toStr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", x)
	}
}

// compare evaluates a binary comparison, resolving string refs against the
// parser's context/inputs bags.
func (p *parser) compare(op string, left, right any) (bool, error) {
	l := left
	r := right
	if s, ok := l.(refValue); ok {
		l = p.resolveRef(string(s))
	}
	if s, ok := r.(refValue); ok {
		r = p.resolveRef(string(s))
	}
	switch op {
	case "==":
		return equalVal(l, r), nil
	case "!=":
		return !equalVal(l, r), nil
	case ">", "<", ">=", "<=":
		return numCompare(op, l, r)
	}
	return false, fmt.Errorf("unknown operator %q", op)
}

// refValue marks a string that should be resolved as a context/inputs path at
// compare time. parseString returns literal strings directly; parsePrimary
// wraps path-like strings in refValue so compare can resolve them with the
// parser's bags. (We keep it simple: parseString already resolves, so refValue
// is only used if a future path needs deferred resolution.)

type refValue string

// --- value helpers ---

func toBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case int64:
		return x != 0
	case float64:
		return x != 0
	case string:
		return x != "" && x != "false" && x != "0"
	case nil:
		return false
	}
	return true
}

func lengthOf(v any) int64 {
	switch x := v.(type) {
	case string:
		return int64(len(x))
	case []any:
		return int64(len(x))
	case map[string]any:
		return int64(len(x))
	case nil:
		return 0
	}
	return 0
}

// equalVal compares two values for equality, coercing numeric types.
func equalVal(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if na, ok := toFloat(a); ok {
		if nb, ok := toFloat(b); ok {
			return na == nb
		}
	}
	return fmt.Sprintf("%v", a) == fmt.Sprintf("%v", b)
}

func numCompare(op string, a, b any) (bool, error) {
	fa, oka := toFloat(a)
	fb, okb := toFloat(b)
	if !oka || !okb {
		return false, fmt.Errorf("cannot compare non-numeric values with %q", op)
	}
	switch op {
	case ">":
		return fa > fb, nil
	case "<":
		return fa < fb, nil
	case ">=":
		return fa >= fb, nil
	case "<=":
		return fa <= fb, nil
	}
	return false, fmt.Errorf("unknown numeric operator %q", op)
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case int64:
		return float64(x), true
	case float64:
		return x, true
	case int:
		return float64(x), true
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	}
	return 0, false
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }
func isAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

// templateFuncs is the sandboxed func map for prompt template rendering.
var templateFuncs = template.FuncMap{
	"len":     func(v any) int { return int(lengthOf(v)) },
	"lower":   strings.ToLower,
	"upper":   strings.ToUpper,
	"join":    strings.Join,
	"default": defaultValue,
	// contains reports substring membership (strings) or element membership
	// (slices/maps). Mirrors the expression-language `contains` so templates can
	// branch on a foreach item's fields, e.g. {{ if contains .card.labels "help" }}.
	"contains": func(container, needle any) bool {
		switch c := container.(type) {
		case string:
			return strings.Contains(strings.ToLower(c), strings.ToLower(toStr(needle)))
		case []any:
			for _, el := range c {
				if equalVal(el, needle) {
					return true
				}
			}
		case map[string]any:
			_, ok := c[toStr(needle)]
			return ok
		}
		return false
	},
}

// defaultValue returns dflt if v is nil or empty, otherwise v.
// In Go template pipe syntax `{{ .x | default "fallback" }}`, the piped value
// becomes the LAST argument, so the signature is (dflt, v).
func defaultValue(dflt any, v any) any {
	if v == nil {
		return dflt
	}
	switch val := v.(type) {
	case string:
		if val == "" {
			return dflt
		}
	case []any:
		if len(val) == 0 {
			return dflt
		}
	case map[string]any:
		if len(val) == 0 {
			return dflt
		}
	}
	return v
}

// userHomeDir wraps os.UserHomeDir for testability.
func userHomeDir() (string, error) { return os.UserHomeDir() }

// osTempDir wraps os.TempDir for testability.
func osTempDir() string { return os.TempDir() }

// joinPath wraps filepath.Join for testability.
func joinPath(parts ...string) string { return filepath.Join(parts...) }
