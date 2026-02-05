package symbolextractor

import (
	"regexp"
	"strings"
)

// HCL/Terraform symbol types
var (
	// Block definitions
	hclResourceBlockRe   = regexp.MustCompile(`^\s*(resource)\s+"([^"]+)"\s+"([^"]+)"`)
	hclDataBlockRe       = regexp.MustCompile(`^\s*(data)\s+"([^"]+)"\s+"([^"]+)"`)
	hclVariableBlockRe   = regexp.MustCompile(`^\s*(variable)\s+"([^"]+)"`)
	hclOutputBlockRe     = regexp.MustCompile(`^\s*(output)\s+"([^"]+)"`)
	hclLocalsBlockRe     = regexp.MustCompile(`^\s*(locals)\s*\{`)
	hclModuleBlockRe     = regexp.MustCompile(`^\s*(module)\s+"([^"]+)"`)
	hclProviderBlockRe   = regexp.MustCompile(`^\s*(provider)\s+"([^"]+)"`)
	hclTerraformBlockRe  = regexp.MustCompile(`^\s*(terraform)\s*\{`)

	// Nested blocks and arguments
	hclProvisionerRe     = regexp.MustCompile(`^\s*(provisioner)\s+"([^"]+)"`)
	hclBackendRe         = regexp.MustCompile(`^\s*(backend)\s+"([^"]+)"`)
	hclDynamicBlockRe    = regexp.MustCompile(`^\s*(dynamic)\s+"([^"]+)"`)

	// Local variable definitions (inside locals block)
	hclLocalVarRe        = regexp.MustCompile(`^\s*([a-zA-Z_][a-zA-Z0-9_]*)\s*=`)

	// Block start/end
	hclBlockStartRe      = regexp.MustCompile(`\{`)
	hclBlockEndRe        = regexp.MustCompile(`\}`)

	// Comments
	hclCommentRe         = regexp.MustCompile(`^\s*(#|//)`)
	hclMultiCommentStartRe = regexp.MustCompile(`/\*`)
	hclMultiCommentEndRe = regexp.MustCompile(`\*/`)
)

// countBracesOutsideStrings counts occurrences of a brace character outside of quoted strings
func countBracesOutsideStrings(line string, brace rune) int {
	count := 0
	inString := false
	inSingleQuote := false
	escaped := false

	for i, ch := range line {
		// Handle escape sequences
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' {
			escaped = true
			continue
		}

		// Toggle string state
		if ch == '"' && !inSingleQuote {
			inString = !inString
		} else if ch == '\'' && !inString {
			inSingleQuote = !inSingleQuote
		}

		// Count braces only if we're not in a string
		if !inString && !inSingleQuote && ch == brace {
			// Also check it's not part of template interpolation ${...}
			// We still want to count the brace if it's a block delimiter
			if brace == '{' && i > 0 && line[i-1] == '$' {
				// This is template interpolation, skip it
				continue
			}
			count++
		}
	}

	return count
}

// BuildHCLSymbolTree builds a symbol tree for HCL/Terraform files
func BuildHCLSymbolTree(source []rune) (*Symbol, error) {
	root := &Symbol{
		Name:     "configuration",
		Type:     SymbolModule,
		Language: LangHCL,
		Position: Position{Line: 1, Column: 1},
		Children: []*Symbol{},
	}

	// Set language for entire tree
	defer root.SetLanguage(LangHCL)

	lines := strings.Split(string(source), "\n")
	if len(lines) == 0 {
		return root, nil
	}

	// Track the last line that has content
	lastLine := len(lines)
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			lastLine = i + 1
			break
		}
	}
	root.EndPos = Position{Line: lastLine, Column: len(lines[lastLine-1]) + 1}

	// State tracking
	var currentBlock *Symbol
	var blockStack []*Symbol
	inLocalsBlock := false
	inMultiComment := false

	for lineNum, line := range lines {
		lineNumber := lineNum + 1

		// Skip empty lines
		trimmedLine := strings.TrimSpace(line)
		if trimmedLine == "" {
			continue
		}

		// Handle multi-line comments
		if hclMultiCommentStartRe.MatchString(line) {
			inMultiComment = true
			continue
		}
		if inMultiComment {
			if hclMultiCommentEndRe.MatchString(line) {
				inMultiComment = false
			}
			continue
		}

		// Skip single-line comments
		if hclCommentRe.MatchString(line) {
			continue
		}

		// Count braces for block tracking, but ignore those in strings
		openBraces := countBracesOutsideStrings(line, '{')
		closeBraces := countBracesOutsideStrings(line, '}')

		// Handle block end BEFORE processing new blocks
		// Each closing brace pops one level from the stack
		for i := 0; i < closeBraces; i++ {
			if inLocalsBlock && len(blockStack) == 1 {
				inLocalsBlock = false
			}
			if len(blockStack) > 0 {
				// Pop from stack
				blockStack = blockStack[:len(blockStack)-1]
				if len(blockStack) > 0 {
					currentBlock = blockStack[len(blockStack)-1]
				} else {
					currentBlock = nil
				}
			}
		}

		// Parse different HCL constructs

		// Resource blocks
		if matches := hclResourceBlockRe.FindStringSubmatch(line); matches != nil {
			resourceType := matches[2]
			resourceName := matches[3]
			symbol := &Symbol{
				Name:     resourceType + "." + resourceName,
				Type:     SymbolClass, // Resources are like classes
				Position: Position{Line: lineNumber, Column: 1},
				EndPos:   Position{Line: lineNumber, Column: len(line)},
				Children: []*Symbol{},
			}

			if currentBlock != nil {
				currentBlock.Children = append(currentBlock.Children, symbol)
				symbol.Parent = currentBlock
			} else {
				root.Children = append(root.Children, symbol)
				symbol.Parent = root
			}

			if openBraces > 0 {
				currentBlock = symbol
				blockStack = append(blockStack, symbol)
			}
			continue
		}

		// Data blocks
		if matches := hclDataBlockRe.FindStringSubmatch(line); matches != nil {
			dataType := matches[2]
			dataName := matches[3]
			symbol := &Symbol{
				Name:     "data." + dataType + "." + dataName,
				Type:     SymbolVariable, // Data sources are like variables
				Position: Position{Line: lineNumber, Column: 1},
				EndPos:   Position{Line: lineNumber, Column: len(line)},
				Children: []*Symbol{},
			}

			if currentBlock != nil {
				currentBlock.Children = append(currentBlock.Children, symbol)
				symbol.Parent = currentBlock
			} else {
				root.Children = append(root.Children, symbol)
				symbol.Parent = root
			}

			if openBraces > 0 {
				currentBlock = symbol
				blockStack = append(blockStack, symbol)
			}
			continue
		}

		// Variable blocks
		if matches := hclVariableBlockRe.FindStringSubmatch(line); matches != nil {
			varName := matches[2]
			symbol := &Symbol{
				Name:     "var." + varName,
				Type:     SymbolVariable,
				Position: Position{Line: lineNumber, Column: 1},
				EndPos:   Position{Line: lineNumber, Column: len(line)},
				Children: []*Symbol{},
			}

			if currentBlock != nil {
				currentBlock.Children = append(currentBlock.Children, symbol)
				symbol.Parent = currentBlock
			} else {
				root.Children = append(root.Children, symbol)
				symbol.Parent = root
			}

			if openBraces > 0 {
				currentBlock = symbol
				blockStack = append(blockStack, symbol)
			}
			continue
		}

		// Output blocks
		if matches := hclOutputBlockRe.FindStringSubmatch(line); matches != nil {
			outputName := matches[2]
			symbol := &Symbol{
				Name:     "output." + outputName,
				Type:     SymbolProperty, // Outputs are like properties
				Position: Position{Line: lineNumber, Column: 1},
				EndPos:   Position{Line: lineNumber, Column: len(line)},
				Children: []*Symbol{},
			}

			if currentBlock != nil {
				currentBlock.Children = append(currentBlock.Children, symbol)
				symbol.Parent = currentBlock
			} else {
				root.Children = append(root.Children, symbol)
				symbol.Parent = root
			}

			if openBraces > 0 {
				currentBlock = symbol
				blockStack = append(blockStack, symbol)
			}
			continue
		}

		// Locals block
		if hclLocalsBlockRe.MatchString(line) {
			symbol := &Symbol{
				Name:     "locals",
				Type:     SymbolNamespace,
				Position: Position{Line: lineNumber, Column: 1},
				EndPos:   Position{Line: lineNumber, Column: len(line)},
				Children: []*Symbol{},
			}

			if currentBlock != nil {
				currentBlock.Children = append(currentBlock.Children, symbol)
				symbol.Parent = currentBlock
			} else {
				root.Children = append(root.Children, symbol)
				symbol.Parent = root
			}

			if openBraces > 0 {
				currentBlock = symbol
				blockStack = append(blockStack, symbol)
				inLocalsBlock = true
			}
			continue
		}

		// Module blocks
		if matches := hclModuleBlockRe.FindStringSubmatch(line); matches != nil {
			moduleName := matches[2]
			symbol := &Symbol{
				Name:     "module." + moduleName,
				Type:     SymbolModule,
				Position: Position{Line: lineNumber, Column: 1},
				EndPos:   Position{Line: lineNumber, Column: len(line)},
				Children: []*Symbol{},
			}

			if currentBlock != nil {
				currentBlock.Children = append(currentBlock.Children, symbol)
				symbol.Parent = currentBlock
			} else {
				root.Children = append(root.Children, symbol)
				symbol.Parent = root
			}

			if openBraces > 0 {
				currentBlock = symbol
				blockStack = append(blockStack, symbol)
			}
			continue
		}

		// Provider blocks
		if matches := hclProviderBlockRe.FindStringSubmatch(line); matches != nil {
			providerName := matches[2]
			symbol := &Symbol{
				Name:     "provider." + providerName,
				Type:     SymbolInterface, // Providers are like interfaces
				Position: Position{Line: lineNumber, Column: 1},
				EndPos:   Position{Line: lineNumber, Column: len(line)},
				Children: []*Symbol{},
			}

			if currentBlock != nil {
				currentBlock.Children = append(currentBlock.Children, symbol)
				symbol.Parent = currentBlock
			} else {
				root.Children = append(root.Children, symbol)
				symbol.Parent = root
			}

			if openBraces > 0 {
				currentBlock = symbol
				blockStack = append(blockStack, symbol)
			}
			continue
		}

		// Terraform configuration block
		if hclTerraformBlockRe.MatchString(line) {
			symbol := &Symbol{
				Name:     "terraform",
				Type:     SymbolNamespace,
				Position: Position{Line: lineNumber, Column: 1},
				EndPos:   Position{Line: lineNumber, Column: len(line)},
				Children: []*Symbol{},
			}

			if currentBlock != nil {
				currentBlock.Children = append(currentBlock.Children, symbol)
				symbol.Parent = currentBlock
			} else {
				root.Children = append(root.Children, symbol)
				symbol.Parent = root
			}

			if openBraces > 0 {
				currentBlock = symbol
				blockStack = append(blockStack, symbol)
			}
			continue
		}

		// Provisioner blocks (nested)
		if matches := hclProvisionerRe.FindStringSubmatch(line); matches != nil && currentBlock != nil {
			provisionerType := matches[2]
			symbol := &Symbol{
				Name:     "provisioner." + provisionerType,
				Type:     SymbolMethod, // Provisioners are like methods
				Position: Position{Line: lineNumber, Column: 1},
				EndPos:   Position{Line: lineNumber, Column: len(line)},
				Children: []*Symbol{},
			}

			currentBlock.Children = append(currentBlock.Children, symbol)
			symbol.Parent = currentBlock

			if openBraces > 0 {
				currentBlock = symbol
				blockStack = append(blockStack, symbol)
			}
			continue
		}

		// Backend blocks (nested)
		if matches := hclBackendRe.FindStringSubmatch(line); matches != nil && currentBlock != nil {
			backendType := matches[2]
			symbol := &Symbol{
				Name:     "backend." + backendType,
				Type:     SymbolStruct, // Backends are like structs
				Position: Position{Line: lineNumber, Column: 1},
				EndPos:   Position{Line: lineNumber, Column: len(line)},
				Children: []*Symbol{},
			}

			currentBlock.Children = append(currentBlock.Children, symbol)
			symbol.Parent = currentBlock

			if openBraces > 0 {
				currentBlock = symbol
				blockStack = append(blockStack, symbol)
			}
			continue
		}

		// Dynamic blocks (nested)
		if matches := hclDynamicBlockRe.FindStringSubmatch(line); matches != nil && currentBlock != nil {
			blockName := matches[2]
			symbol := &Symbol{
				Name:     "dynamic." + blockName,
				Type:     SymbolFunction, // Dynamic blocks are like functions
				Position: Position{Line: lineNumber, Column: 1},
				EndPos:   Position{Line: lineNumber, Column: len(line)},
				Children: []*Symbol{},
			}

			currentBlock.Children = append(currentBlock.Children, symbol)
			symbol.Parent = currentBlock

			if openBraces > 0 {
				currentBlock = symbol
				blockStack = append(blockStack, symbol)
			}
			continue
		}

		// Local variables (inside locals block)
		if inLocalsBlock && currentBlock != nil && currentBlock.Type == SymbolNamespace {
			if matches := hclLocalVarRe.FindStringSubmatch(line); matches != nil {
				varName := matches[1]
				symbol := &Symbol{
					Name:     "local." + varName,
					Type:     SymbolConst, // Locals are constants
					Position: Position{Line: lineNumber, Column: 1},
					EndPos:   Position{Line: lineNumber, Column: len(line)},
					Children: []*Symbol{},
				}

				currentBlock.Children = append(currentBlock.Children, symbol)
				symbol.Parent = currentBlock
				continue
			}
		}
	}

	return root, nil
}
