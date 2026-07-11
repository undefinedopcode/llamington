package symbolextractor

// LanguageID represents the programming language of the parsed code
type LanguageID int

const (
	LangUnknown LanguageID = iota
	LangGo
	LangPython
	LangJavaScript
	LangTypeScript
	LangHCL
	LangMarkdown
	LangMakefile
	LangRust
	LangJava
	LangC
	LangCPP
	LangRuby
	LangCSS
	LangJSON
	LangYAML
	LangHTML
)

// String returns the string representation of the language
func (l LanguageID) String() string {
	switch l {
	case LangGo:
		return "Go"
	case LangPython:
		return "Python"
	case LangJavaScript:
		return "JavaScript"
	case LangTypeScript:
		return "TypeScript"
	case LangHCL:
		return "HCL"
	case LangMarkdown:
		return "Markdown"
	case LangMakefile:
		return "Makefile"
	case LangRust:
		return "Rust"
	case LangJava:
		return "Java"
	case LangC:
		return "C"
	case LangCPP:
		return "C++"
	case LangRuby:
		return "Ruby"
	case LangCSS:
		return "CSS"
	case LangJSON:
		return "JSON"
	case LangYAML:
		return "YAML"
	case LangHTML:
		return "HTML"
	default:
		return "Unknown"
	}
}

// Position represents the line and column position in the source
type Position struct {
	Line   int `json:"line"`
	Column int `json:"column"`
}

// Symbol represents a node in the symbol tree
// This is the common symbol type used by all language parsers
type Symbol struct {
	// Core fields used by all parsers
	Name     string     `json:"name"`
	Type     SymbolType `json:"type"`
	Language LanguageID `json:"language"` // The language this symbol was parsed from
	Position Position   `json:"position"` // Start position
	EndPos   Position   `json:"end_pos"`  // End position
	Children []*Symbol  `json:"children,omitempty"`

	// Optional fields used by various parsers
	Parent     *Symbol  `json:"-"`                    // Parent symbol (not serialized to avoid cycles)
	Receiver   string   `json:"receiver,omitempty"`   // For Go methods, stores the receiver type
	DataType   string   `json:"data_type,omitempty"`  // For variables/fields, stores the type
	TypeInfo   string   `json:"type_info,omitempty"`  // For TypeScript type annotations
	DocString  string   `json:"docstring,omitempty"`  // For Python docstrings
	Decorators []string `json:"decorators,omitempty"` // For Python/TypeScript decorators
	Modifiers  []string `json:"modifiers,omitempty"`  // For TypeScript modifiers (public, private, static, async, etc.)
	IsStatic   bool     `json:"is_static,omitempty"`  // For Python static methods
	IsClass    bool     `json:"is_class,omitempty"`   // For Python class methods
	IsAsync    bool     `json:"is_async,omitempty"`   // For async functions
}

// SetLanguage recursively sets the language field for all symbols in the tree
func (s *Symbol) SetLanguage(lang LanguageID) {
	s.Language = lang
	for _, child := range s.Children {
		child.SetLanguage(lang)
	}
}

// Icon returns a unicode symbol representing the symbol type
func (s *Symbol) Icon() string {
	switch s.Type {
	// Functions and methods
	case SymbolFunction, SymbolAsyncFunc:
		return "ƒ" // Latin small letter f with hook (U+0192)
	case SymbolMethod:
		return "⨍" // Double-struck small f (U+2A0D)
	case SymbolArrowFunction:
		return "⇒" // Rightwards double arrow (U+21D2)

	// Types and classes
	case SymbolClass:
		return "◆" // Black diamond (U+25C6)
	case SymbolInterface:
		return "◇" // White diamond (U+25C7)
	case SymbolStruct:
		return "▣" // White square containing black small square (U+25A3)
	case SymbolEnum:
		return "≡" // Identical to (U+2261)
	case SymbolTypeAlias, SymbolTypeDecl:
		return "τ" // Greek small letter tau (U+03C4)

	// Variables and constants
	case SymbolVar, SymbolVariable, SymbolGlobalVar:
		return "⋅" // Dot operator (U+22C5)
	case SymbolConst:
		return "●" // Black circle (U+25CF)
	case SymbolField, SymbolProperty:
		return "∘" // Ring operator (U+2218)
	case SymbolInstanceVar:
		return "⊙" // Circled dot operator (U+2299)
	case SymbolClassVar:
		return "⊚" // Circled ring operator (U+229A)
	case SymbolParameter:
		return "⊱" // Succeeds (U+22B1)

	// Modules and packages
	case SymbolModule, SymbolNamespace, SymbolPackage:
		return "◫" // White square with vertical bisecting line (U+25EB)
	case SymbolImport:
		return "⤓" // Downwards arrow to bar (U+2913)

	// Special
	case SymbolGetter:
		return "↓" // Downwards arrow (U+2193)
	case SymbolSetter:
		return "↑" // Upwards arrow (U+2191)
	case SymbolDecorator:
		return "@" // Commercial at (U+0040)

	// Markdown headings
	case SymbolHeading1:
		return "#" // Number sign (U+0023)
	case SymbolHeading2:
		return "##" // Two number signs
	case SymbolHeading3:
		return "###" // Three number signs
	case SymbolHeading4:
		return "####" // Four number signs
	case SymbolHeading5:
		return "#####" // Five number signs
	case SymbolHeading6:
		return "######" // Six number signs

	default:
		return "·" // Middle dot (U+00B7)
	}
}

// String returns a formatted string representation of the symbol
func (s *Symbol) String() string {
	var result string

	switch s.Language {
	case LangGo:
		result = s.formatGo()
	case LangPython:
		result = s.formatPython()
	case LangJavaScript:
		result = s.formatJavaScript()
	case LangTypeScript:
		result = s.formatTypeScript()
	case LangHCL:
		result = s.formatHCL()
	case LangMarkdown:
		result = s.formatMarkdown()
	case LangMakefile:
		result = s.formatMakefile()
	case LangRust:
		result = s.formatRust()
	case LangJava:
		result = s.formatJava()
	case LangC, LangCPP:
		result = s.formatC()
	case LangRuby:
		result = s.formatRuby()
	case LangCSS:
		result = s.formatCSS()
	case LangJSON:
		result = s.formatJSON()
	case LangYAML:
		result = s.formatYAML()
	case LangHTML:
		result = s.formatHTML()
	default:
		result = s.formatDefault()
	}

	return result
}

// formatDefault provides a generic format for unknown languages
func (s *Symbol) formatDefault() string {
	return s.Name
}

// formatGo formats a symbol for Go
func (s *Symbol) formatGo() string {
	switch s.Type {
	case SymbolFunction:
		return "func " + s.Name + "()"
	case SymbolMethod:
		if s.Receiver != "" {
			return "func (" + s.Receiver + ") " + s.Name + "()"
		}
		return "func " + s.Name + "()"
	case SymbolStruct:
		return "type " + s.Name + " struct"
	case SymbolInterface:
		return "type " + s.Name + " interface"
	case SymbolTypeDecl:
		return "type " + s.Name
	case SymbolVar:
		if s.DataType != "" {
			return "var " + s.Name + " " + s.DataType
		}
		return "var " + s.Name
	case SymbolConst:
		if s.DataType != "" {
			return "const " + s.Name + " " + s.DataType
		}
		return "const " + s.Name
	case SymbolField:
		if s.DataType != "" {
			return s.Name + " " + s.DataType
		}
		return s.Name
	case SymbolPackage:
		return "package " + s.Name
	case SymbolImport:
		return "import " + s.Name
	default:
		return s.Name
	}
}

// formatPython formats a symbol for Python
func (s *Symbol) formatPython() string {
	var prefix string

	// Add decorators
	if len(s.Decorators) > 0 {
		for _, dec := range s.Decorators {
			prefix += "@" + dec + " "
		}
	}

	switch s.Type {
	case SymbolFunction, SymbolMethod:
		asyncStr := ""
		if s.IsAsync {
			asyncStr = "async "
		}
		if s.IsStatic {
			return prefix + "@staticmethod " + asyncStr + "def " + s.Name + "()"
		}
		if s.IsClass {
			return prefix + "@classmethod " + asyncStr + "def " + s.Name + "()"
		}
		return prefix + asyncStr + "def " + s.Name + "()"
	case SymbolClass:
		return prefix + "class " + s.Name
	case SymbolProperty:
		return "@property def " + s.Name + "()"
	case SymbolGlobalVar, SymbolClassVar, SymbolInstanceVar:
		if s.DataType != "" {
			return s.Name + ": " + s.DataType
		}
		return s.Name
	case SymbolImport:
		return "import " + s.Name
	case SymbolModule:
		return "module " + s.Name
	default:
		return s.Name
	}
}

// formatJavaScript formats a symbol for JavaScript
func (s *Symbol) formatJavaScript() string {
	switch s.Type {
	case SymbolFunction:
		return "function " + s.Name + "()"
	case SymbolArrowFunction:
		return "const " + s.Name + " = () => {}"
	case SymbolClass:
		return "class " + s.Name
	case SymbolMethod:
		// Check for static/async in name (since it's prefixed)
		return s.Name + "()"
	case SymbolVariable:
		// Name already contains var/let/const prefix
		return s.Name
	case SymbolModule:
		return "module"
	default:
		return s.Name
	}
}

// formatTypeScript formats a symbol for TypeScript
func (s *Symbol) formatTypeScript() string {
	var modifierStr string
	if len(s.Modifiers) > 0 {
		for _, mod := range s.Modifiers {
			modifierStr += mod + " "
		}
	}

	switch s.Type {
	case SymbolFunction:
		sig := modifierStr + "function " + s.Name + "()"
		if s.TypeInfo != "" {
			sig += ": " + s.TypeInfo
		}
		return sig
	case SymbolArrowFunction:
		sig := "const " + s.Name + " = () => "
		if s.TypeInfo != "" {
			sig += ": " + s.TypeInfo + " => {}"
		} else {
			sig += "{}"
		}
		return sig
	case SymbolClass:
		return modifierStr + "class " + s.Name
	case SymbolInterface:
		return modifierStr + "interface " + s.Name
	case SymbolTypeAlias:
		if s.TypeInfo != "" {
			return "type " + s.Name + " = " + s.TypeInfo
		}
		return "type " + s.Name
	case SymbolEnum:
		return modifierStr + "enum " + s.Name
	case SymbolNamespace:
		return modifierStr + "namespace " + s.Name
	case SymbolMethod:
		sig := s.Name + "()"
		if s.TypeInfo != "" {
			sig += ": " + s.TypeInfo
		}
		return sig
	case SymbolProperty:
		if s.TypeInfo != "" {
			return s.Name + ": " + s.TypeInfo
		}
		return s.Name
	case SymbolVariable:
		// Name already contains var/let/const prefix
		if s.TypeInfo != "" {
			return s.Name + ": " + s.TypeInfo
		}
		return s.Name
	case SymbolModule:
		return "module"
	default:
		return s.Name
	}
}

// formatHCL formats a symbol for HCL/Terraform
func (s *Symbol) formatHCL() string {
	// HCL symbols already have prefixes in their names (resource., data., var., etc.)
	// so we just return the name as-is for most cases
	return s.Name
}

// formatMarkdown formats a symbol for Markdown
func (s *Symbol) formatMarkdown() string {
	switch s.Type {
	case SymbolHeading1:
		return "# " + s.Name
	case SymbolHeading2:
		return "## " + s.Name
	case SymbolHeading3:
		return "### " + s.Name
	case SymbolHeading4:
		return "#### " + s.Name
	case SymbolHeading5:
		return "##### " + s.Name
	case SymbolHeading6:
		return "###### " + s.Name
	default:
		return s.Name
	}
}

// formatMakefile formats a symbol for Makefile
func (s *Symbol) formatMakefile() string {
	switch s.Type {
	case SymbolFunction:
		// Targets are represented as functions
		return s.Name + ":"
	case SymbolVariable:
		return s.Name + " ="
	case SymbolConst:
		// Special targets like .PHONY
		return s.Name + ":"
	default:
		return s.Name
	}
}

// formatRust formats a symbol for Rust.
func (s *Symbol) formatRust() string {
	switch s.Type {
	case SymbolFunction:
		return "fn " + s.Name + "()"
	case SymbolStruct:
		return "struct " + s.Name
	case SymbolEnum:
		return "enum " + s.Name
	case SymbolInterface:
		return "trait " + s.Name
	case SymbolClass:
		// impl blocks land here; show the raw impl target as-is.
		return s.Name
	case SymbolModule:
		return "mod " + s.Name
	case SymbolConst:
		return "const " + s.Name
	default:
		return s.Name
	}
}

// formatJava formats a symbol for Java.
func (s *Symbol) formatJava() string {
	switch s.Type {
	case SymbolClass:
		return "class " + s.Name
	case SymbolInterface:
		return "interface " + s.Name
	case SymbolEnum:
		return "enum " + s.Name
	case SymbolStruct:
		return "record " + s.Name
	case SymbolMethod:
		return s.Name + "()"
	case SymbolNamespace:
		return "package " + s.Name
	default:
		return s.Name
	}
}

// formatC formats a symbol for C and C++.
func (s *Symbol) formatC() string {
	switch s.Type {
	case SymbolFunction:
		return s.Name + "()"
	case SymbolStruct:
		return "struct " + s.Name
	case SymbolEnum:
		return "enum " + s.Name
	case SymbolTypeDecl:
		return "typedef " + s.Name
	case SymbolClass:
		return "class " + s.Name
	case SymbolNamespace:
		return "namespace " + s.Name
	default:
		return s.Name
	}
}

// formatRuby formats a symbol for Ruby.
func (s *Symbol) formatRuby() string {
	switch s.Type {
	case SymbolClass:
		return "class " + s.Name
	case SymbolNamespace:
		return "module " + s.Name
	case SymbolFunction:
		return "def " + s.Name
	default:
		return s.Name
	}
}

// formatCSS formats a symbol for CSS.
func (s *Symbol) formatCSS() string {
	switch s.Type {
	case SymbolNamespace:
		// @-rules
		return s.Name
	case SymbolVar:
		// selectors
		return s.Name + " {}"
	default:
		return s.Name
	}
}

// formatJSON formats a symbol for JSON.
func (s *Symbol) formatJSON() string {
	if s.DataType != "" {
		return s.Name + ": " + s.DataType
	}
	return s.Name
}

// formatYAML formats a symbol for YAML.
func (s *Symbol) formatYAML() string {
	if s.DataType != "" {
		return s.Name + ": " + s.DataType
	}
	return s.Name + ":"
}

// formatHTML formats a symbol for HTML.
func (s *Symbol) formatHTML() string {
	switch s.Type {
	case SymbolVar:
		// id anchors
		return s.Name
	default:
		return s.Name
	}
}

type SymbolType string

const (
	SymbolArrowFunction SymbolType = "arrow_function"
	SymbolAsyncFunc     SymbolType = "async_function"
	SymbolClass         SymbolType = "class"
	SymbolClassVar      SymbolType = "class_var"
	SymbolConst         SymbolType = "const"
	SymbolDecorator     SymbolType = "decorator"
	SymbolEnum          SymbolType = "enum"
	SymbolField         SymbolType = "field"
	SymbolFunction      SymbolType = "function"
	SymbolGetter        SymbolType = "getter"
	SymbolGlobalVar     SymbolType = "global_var"
	SymbolImport        SymbolType = "import"
	SymbolInstanceVar   SymbolType = "instance_var"
	SymbolInterface     SymbolType = "interface"
	SymbolMethod        SymbolType = "method"
	SymbolModule        SymbolType = "module"
	SymbolNamespace     SymbolType = "namespace"
	SymbolPackage       SymbolType = "package"
	SymbolParameter     SymbolType = "parameter"
	SymbolProperty      SymbolType = "property"
	SymbolSetter        SymbolType = "setter"
	SymbolStruct        SymbolType = "struct"
	SymbolTypeAlias     SymbolType = "type_alias"
	SymbolTypeDecl      SymbolType = "type"
	SymbolVariable      SymbolType = "variable"
	SymbolVar           SymbolType = "var"

	// Markdown-specific symbols
	SymbolHeading1 SymbolType = "heading1"
	SymbolHeading2 SymbolType = "heading2"
	SymbolHeading3 SymbolType = "heading3"
	SymbolHeading4 SymbolType = "heading4"
	SymbolHeading5 SymbolType = "heading5"
	SymbolHeading6 SymbolType = "heading6"
)

// BuildSymbolTree is the common entry point for building symbol trees
// It automatically dispatches to the appropriate language-specific parser
func BuildSymbolTree(source []rune, langID LanguageID) (*Symbol, error) {
	switch langID {
	case LangGo:
		return BuildGolangSymbolTree(source)
	case LangPython:
		return BuildPythonSymbolTree(source)
	case LangJavaScript:
		symbol := BuildJavascriptSymbolTree(source)
		if symbol == nil {
			return nil, nil
		}
		return symbol, nil
	case LangTypeScript:
		symbol := BuildTypescriptSymbolTree(source)
		if symbol == nil {
			return nil, nil
		}
		return symbol, nil
	case LangHCL:
		return BuildHCLSymbolTree(source)
	case LangMarkdown:
		return BuildMarkdownSymbolTree(source)
	case LangMakefile:
		return BuildMakefileSymbolTree(source)
	case LangRust:
		return BuildRustSymbolTree(source)
	case LangJava:
		return BuildJavaSymbolTree(source)
	case LangC:
		return BuildCSymbolTree(source)
	case LangCPP:
		return BuildCppSymbolTree(source)
	case LangRuby:
		return BuildRubySymbolTree(source)
	case LangCSS:
		return BuildCSSSymbolTree(source)
	case LangJSON:
		return BuildJSONSymbolTree(source)
	case LangYAML:
		return BuildYAMLSymbolTree(source)
	case LangHTML:
		return BuildHTMLSymbolTree(source)
	default:
		// Return empty root symbol for unknown languages
		return &Symbol{
			Name:     "root",
			Type:     SymbolModule,
			Language: langID,
			Position: Position{Line: 1, Column: 1},
			EndPos:   Position{Line: 1, Column: 1},
			Children: []*Symbol{},
		}, nil
	}
}
