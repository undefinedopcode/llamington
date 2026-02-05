package symbolextractor

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
)

// golang.go uses the common Symbol and Position types from common.go

// BuildGolangSymbolTree parses Go source code and builds a hierarchical symbol tree
func BuildGolangSymbolTree(source []rune) (*Symbol, error) {
	// Convert runes to string for parsing
	sourceStr := string(source)

	// Create a file set for position tracking
	fset := token.NewFileSet()

	// Parse the source code
	file, err := parser.ParseFile(fset, "source.go", sourceStr, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("failed to parse source: %w", err)
	}

	// Create root symbol
	root := &Symbol{
		Name:     file.Name.Name,
		Type:     SymbolPackage,
		Language: LangGo,
		Position: getPosition(fset, file.Pos()),
		EndPos:   getPosition(fset, file.End()),
		Children: []*Symbol{},
	}

	// Set language for entire tree at the end
	defer root.SetLanguage(LangGo)

	// First pass: collect all type declarations
	typeSymbols := make(map[string]*Symbol)

	// Process all declarations
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			processGenDecl(fset, d, root, typeSymbols)
		case *ast.FuncDecl:
			// First pass: just process regular functions
			if d.Recv == nil {
				processFuncDecl(fset, d, root)
			}
		}
	}

	// Second pass: add methods to their types
	for _, decl := range file.Decls {
		if funcDecl, ok := decl.(*ast.FuncDecl); ok {
			if funcDecl.Recv != nil && len(funcDecl.Recv.List) > 0 {
				receiverType := getReceiverType(funcDecl.Recv.List[0].Type)
				if typeSymbol, exists := typeSymbols[receiverType]; exists {
					methodSymbol := &Symbol{
						Name:     funcDecl.Name.Name,
						Type:     SymbolMethod,
						Position: getPosition(fset, funcDecl.Pos()),
						EndPos:   getPosition(fset, funcDecl.End()),
						Receiver: receiverType,
						Children: []*Symbol{},
					}

					// Process nested functions in method body
					if funcDecl.Body != nil {
						processBlockStmt(fset, funcDecl.Body, methodSymbol)
					}

					typeSymbol.Children = append(typeSymbol.Children, methodSymbol)
				}
			}
		}
	}

	return root, nil
}

// processGenDecl handles general declarations (import, const, type, var)
func processGenDecl(fset *token.FileSet, decl *ast.GenDecl, parent *Symbol, typeSymbols map[string]*Symbol) {
	switch decl.Tok {
	case token.IMPORT:
		for _, spec := range decl.Specs {
			if imp, ok := spec.(*ast.ImportSpec); ok {
				symbol := &Symbol{
					Name:     strings.Trim(imp.Path.Value, `"`),
					Type:     SymbolImport,
					Position: getPosition(fset, imp.Pos()),
					EndPos:   getPosition(fset, imp.End()),
				}
				parent.Children = append(parent.Children, symbol)
			}
		}

	case token.CONST:
		// Handle const blocks
		for _, spec := range decl.Specs {
			if val, ok := spec.(*ast.ValueSpec); ok {
				for _, name := range val.Names {
					symbol := &Symbol{
						Name:     name.Name,
						Type:     SymbolConst,
						Position: getPosition(fset, name.Pos()),
						EndPos:   getPosition(fset, name.End()),
					}
					if val.Type != nil {
						symbol.DataType = getTypeString(val.Type)
					}
					parent.Children = append(parent.Children, symbol)
				}
			}
		}

	case token.VAR:
		// Handle var blocks
		for _, spec := range decl.Specs {
			if val, ok := spec.(*ast.ValueSpec); ok {
				for _, name := range val.Names {
					symbol := &Symbol{
						Name:     name.Name,
						Type:     SymbolVar,
						Position: getPosition(fset, name.Pos()),
						EndPos:   getPosition(fset, name.End()),
					}
					if val.Type != nil {
						symbol.DataType = getTypeString(val.Type)
					}
					parent.Children = append(parent.Children, symbol)
				}
			}
		}

	case token.TYPE:
		for _, spec := range decl.Specs {
			if typ, ok := spec.(*ast.TypeSpec); ok {
				symbol := &Symbol{
					Name:     typ.Name.Name,
					Type:     SymbolTypeDecl,
					Position: getPosition(fset, typ.Pos()),
					EndPos:   getPosition(fset, typ.End()),
					Children: []*Symbol{},
				}

				// Process type definition
				switch t := typ.Type.(type) {
				case *ast.StructType:
					symbol.Type = SymbolStruct
					processStructFields(fset, t, symbol)

				case *ast.InterfaceType:
					symbol.Type = SymbolInterface
					processInterfaceMethods(fset, t, symbol)
				}

				parent.Children = append(parent.Children, symbol)

				// Store type symbol for method association
				typeSymbols[typ.Name.Name] = symbol
			}
		}
	}
}

// processFuncDecl handles function declarations (not methods)
func processFuncDecl(fset *token.FileSet, decl *ast.FuncDecl, parent *Symbol) {
	symbol := &Symbol{
		Name:     decl.Name.Name,
		Type:     SymbolFunction,
		Position: getPosition(fset, decl.Pos()),
		EndPos:   getPosition(fset, decl.End()),
		Children: []*Symbol{},
	}

	// Process nested functions (if any in the body)
	if decl.Body != nil {
		processBlockStmt(fset, decl.Body, symbol)
	}

	parent.Children = append(parent.Children, symbol)
}

// processBlockStmt processes statements in a block to find nested functions
func processBlockStmt(fset *token.FileSet, block *ast.BlockStmt, parent *Symbol) {
	for _, stmt := range block.List {
		processStatement(fset, stmt, parent)
	}
}

// processStatement processes individual statements to find nested functions
func processStatement(fset *token.FileSet, stmt ast.Stmt, parent *Symbol) {
	switch s := stmt.(type) {
	case *ast.DeclStmt:
		if decl, ok := s.Decl.(*ast.FuncDecl); ok {
			processFuncDecl(fset, decl, parent)
		}
	case *ast.AssignStmt:
		// Handle function literals assigned to variables
		for i, rhs := range s.Rhs {
			if funcLit, ok := rhs.(*ast.FuncLit); ok && i < len(s.Lhs) {
				if ident, ok := s.Lhs[i].(*ast.Ident); ok {
					symbol := &Symbol{
						Name:     ident.Name,
						Type:     SymbolFunction,
						Position: getPosition(fset, funcLit.Pos()),
						EndPos:   getPosition(fset, funcLit.End()),
						Children: []*Symbol{},
					}
					if funcLit.Body != nil {
						processBlockStmt(fset, funcLit.Body, symbol)
					}
					parent.Children = append(parent.Children, symbol)
				}
			}
		}
	case *ast.BlockStmt:
		processBlockStmt(fset, s, parent)
	case *ast.IfStmt:
		if s.Body != nil {
			processBlockStmt(fset, s.Body, parent)
		}
		if s.Else != nil {
			processStatement(fset, s.Else, parent)
		}
	case *ast.ForStmt:
		if s.Body != nil {
			processBlockStmt(fset, s.Body, parent)
		}
	case *ast.RangeStmt:
		if s.Body != nil {
			processBlockStmt(fset, s.Body, parent)
		}
	case *ast.SwitchStmt:
		if s.Body != nil {
			processBlockStmt(fset, s.Body, parent)
		}
	case *ast.TypeSwitchStmt:
		if s.Body != nil {
			processBlockStmt(fset, s.Body, parent)
		}
	case *ast.SelectStmt:
		if s.Body != nil {
			processBlockStmt(fset, s.Body, parent)
		}
	}
}

// processStructFields processes fields in a struct
func processStructFields(fset *token.FileSet, structType *ast.StructType, parent *Symbol) {
	if structType.Fields != nil {
		for _, field := range structType.Fields.List {
			typeStr := getTypeString(field.Type)
			if len(field.Names) == 0 {
				// Embedded field
				symbol := &Symbol{
					Name:     typeStr,
					Type:     SymbolField,
					Position: getPosition(fset, field.Pos()),
					EndPos:   getPosition(fset, field.End()),
					DataType: typeStr,
				}
				parent.Children = append(parent.Children, symbol)
			} else {
				for _, name := range field.Names {
					symbol := &Symbol{
						Name:     name.Name,
						Type:     SymbolField,
						Position: getPosition(fset, name.Pos()),
						EndPos:   getPosition(fset, name.End()),
						DataType: typeStr,
					}
					parent.Children = append(parent.Children, symbol)
				}
			}
		}
	}
}

// processInterfaceMethods processes methods in an interface
func processInterfaceMethods(fset *token.FileSet, ifaceType *ast.InterfaceType, parent *Symbol) {
	if ifaceType.Methods != nil {
		for _, method := range ifaceType.Methods.List {
			if len(method.Names) > 0 {
				for _, name := range method.Names {
					symbol := &Symbol{
						Name:     name.Name,
						Type:     SymbolMethod,
						Position: getPosition(fset, name.Pos()),
						EndPos:   getPosition(fset, name.End()),
					}
					parent.Children = append(parent.Children, symbol)
				}
			}
		}
	}
}

// getPosition converts a token.Pos to Position
func getPosition(fset *token.FileSet, pos token.Pos) Position {
	position := fset.Position(pos)
	return Position{
		Line:   position.Line,
		Column: position.Column,
	}
}

// getTypeString extracts a string representation of a type
func getTypeString(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return "*" + getTypeString(t.X)
	case *ast.ArrayType:
		if t.Len == nil {
			return "[]" + getTypeString(t.Elt)
		}
		return "[...]" + getTypeString(t.Elt)
	case *ast.MapType:
		return "map[" + getTypeString(t.Key) + "]" + getTypeString(t.Value)
	case *ast.ChanType:
		return "chan " + getTypeString(t.Value)
	case *ast.SelectorExpr:
		return getTypeString(t.X) + "." + t.Sel.Name
	case *ast.FuncType:
		return "func"
	case *ast.InterfaceType:
		return "interface{}"
	case *ast.StructType:
		return "struct{}"
	default:
		return "unknown"
	}
}

// getReceiverType extracts the receiver type from an expression
func getReceiverType(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return getReceiverType(t.X)
	default:
		return ""
	}
}
