package symbolextractor

import (
	"unicode"
)

// javascript.go uses the common Symbol and Position types from common.go

// JSParser maintains parsing state for JavaScript
type JSParser struct {
	runes   []rune
	pos     int
	line    int
	col     int
	current *Symbol
	root    *Symbol
}

// BuildJavascriptSymbolTree builds a hierarchical symbol tree from JavaScript source
func BuildJavascriptSymbolTree(source []rune) *Symbol {
	p := &JSParser{
		runes: source,
		pos:   0,
		line:  1,
		col:   1,
		root: &Symbol{
			Name:     "root",
			Type:     SymbolModule,
			Language: LangJavaScript,
			Position: Position{Line: 1, Column: 1},
			Children: []*Symbol{},
		},
	}
	p.current = p.root
	p.parse()

	// Set language for entire tree
	p.root.SetLanguage(LangJavaScript)

	return p.root
}

func (p *JSParser) parse() {
	for p.pos < len(p.runes) {
		p.skipWhitespaceAndComments()
		if p.pos >= len(p.runes) {
			break
		}

		if p.matchKeyword("function") {
			p.parseFunction()
		} else if p.matchKeyword("class") {
			p.parseClass()
		} else if p.matchKeyword("const") || p.matchKeyword("let") || p.matchKeyword("var") {
			p.parseVariable()
		} else {
			p.advance()
		}
	}
}

func (p *JSParser) parseFunction() {
	startPos := p.currentPosition()
	p.consumeKeyword("function")
	p.skipWhitespace()

	// Get function name
	name := p.parseIdentifier()
	if name == "" {
		name = "<anonymous>"
	}

	// Skip parameters
	p.skipWhitespace()
	if p.peek() == '(' {
		p.skipBalanced('(', ')')
	}

	p.skipWhitespace()

	// Parse function body
	if p.peek() == '{' {
		symbol := &Symbol{
			Name:     name,
			Type:     SymbolFunction,
			Position: startPos,
			Children: []*Symbol{},
			Parent:   p.current,
		}
		p.current.Children = append(p.current.Children, symbol)

		// Enter new scope
		prevCurrent := p.current
		p.current = symbol

		p.parseBlock()

		// Exit scope
		symbol.EndPos = p.currentPosition()
		p.current = prevCurrent
	}
}

func (p *JSParser) parseClass() {
	startPos := p.currentPosition()
	p.consumeKeyword("class")
	p.skipWhitespace()

	// Get class name
	name := p.parseIdentifier()
	p.skipWhitespace()

	// Skip extends clause if present
	if p.matchKeyword("extends") {
		p.consumeKeyword("extends")
		p.skipWhitespace()
		p.parseIdentifier()
		p.skipWhitespace()
	}

	if p.peek() == '{' {
		symbol := &Symbol{
			Name:     name,
			Type:     SymbolClass,
			Position: startPos,
			Children: []*Symbol{},
			Parent:   p.current,
		}
		p.current.Children = append(p.current.Children, symbol)

		// Enter class scope
		prevCurrent := p.current
		p.current = symbol

		p.advance() // consume '{'
		p.parseClassBody()

		// Exit scope
		symbol.EndPos = p.currentPosition()
		p.current = prevCurrent
	}
}

func (p *JSParser) parseClassBody() {
	for p.pos < len(p.runes) {
		p.skipWhitespaceAndComments()
		if p.pos >= len(p.runes) || p.peek() == '}' {
			if p.peek() == '}' {
				p.advance()
			}
			break
		}

		startPos := p.currentPosition()

		// Check for static, async, get, set modifiers
		isStatic := false
		if p.matchKeyword("static") {
			isStatic = true
			p.consumeKeyword("static")
			p.skipWhitespace()
		}

		isAsync := false
		if p.matchKeyword("async") {
			isAsync = true
			p.consumeKeyword("async")
			p.skipWhitespace()
		}

		// Parse method name
		methodName := p.parseIdentifier()
		if methodName == "" {
			// Handle constructor or other special cases
			if p.peek() == '}' {
				break
			}
			p.advance()
			continue
		}

		p.skipWhitespace()

		// Check if it's a method
		if p.peek() == '(' {
			p.skipBalanced('(', ')')
			p.skipWhitespace()

			if p.peek() == '{' {
				prefix := ""
				if isStatic {
					prefix = "static "
				}
				if isAsync {
					prefix += "async "
				}

				symbol := &Symbol{
					Name:     prefix + methodName,
					Type:     SymbolMethod,
					Position: startPos,
					Children: []*Symbol{},
					Parent:   p.current,
				}
				p.current.Children = append(p.current.Children, symbol)

				// Enter method scope
				prevCurrent := p.current
				p.current = symbol

				p.parseBlock()

				// Exit scope
				symbol.EndPos = p.currentPosition()
				p.current = prevCurrent
			}
		} else {
			// Skip property definitions
			p.skipToStatementEnd()
		}
	}
}

func (p *JSParser) parseVariable() {
	startPos := p.currentPosition()
	varType := ""

	if p.matchKeyword("const") {
		varType = "const"
		p.consumeKeyword("const")
	} else if p.matchKeyword("let") {
		varType = "let"
		p.consumeKeyword("let")
	} else if p.matchKeyword("var") {
		varType = "var"
		p.consumeKeyword("var")
	}

	p.skipWhitespace()

	// Parse variable name
	name := p.parseIdentifier()
	if name == "" {
		// Handle destructuring or other patterns - just skip for now
		p.skipToStatementEnd()
		return
	}

	p.skipWhitespace()

	// Check for arrow function
	if p.peek() == '=' {
		p.advance()
		p.skipWhitespace()

		// Check for arrow function
		if p.isArrowFunction() {
			symbol := &Symbol{
				Name:     name,
				Type:     SymbolArrowFunction,
				Position: startPos,
				Children: []*Symbol{},
				Parent:   p.current,
			}
			p.current.Children = append(p.current.Children, symbol)

			// Enter arrow function scope
			prevCurrent := p.current
			p.current = symbol

			p.parseArrowFunction()

			// Exit scope
			symbol.EndPos = p.currentPosition()
			p.current = prevCurrent
		} else {
			// Regular variable
			symbol := &Symbol{
				Name:     varType + " " + name,
				Type:     SymbolVariable,
				Position: startPos,
				Parent:   p.current,
			}
			p.current.Children = append(p.current.Children, symbol)

			// Skip to end of statement
			p.skipToStatementEnd()
			symbol.EndPos = p.currentPosition()
		}
	} else {
		// Variable without initialization
		symbol := &Symbol{
			Name:     varType + " " + name,
			Type:     SymbolVariable,
			Position: startPos,
			Parent:   p.current,
		}
		p.current.Children = append(p.current.Children, symbol)
		p.skipToStatementEnd()
		symbol.EndPos = p.currentPosition()
	}
}

func (p *JSParser) isArrowFunction() bool {
	saved := p.save()
	defer p.restore(saved)

	// Check for async
	if p.matchKeyword("async") {
		p.consumeKeyword("async")
		p.skipWhitespace()
	}

	// Check for parameter list or single parameter
	if p.peek() == '(' {
		p.skipBalanced('(', ')')
		p.skipWhitespace()
		return p.peek() == '=' && p.peekNext() == '>'
	}

	// Check for single parameter without parens
	if p.isIdentifierStart(p.peek()) {
		p.parseIdentifier()
		p.skipWhitespace()
		return p.peek() == '=' && p.peekNext() == '>'
	}

	return false
}

func (p *JSParser) parseArrowFunction() {
	// Handle async
	if p.matchKeyword("async") {
		p.consumeKeyword("async")
		p.skipWhitespace()
	}

	// Parse parameters
	if p.peek() == '(' {
		p.skipBalanced('(', ')')
	} else if p.isIdentifierStart(p.peek()) {
		p.parseIdentifier()
	}

	p.skipWhitespace()

	// Consume =>
	if p.peek() == '=' && p.peekNext() == '>' {
		p.advance()
		p.advance()
	}

	p.skipWhitespace()

	// Parse body
	if p.peek() == '{' {
		p.parseBlock()
	} else {
		// Expression body - skip to end of expression
		p.skipExpression()
	}
}

func (p *JSParser) parseBlock() {
	if p.peek() != '{' {
		return
	}
	p.advance() // consume '{'

	for p.pos < len(p.runes) {
		p.skipWhitespaceAndComments()
		if p.pos >= len(p.runes) || p.peek() == '}' {
			if p.peek() == '}' {
				p.advance()
			}
			break
		}

		// Parse nested statements
		if p.matchKeyword("function") {
			p.parseFunction()
		} else if p.matchKeyword("const") || p.matchKeyword("let") || p.matchKeyword("var") {
			p.parseVariable()
		} else {
			// Skip other statements
			p.skipToNextStatement()
		}
	}
}

// Helper methods

func (p *JSParser) peek() rune {
	if p.pos >= len(p.runes) {
		return 0
	}
	return p.runes[p.pos]
}

func (p *JSParser) peekNext() rune {
	if p.pos+1 >= len(p.runes) {
		return 0
	}
	return p.runes[p.pos+1]
}

func (p *JSParser) advance() {
	if p.pos < len(p.runes) {
		if p.runes[p.pos] == '\n' {
			p.line++
			p.col = 1
		} else {
			p.col++
		}
		p.pos++
	}
}

func (p *JSParser) skipWhitespace() {
	for p.pos < len(p.runes) && unicode.IsSpace(p.runes[p.pos]) {
		p.advance()
	}
}

func (p *JSParser) skipWhitespaceAndComments() {
	for p.pos < len(p.runes) {
		p.skipWhitespace()

		// Skip single-line comments
		if p.peek() == '/' && p.peekNext() == '/' {
			for p.pos < len(p.runes) && p.peek() != '\n' {
				p.advance()
			}
			continue
		}

		// Skip multi-line comments
		if p.peek() == '/' && p.peekNext() == '*' {
			p.advance() // /
			p.advance() // *
			for p.pos < len(p.runes)-1 {
				if p.peek() == '*' && p.peekNext() == '/' {
					p.advance() // *
					p.advance() // /
					break
				}
				p.advance()
			}
			continue
		}

		break
	}
}

func (p *JSParser) matchKeyword(keyword string) bool {
	if p.pos+len(keyword) > len(p.runes) {
		return false
	}

	for i, r := range keyword {
		if p.runes[p.pos+i] != r {
			return false
		}
	}

	// Ensure it's not part of a larger identifier
	nextPos := p.pos + len(keyword)
	if nextPos < len(p.runes) && p.isIdentifierContinue(p.runes[nextPos]) {
		return false
	}

	return true
}

func (p *JSParser) consumeKeyword(keyword string) {
	for range keyword {
		p.advance()
	}
}

func (p *JSParser) parseIdentifier() string {
	if !p.isIdentifierStart(p.peek()) {
		return ""
	}

	start := p.pos
	for p.pos < len(p.runes) && p.isIdentifierContinue(p.peek()) {
		p.advance()
	}

	return string(p.runes[start:p.pos])
}

func (p *JSParser) isIdentifierStart(r rune) bool {
	return unicode.IsLetter(r) || r == '_' || r == '$'
}

func (p *JSParser) isIdentifierContinue(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$'
}

func (p *JSParser) skipBalanced(open, close rune) {
	if p.peek() != open {
		return
	}

	p.advance() // consume opening
	depth := 1

	for p.pos < len(p.runes) && depth > 0 {
		// Skip strings to avoid counting quotes inside them
		if p.peek() == '"' || p.peek() == '\'' || p.peek() == '`' {
			p.skipString(p.peek())
		} else if p.peek() == open {
			depth++
			p.advance()
		} else if p.peek() == close {
			depth--
			p.advance()
		} else {
			p.advance()
		}
	}
}

func (p *JSParser) skipString(quote rune) {
	p.advance() // consume opening quote
	for p.pos < len(p.runes) {
		if p.peek() == '\\' {
			p.advance() // skip escape
			if p.pos < len(p.runes) {
				p.advance() // skip escaped char
			}
		} else if p.peek() == quote {
			p.advance() // consume closing quote
			break
		} else {
			p.advance()
		}
	}
}

func (p *JSParser) skipExpression() {
	depth := 0
	for p.pos < len(p.runes) {
		// Handle strings
		if p.peek() == '"' || p.peek() == '\'' || p.peek() == '`' {
			p.skipString(p.peek())
			continue
		}

		// Handle brackets
		if p.peek() == '(' || p.peek() == '{' || p.peek() == '[' {
			depth++
		} else if p.peek() == ')' || p.peek() == '}' || p.peek() == ']' {
			if depth > 0 {
				depth--
			} else {
				break // Hit a closing bracket that's not ours
			}
		} else if depth == 0 && (p.peek() == ';' || p.peek() == ',' || p.peek() == '\n') {
			if p.peek() == ';' {
				p.advance()
			}
			break
		}
		p.advance()
	}
}

func (p *JSParser) skipToStatementEnd() {
	depth := 0
	for p.pos < len(p.runes) {
		// Handle strings
		if p.peek() == '"' || p.peek() == '\'' || p.peek() == '`' {
			p.skipString(p.peek())
			continue
		}

		if p.peek() == '{' || p.peek() == '(' || p.peek() == '[' {
			depth++
		} else if p.peek() == '}' || p.peek() == ')' || p.peek() == ']' {
			if depth > 0 {
				depth--
			} else if p.peek() == '}' {
				break // End of containing block
			}
		} else if depth == 0 && (p.peek() == ';' || p.peek() == '\n') {
			p.advance()
			break
		}
		p.advance()
	}
}

func (p *JSParser) skipToNextStatement() {
	// Skip current token/keyword
	if p.isIdentifierStart(p.peek()) {
		p.parseIdentifier()
	} else {
		p.advance()
	}

	// Then skip to end of statement
	p.skipToStatementEnd()
}

func (p *JSParser) currentPosition() Position {
	return Position{Line: p.line, Column: p.col}
}

type parserState struct {
	pos  int
	line int
	col  int
}

func (p *JSParser) save() parserState {
	return parserState{
		pos:  p.pos,
		line: p.line,
		col:  p.col,
	}
}

func (p *JSParser) restore(state parserState) {
	p.pos = state.pos
	p.line = state.line
	p.col = state.col
}
