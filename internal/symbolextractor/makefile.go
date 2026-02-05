package symbolextractor

import (
	"bufio"
	"strings"
	"unicode"
)

// BuildMakefileSymbolTree parses Makefile source code and builds a hierarchical symbol tree
func BuildMakefileSymbolTree(source []rune) (*Symbol, error) {
	// Convert runes to string for parsing
	sourceStr := string(source)

	// Create root symbol
	root := &Symbol{
		Name:     "Makefile",
		Type:     SymbolModule,
		Language: LangMakefile,
		Position: Position{Line: 1, Column: 1},
		Children: []*Symbol{},
	}

	// Set language for entire tree
	defer root.SetLanguage(LangMakefile)

	// Parse the Makefile
	scanner := bufio.NewScanner(strings.NewReader(sourceStr))
	lineNum := 0

	// Track current target for updating end position when we see recipe lines
	var currentTarget *Symbol

	for scanner.Scan() {
		lineNum++
		line := scanner.Text()

		// Skip empty lines
		if len(line) == 0 {
			continue
		}

		// Check if line starts with tab or spaces (recipe line)
		if len(line) > 0 && (line[0] == '\t' || (len(line) > 0 && line[0] == ' ')) {
			// This is a recipe line
			if currentTarget != nil {
				// Update end position to include recipe
				// Use rune count for correct column position
				lineRunes := []rune(line)
				currentTarget.EndPos = Position{Line: lineNum, Column: len(lineRunes) + 1}
			}
			continue
		}

		// Not a recipe line, reset current target
		currentTarget = nil

		// Skip comments (lines starting with #)
		trimmedLine := strings.TrimSpace(line)
		if strings.HasPrefix(trimmedLine, "#") {
			continue
		}

		// Check for variable assignment (VAR = value or VAR := value)
		if varSymbol := parseVariableAssignment(line, lineNum); varSymbol != nil {
			root.Children = append(root.Children, varSymbol)
			continue
		}

		// Check for target rule (target: dependencies)
		if targetSymbol := parseTargetRule(line, lineNum); targetSymbol != nil {
			root.Children = append(root.Children, targetSymbol)
			currentTarget = targetSymbol
			continue
		}
	}

	// Set end position for root
	root.EndPos = Position{Line: lineNum, Column: 1}

	return root, nil
}

// parseVariableAssignment parses a variable assignment line
func parseVariableAssignment(line string, lineNum int) *Symbol {
	// Look for = or := assignment
	// Order matters: check longer operators first
	assignmentOps := []string{":=", "?=", "+=", "="}

	for _, op := range assignmentOps {
		if idx := strings.Index(line, op); idx > 0 {
			// Get variable name (everything before the operator)
			varName := strings.TrimSpace(line[:idx])

			// Skip if it looks like a target rule (contains colon before equals)
			if strings.Contains(varName, ":") {
				continue
			}

			// Validate variable name (should start with letter, underscore, or Unicode letter)
			if len(varName) > 0 {
				firstRune := []rune(varName)[0]
				if unicode.IsLetter(firstRune) || firstRune == '_' {
					// Find the actual start position of the variable name in the line
					// We need to count runes, not bytes, for correct column position
					lineRunes := []rune(line)
					varRunes := []rune(varName)

					// Find where the variable name starts in the line (in runes)
					varStartCol := -1
					for i := 0; i <= len(lineRunes)-len(varRunes); i++ {
						if string(lineRunes[i:i+len(varRunes)]) == varName {
							varStartCol = i + 1 // Convert to 1-based column
							break
						}
					}

					if varStartCol == -1 {
						varStartCol = 1 // Fallback to start of line
					}

					varEndCol := varStartCol + len(varRunes)

					return &Symbol{
						Name:     varName,
						Type:     SymbolVariable,
						Position: Position{Line: lineNum, Column: varStartCol},
						EndPos:   Position{Line: lineNum, Column: varEndCol},
					}
				}
			}
		}
	}

	return nil
}

// parseTargetRule parses a target rule line
func parseTargetRule(line string, lineNum int) *Symbol {
	// Look for colon that indicates a target rule
	colonIdx := strings.Index(line, ":")
	if colonIdx <= 0 {
		return nil
	}

	// Get the target name (everything before the colon)
	targetPart := strings.TrimSpace(line[:colonIdx])

	// Skip if it's a variable assignment with := or other operators
	if strings.Contains(line, ":=") || strings.Contains(line, "::") {
		// Check if this is actually a double-colon rule
		if strings.HasPrefix(line[colonIdx:], "::") {
			// This is a double-colon rule, treat it as a target
			targetPart = strings.TrimSpace(line[:colonIdx])
		} else {
			return nil
		}
	}

	// Handle multiple targets (space-separated)
	targets := strings.Fields(targetPart)
	if len(targets) == 0 {
		return nil
	}

	// For now, we'll create a symbol for the first target
	// In makefiles, multiple targets on one line share the same recipe
	targetName := targets[0]

	// Skip special targets that start with . but keep .PHONY declarations
	if strings.HasPrefix(targetName, ".") && targetName != ".PHONY" {
		// Still create symbols for special targets like .DEFAULT, .PRECIOUS, etc.
		// as they are valid makefile targets
	}

	// Determine symbol type based on target name
	symbolType := SymbolFunction // Using Function type for targets as they're executable

	// Special handling for .PHONY targets
	if targetName == ".PHONY" {
		symbolType = SymbolConst // Use Const for special declarations
	}

	// Find the actual start position of the target name in the line
	// We need to count runes, not bytes, for correct column position
	lineRunes := []rune(line)
	targetRunes := []rune(targetName)

	// Find where the target name starts in the line (in runes)
	targetStartCol := -1
	for i := 0; i <= len(lineRunes)-len(targetRunes); i++ {
		if string(lineRunes[i:i+len(targetRunes)]) == targetName {
			targetStartCol = i + 1 // Convert to 1-based column
			break
		}
	}

	if targetStartCol == -1 {
		targetStartCol = 1 // Fallback to start of line
	}

	targetEndCol := targetStartCol + len(targetRunes)

	return &Symbol{
		Name:     targetName,
		Type:     symbolType,
		Position: Position{Line: lineNum, Column: targetStartCol},
		EndPos:   Position{Line: lineNum, Column: targetEndCol},
	}
}
