package symbolextractor

import (
	"strings"
	"unicode"
)

// typescript.go uses the common Symbol and Position types from common.go

// TSParser maintains parsing state for TypeScript
type TSParser struct {
	runes   []rune
	pos     int
	line    int
	col     int
	current *Symbol
	root    *Symbol
	isTS    bool // Flag to indicate TypeScript mode
}

// BuildTypescriptSymbolTree builds a hierarchical symbol tree from JavaScript/TypeScript source
func BuildTypescriptSymbolTree(source []rune) *Symbol {
	p := &TSParser{
		runes: source,
		pos:   0,
		line:  1,
		col:   1,
		isTS:  true, // Assume TypeScript by default, will work for JS too
		root: &Symbol{
			Name:     "root",
			Type:     SymbolModule,
			Language: LangTypeScript,
			Position: Position{Line: 1, Column: 1},
			Children: []*Symbol{},
		},
	}
	p.current = p.root
	p.parse()

	// Set language for entire tree
	p.root.SetLanguage(LangTypeScript)

	return p.root
}

func (p *TSParser) parse() {
	for p.pos < len(p.runes) {
		p.skipWhitespaceAndComments()
		if p.pos >= len(p.runes) {
			break
		}

		// Check for decorators (TypeScript)
		if p.peek() == '@' {
			p.skipDecorator()
			p.skipWhitespaceAndComments()
		}

		// Parse various constructs
		modifiers := p.parseModifiers()

		if p.matchKeyword("function") {
			p.parseFunctionWithModifiers(modifiers)
		} else if p.matchKeyword("class") {
			p.parseClassWithModifiers(modifiers)
		} else if p.matchKeyword("interface") {
			p.parseInterface()
		} else if p.matchKeyword("type") {
			p.parseTypeAlias()
		} else if p.matchKeyword("enum") {
			p.parseEnum()
		} else if p.matchKeyword("namespace") || p.matchKeyword("module") {
			p.parseNamespace()
		} else if p.matchKeyword("const") || p.matchKeyword("let") || p.matchKeyword("var") {
			p.parseVariable()
		} else if len(modifiers) > 0 {
			// Had modifiers but no recognized keyword after
			p.skipToNextStatement()
		} else {
			p.advance()
		}
	}
}

func (p *TSParser) parseModifiers() []string {
	modifiers := []string{}

	for {
		if p.matchKeyword("export") {
			modifiers = append(modifiers, "export")
			p.consumeKeyword("export")
			p.skipWhitespace()
		} else if p.matchKeyword("declare") {
			modifiers = append(modifiers, "declare")
			p.consumeKeyword("declare")
			p.skipWhitespace()
		} else if p.matchKeyword("abstract") {
			modifiers = append(modifiers, "abstract")
			p.consumeKeyword("abstract")
			p.skipWhitespace()
		} else if p.matchKeyword("async") {
			modifiers = append(modifiers, "async")
			p.consumeKeyword("async")
			p.skipWhitespace()
		} else {
			break
		}
	}

	return modifiers
}

func (p *TSParser) skipDecorator() {
	if p.peek() != '@' {
		return
	}
	p.advance()         // skip @
	p.parseIdentifier() // decorator name

	// Skip decorator arguments if present
	p.skipWhitespace()
	if p.peek() == '(' {
		p.skipBalanced('(', ')')
	}
}

func (p *TSParser) parseFunctionWithModifiers(modifiers []string) {
	startPos := p.currentPosition()
	p.consumeKeyword("function")
	p.skipWhitespace()

	// Get function name
	name := p.parseIdentifier()
	if name == "" {
		name = "<anonymous>"
	}

	// Parse type parameters (generics)
	p.skipWhitespace()
	typeParams := ""
	if p.peek() == '<' {
		typeParams = p.parseTypeParameters()
	}

	// Skip parameters
	p.skipWhitespace()
	if p.peek() == '(' {
		p.skipBalanced('(', ')')
	}

	// Parse return type
	p.skipWhitespace()
	returnType := ""
	if p.peek() == ':' {
		returnType = p.parseTypeAnnotation()
	}

	p.skipWhitespace()

	// Parse function body
	if p.peek() == '{' {
		fullName := name
		if typeParams != "" {
			fullName += typeParams
		}

		symbol := &Symbol{
			Name:      fullName,
			Type:      SymbolFunction,
			Position:  startPos,
			Children:  []*Symbol{},
			Parent:    p.current,
			TypeInfo:  returnType,
			Modifiers: modifiers,
		}
		p.current.Children = append(p.current.Children, symbol)

		prevCurrent := p.current
		p.current = symbol
		p.parseBlock()
		symbol.EndPos = p.currentPosition()
		p.current = prevCurrent
	}
}

func (p *TSParser) parseClassWithModifiers(modifiers []string) {
	startPos := p.currentPosition()
	p.consumeKeyword("class")
	p.skipWhitespace()

	// Get class name
	name := p.parseIdentifier()

	// Parse type parameters
	p.skipWhitespace()
	if p.peek() == '<' {
		name += p.parseTypeParameters()
	}

	p.skipWhitespace()

	// Skip extends/implements clauses
	if p.matchKeyword("extends") {
		p.consumeKeyword("extends")
		p.skipWhitespace()
		p.skipType()
		p.skipWhitespace()
	}

	if p.matchKeyword("implements") {
		p.consumeKeyword("implements")
		p.skipWhitespace()
		p.skipType()
		for p.peek() == ',' {
			p.advance()
			p.skipWhitespace()
			p.skipType()
			p.skipWhitespace()
		}
	}

	if p.peek() == '{' {
		symbol := &Symbol{
			Name:      name,
			Type:      SymbolClass,
			Position:  startPos,
			Children:  []*Symbol{},
			Parent:    p.current,
			Modifiers: modifiers,
		}
		p.current.Children = append(p.current.Children, symbol)

		prevCurrent := p.current
		p.current = symbol
		p.advance() // consume '{'
		p.parseClassBody()
		symbol.EndPos = p.currentPosition()
		p.current = prevCurrent
	}
}

func (p *TSParser) parseInterface() {
	startPos := p.currentPosition()
	p.consumeKeyword("interface")
	p.skipWhitespace()

	// Get interface name
	name := p.parseIdentifier()

	// Parse type parameters
	p.skipWhitespace()
	if p.peek() == '<' {
		name += p.parseTypeParameters()
	}

	p.skipWhitespace()

	// Skip extends clause
	if p.matchKeyword("extends") {
		p.consumeKeyword("extends")
		p.skipWhitespace()
		p.skipType()
		for p.peek() == ',' {
			p.advance()
			p.skipWhitespace()
			p.skipType()
		}
		p.skipWhitespace()
	}

	if p.peek() == '{' {
		symbol := &Symbol{
			Name:     name,
			Type:     SymbolInterface,
			Position: startPos,
			Children: []*Symbol{},
			Parent:   p.current,
		}
		p.current.Children = append(p.current.Children, symbol)

		prevCurrent := p.current
		p.current = symbol
		p.advance() // consume '{'
		p.parseInterfaceBody()
		symbol.EndPos = p.currentPosition()
		p.current = prevCurrent
	}
}

func (p *TSParser) parseInterfaceBody() {
	for p.pos < len(p.runes) {
		p.skipWhitespaceAndComments()
		if p.pos >= len(p.runes) || p.peek() == '}' {
			if p.peek() == '}' {
				p.advance()
			}
			break
		}

		startPos := p.currentPosition()

		// Check for readonly modifier
		isReadonly := false
		if p.matchKeyword("readonly") {
			isReadonly = true
			p.consumeKeyword("readonly")
			p.skipWhitespace()
		}

		// Parse property/method name
		propName := ""
		if p.peek() == '[' {
			// Index signature
			p.skipBalanced('[', ']')
			propName = "[index]"
		} else {
			propName = p.parseIdentifier()
			if propName == "" {
				p.advance()
				continue
			}
		}

		p.skipWhitespace()

		// Check if optional
		if p.peek() == '?' {
			propName += "?"
			p.advance()
			p.skipWhitespace()
		}

		// Check if it's a method or property
		if p.peek() == '(' || p.peek() == '<' {
			// Method signature
			if p.peek() == '<' {
				p.skipTypeParameters()
				p.skipWhitespace()
			}
			p.skipBalanced('(', ')')
			p.skipWhitespace()

			returnType := ""
			if p.peek() == ':' {
				returnType = p.parseTypeAnnotation()
			}

			modifiers := []string{}
			if isReadonly {
				modifiers = append(modifiers, "readonly")
			}

			symbol := &Symbol{
				Name:      propName,
				Type:      SymbolMethod,
				Position:  startPos,
				TypeInfo:  returnType,
				Parent:    p.current,
				Modifiers: modifiers,
			}
			p.current.Children = append(p.current.Children, symbol)
		} else if p.peek() == ':' {
			// Property signature
			typeInfo := p.parseTypeAnnotation()

			modifiers := []string{}
			if isReadonly {
				modifiers = append(modifiers, "readonly")
			}

			symbol := &Symbol{
				Name:      propName,
				Type:      SymbolProperty,
				Position:  startPos,
				TypeInfo:  typeInfo,
				Parent:    p.current,
				Modifiers: modifiers,
			}
			p.current.Children = append(p.current.Children, symbol)
		}

		// Skip to next member
		for p.pos < len(p.runes) && p.peek() != ';' && p.peek() != ',' && p.peek() != '}' && p.peek() != '\n' {
			p.advance()
		}
		if p.peek() == ';' || p.peek() == ',' {
			p.advance()
		}
	}
}

func (p *TSParser) parseTypeAlias() {
	startPos := p.currentPosition()
	p.consumeKeyword("type")
	p.skipWhitespace()

	// Get type name
	name := p.parseIdentifier()

	// Parse type parameters
	p.skipWhitespace()
	if p.peek() == '<' {
		name += p.parseTypeParameters()
	}

	p.skipWhitespace()

	// Parse type definition
	typeInfo := ""
	if p.peek() == '=' {
		p.advance()
		p.skipWhitespace()
		typeInfo = p.captureType()
	}

	symbol := &Symbol{
		Name:     name,
		Type:     SymbolTypeAlias,
		Position: startPos,
		TypeInfo: typeInfo,
		Parent:   p.current,
		Children: []*Symbol{},
	}
	p.current.Children = append(p.current.Children, symbol)

	p.skipToStatementEnd()
	symbol.EndPos = p.currentPosition()
}

func (p *TSParser) parseEnum() {
	startPos := p.currentPosition()
	p.consumeKeyword("enum")
	p.skipWhitespace()

	// Get enum name
	name := p.parseIdentifier()
	p.skipWhitespace()

	if p.peek() == '{' {
		symbol := &Symbol{
			Name:     name,
			Type:     SymbolEnum,
			Position: startPos,
			Children: []*Symbol{},
			Parent:   p.current,
		}
		p.current.Children = append(p.current.Children, symbol)

		prevCurrent := p.current
		p.current = symbol
		p.advance() // consume '{'
		p.parseEnumBody()
		symbol.EndPos = p.currentPosition()
		p.current = prevCurrent
	}
}

func (p *TSParser) parseEnumBody() {
	for p.pos < len(p.runes) {
		p.skipWhitespaceAndComments()
		if p.pos >= len(p.runes) || p.peek() == '}' {
			if p.peek() == '}' {
				p.advance()
			}
			break
		}

		// Parse enum member
		memberName := p.parseIdentifier()
		if memberName == "" {
			p.advance()
			continue
		}

		p.skipWhitespace()

		// Skip value if present
		if p.peek() == '=' {
			p.advance()
			p.skipWhitespace()
			p.skipExpression()
		}

		// Skip comma
		if p.peek() == ',' {
			p.advance()
		}
	}
}

func (p *TSParser) parseNamespace() {
	startPos := p.currentPosition()

	p.skipWhitespace()

	// Get namespace name
	name := p.parseIdentifier()
	p.skipWhitespace()

	if p.peek() == '{' {
		symbol := &Symbol{
			Name:     name,
			Type:     SymbolNamespace,
			Position: startPos,
			Children: []*Symbol{},
			Parent:   p.current,
		}
		p.current.Children = append(p.current.Children, symbol)

		prevCurrent := p.current
		p.current = symbol
		p.advance() // consume '{'

		// Parse namespace body (recursively parse content)
		for p.pos < len(p.runes) {
			p.skipWhitespaceAndComments()
			if p.pos >= len(p.runes) || p.peek() == '}' {
				if p.peek() == '}' {
					p.advance()
				}
				break
			}

			// Recursively parse namespace content
			if p.matchKeyword("function") {
				p.parseFunction()
			} else if p.matchKeyword("class") {
				p.parseClass()
			} else if p.matchKeyword("interface") {
				p.parseInterface()
			} else if p.matchKeyword("type") {
				p.parseTypeAlias()
			} else if p.matchKeyword("enum") {
				p.parseEnum()
			} else if p.matchKeyword("const") || p.matchKeyword("let") || p.matchKeyword("var") {
				p.parseVariable()
			} else {
				p.advance()
			}
		}

		symbol.EndPos = p.currentPosition()
		p.current = prevCurrent
	}
}

func (p *TSParser) parseClassBody() {
	for p.pos < len(p.runes) {
		p.skipWhitespaceAndComments()
		if p.pos >= len(p.runes) || p.peek() == '}' {
			if p.peek() == '}' {
				p.advance()
			}
			break
		}

		// Check for decorators
		if p.peek() == '@' {
			p.skipDecorator()
			p.skipWhitespaceAndComments()
		}

		startPos := p.currentPosition()

		// Parse access modifiers
		modifiers := []string{}
		for {
			if p.matchKeyword("public") {
				modifiers = append(modifiers, "public")
				p.consumeKeyword("public")
				p.skipWhitespace()
			} else if p.matchKeyword("private") {
				modifiers = append(modifiers, "private")
				p.consumeKeyword("private")
				p.skipWhitespace()
			} else if p.matchKeyword("protected") {
				modifiers = append(modifiers, "protected")
				p.consumeKeyword("protected")
				p.skipWhitespace()
			} else if p.matchKeyword("static") {
				modifiers = append(modifiers, "static")
				p.consumeKeyword("static")
				p.skipWhitespace()
			} else if p.matchKeyword("readonly") {
				modifiers = append(modifiers, "readonly")
				p.consumeKeyword("readonly")
				p.skipWhitespace()
			} else if p.matchKeyword("async") {
				modifiers = append(modifiers, "async")
				p.consumeKeyword("async")
				p.skipWhitespace()
			} else if p.matchKeyword("get") {
				// Getter
				p.consumeKeyword("get")
				p.skipWhitespace()
				name := p.parseIdentifier()
				p.skipWhitespace()
				if p.peek() == '(' {
					p.skipBalanced('(', ')')
					p.skipWhitespace()

					returnType := ""
					if p.peek() == ':' {
						returnType = p.parseTypeAnnotation()
						p.skipWhitespace()
					}

					if p.peek() == '{' {
						symbol := &Symbol{
							Name:      "get " + name,
							Type:      SymbolGetter,
							Position:  startPos,
							Children:  []*Symbol{},
							Parent:    p.current,
							TypeInfo:  returnType,
							Modifiers: modifiers,
						}
						p.current.Children = append(p.current.Children, symbol)

						prevCurrent := p.current
						p.current = symbol
						p.parseBlock()
						symbol.EndPos = p.currentPosition()
						p.current = prevCurrent
					}
				}
				continue
			} else if p.matchKeyword("set") {
				// Setter
				p.consumeKeyword("set")
				p.skipWhitespace()
				name := p.parseIdentifier()
				p.skipWhitespace()
				if p.peek() == '(' {
					p.skipBalanced('(', ')')
					p.skipWhitespace()

					if p.peek() == '{' {
						symbol := &Symbol{
							Name:      "set " + name,
							Type:      SymbolSetter,
							Position:  startPos,
							Children:  []*Symbol{},
							Parent:    p.current,
							Modifiers: modifiers,
						}
						p.current.Children = append(p.current.Children, symbol)

						prevCurrent := p.current
						p.current = symbol
						p.parseBlock()
						symbol.EndPos = p.currentPosition()
						p.current = prevCurrent
					}
				}
				continue
			} else {
				break
			}
		}

		// Parse method/property name
		methodName := p.parseIdentifier()
		if methodName == "" {
			if p.peek() == '}' {
				break
			}
			p.advance()
			continue
		}

		p.skipWhitespace()

		// Check for optional property
		if p.peek() == '?' {
			methodName += "?"
			p.advance()
			p.skipWhitespace()
		}

		// Check if it's a method or property
		if p.peek() == '(' || p.peek() == '<' {
			// Method
			typeParams := ""
			if p.peek() == '<' {
				typeParams = p.parseTypeParameters()
				p.skipWhitespace()
			}

			p.skipBalanced('(', ')')
			p.skipWhitespace()

			returnType := ""
			if p.peek() == ':' {
				returnType = p.parseTypeAnnotation()
				p.skipWhitespace()
			}

			if p.peek() == '{' {
				fullName := methodName
				if typeParams != "" {
					fullName += typeParams
				}

				symbol := &Symbol{
					Name:      fullName,
					Type:      SymbolMethod,
					Position:  startPos,
					Children:  []*Symbol{},
					Parent:    p.current,
					TypeInfo:  returnType,
					Modifiers: modifiers,
				}
				p.current.Children = append(p.current.Children, symbol)

				prevCurrent := p.current
				p.current = symbol
				p.parseBlock()
				symbol.EndPos = p.currentPosition()
				p.current = prevCurrent
			}
		} else if p.peek() == ':' || p.peek() == '=' {
			// Property
			typeInfo := ""
			if p.peek() == ':' {
				typeInfo = p.parseTypeAnnotation()
				p.skipWhitespace()
			}

			symbol := &Symbol{
				Name:      methodName,
				Type:      SymbolProperty,
				Position:  startPos,
				TypeInfo:  typeInfo,
				Parent:    p.current,
				Modifiers: modifiers,
			}
			p.current.Children = append(p.current.Children, symbol)

			// Skip initializer if present
			if p.peek() == '=' {
				p.advance()
				p.skipExpression()
			}

			symbol.EndPos = p.currentPosition()
		} else {
			// Skip to next member
			p.skipToStatementEnd()
		}
	}
}

// TypeScript-specific parsing helpers

func (p *TSParser) parseTypeAnnotation() string {
	if p.peek() != ':' {
		return ""
	}
	p.advance() // consume ':'
	p.skipWhitespace()
	return p.captureType()
}

func (p *TSParser) parseTypeParameters() string {
	if p.peek() != '<' {
		return ""
	}

	start := p.pos
	p.skipBalanced('<', '>')
	return string(p.runes[start:p.pos])
}

func (p *TSParser) skipTypeParameters() {
	if p.peek() == '<' {
		p.skipBalanced('<', '>')
	}
}

func (p *TSParser) captureType() string {
	start := p.pos
	p.skipType()
	return strings.TrimSpace(string(p.runes[start:p.pos]))
}

func (p *TSParser) skipType() {
	depth := 0
	for p.pos < len(p.runes) {
		if p.peek() == '<' || p.peek() == '(' || p.peek() == '[' || p.peek() == '{' {
			depth++
		} else if p.peek() == '>' || p.peek() == ')' || p.peek() == ']' || p.peek() == '}' {
			if depth > 0 {
				depth--
			} else {
				break
			}
		} else if depth == 0 && (p.peek() == ';' || p.peek() == ',' || p.peek() == '\n') {
			break
		} else if depth == 0 && p.peek() == '=' && p.peekNext() != '>' {
			break // Stop at assignment (but not at =>)
		}
		p.advance()
	}
}

func (p *TSParser) parseFunction() {
	p.parseFunctionWithModifiers([]string{})
}

func (p *TSParser) parseClass() {
	p.parseClassWithModifiers([]string{})
}

func (p *TSParser) parseVariable() {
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
		p.skipToStatementEnd()
		return
	}

	p.skipWhitespace()

	// Parse type annotation if present
	typeInfo := ""
	if p.peek() == ':' {
		typeInfo = p.parseTypeAnnotation()
		p.skipWhitespace()
	}

	// Check for arrow function
	if p.peek() == '=' {
		p.advance()
		p.skipWhitespace()

		if p.isArrowFunction() {
			symbol := &Symbol{
				Name:     name,
				Type:     SymbolArrowFunction,
				Position: startPos,
				Children: []*Symbol{},
				Parent:   p.current,
				TypeInfo: typeInfo,
			}
			p.current.Children = append(p.current.Children, symbol)

			prevCurrent := p.current
			p.current = symbol
			p.parseArrowFunction()
			symbol.EndPos = p.currentPosition()
			p.current = prevCurrent
		} else {
			// Regular variable
			symbol := &Symbol{
				Name:     varType + " " + name,
				Type:     SymbolVariable,
				Position: startPos,
				Parent:   p.current,
				TypeInfo: typeInfo,
			}
			p.current.Children = append(p.current.Children, symbol)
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
			TypeInfo: typeInfo,
		}
		p.current.Children = append(p.current.Children, symbol)
		p.skipToStatementEnd()
		symbol.EndPos = p.currentPosition()
	}
}

func (p *TSParser) peek() rune {
	if p.pos >= len(p.runes) {
		return 0
	}
	return p.runes[p.pos]
}

func (p *TSParser) peekNext() rune {
	if p.pos+1 >= len(p.runes) {
		return 0
	}
	return p.runes[p.pos+1]
}

func (p *TSParser) advance() {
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

func (p *TSParser) skipWhitespace() {
	for p.pos < len(p.runes) && unicode.IsSpace(p.runes[p.pos]) {
		p.advance()
	}
}

func (p *TSParser) skipWhitespaceAndComments() {
	for p.pos < len(p.runes) {
		p.skipWhitespace()

		if p.peek() == '/' && p.peekNext() == '/' {
			for p.pos < len(p.runes) && p.peek() != '\n' {
				p.advance()
			}
			continue
		}

		if p.peek() == '/' && p.peekNext() == '*' {
			p.advance()
			p.advance()
			for p.pos < len(p.runes)-1 {
				if p.peek() == '*' && p.peekNext() == '/' {
					p.advance()
					p.advance()
					break
				}
				p.advance()
			}
			continue
		}

		break
	}
}

func (p *TSParser) matchKeyword(keyword string) bool {
	if p.pos+len(keyword) > len(p.runes) {
		return false
	}

	for i, r := range keyword {
		if p.runes[p.pos+i] != r {
			return false
		}
	}

	nextPos := p.pos + len(keyword)
	if nextPos < len(p.runes) && p.isIdentifierContinue(p.runes[nextPos]) {
		return false
	}

	return true
}

func (p *TSParser) consumeKeyword(keyword string) {
	for range keyword {
		p.advance()
	}
}

func (p *TSParser) parseIdentifier() string {
	if !p.isIdentifierStart(p.peek()) {
		return ""
	}

	start := p.pos
	for p.pos < len(p.runes) && p.isIdentifierContinue(p.peek()) {
		p.advance()
	}

	return string(p.runes[start:p.pos])
}

func (p *TSParser) isIdentifierStart(r rune) bool {
	return unicode.IsLetter(r) || r == '_' || r == '$'
}

func (p *TSParser) isIdentifierContinue(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$'
}

func (p *TSParser) skipBalanced(open, close rune) {
	if p.peek() != open {
		return
	}

	p.advance()
	depth := 1

	for p.pos < len(p.runes) && depth > 0 {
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

func (p *TSParser) skipString(quote rune) {
	p.advance()
	for p.pos < len(p.runes) {
		if p.peek() == '\\' {
			p.advance()
			if p.pos < len(p.runes) {
				p.advance()
			}
		} else if p.peek() == quote {
			p.advance()
			break
		} else {
			p.advance()
		}
	}
}

func (p *TSParser) skipExpression() {
	depth := 0
	for p.pos < len(p.runes) {
		if p.peek() == '"' || p.peek() == '\'' || p.peek() == '`' {
			p.skipString(p.peek())
			continue
		}

		if p.peek() == '(' || p.peek() == '{' || p.peek() == '[' {
			depth++
		} else if p.peek() == ')' || p.peek() == '}' || p.peek() == ']' {
			if depth > 0 {
				depth--
			} else {
				break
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

func (p *TSParser) skipToStatementEnd() {
	depth := 0
	for p.pos < len(p.runes) {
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
				break
			}
		} else if depth == 0 && (p.peek() == ';' || p.peek() == '\n') {
			p.advance()
			break
		}
		p.advance()
	}
}

func (p *TSParser) skipToNextStatement() {
	if p.isIdentifierStart(p.peek()) {
		p.parseIdentifier()
	} else {
		p.advance()
	}
	p.skipToStatementEnd()
}

func (p *TSParser) isArrowFunction() bool {
	saved := p.save()
	defer p.restore(saved)

	if p.matchKeyword("async") {
		p.consumeKeyword("async")
		p.skipWhitespace()
	}

	if p.peek() == '(' {
		p.skipBalanced('(', ')')
		p.skipWhitespace()

		// Skip return type annotation if present
		if p.peek() == ':' {
			p.advance()
			p.skipType()
			p.skipWhitespace()
		}

		return p.peek() == '=' && p.peekNext() == '>'
	}

	if p.isIdentifierStart(p.peek()) {
		p.parseIdentifier()
		p.skipWhitespace()
		return p.peek() == '=' && p.peekNext() == '>'
	}

	return false
}

func (p *TSParser) parseArrowFunction() {
	if p.matchKeyword("async") {
		p.consumeKeyword("async")
		p.skipWhitespace()
	}

	if p.peek() == '(' {
		p.skipBalanced('(', ')')
	} else if p.isIdentifierStart(p.peek()) {
		p.parseIdentifier()
	}

	p.skipWhitespace()

	// Skip return type if present
	if p.peek() == ':' {
		p.parseTypeAnnotation()
		p.skipWhitespace()
	}

	if p.peek() == '=' && p.peekNext() == '>' {
		p.advance()
		p.advance()
	}

	p.skipWhitespace()

	if p.peek() == '{' {
		p.parseBlock()
	} else {
		p.skipExpression()
	}
}

func (p *TSParser) parseBlock() {
	if p.peek() != '{' {
		return
	}
	p.advance()

	for p.pos < len(p.runes) {
		p.skipWhitespaceAndComments()
		if p.pos >= len(p.runes) || p.peek() == '}' {
			if p.peek() == '}' {
				p.advance()
			}
			break
		}

		if p.matchKeyword("function") {
			p.parseFunction()
		} else if p.matchKeyword("class") {
			p.parseClass()
		} else if p.matchKeyword("interface") {
			p.parseInterface()
		} else if p.matchKeyword("type") {
			p.parseTypeAlias()
		} else if p.matchKeyword("enum") {
			p.parseEnum()
		} else if p.matchKeyword("const") || p.matchKeyword("let") || p.matchKeyword("var") {
			p.parseVariable()
		} else {
			p.skipToNextStatement()
		}
	}
}

func (p *TSParser) currentPosition() Position {
	return Position{Line: p.line, Column: p.col}
}

type tsParserState struct {
	pos  int
	line int
	col  int
}

func (p *TSParser) save() tsParserState {
	return tsParserState{
		pos:  p.pos,
		line: p.line,
		col:  p.col,
	}
}

func (p *TSParser) restore(state tsParserState) {
	p.pos = state.pos
	p.line = state.line
	p.col = state.col
}
