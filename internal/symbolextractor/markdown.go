package symbolextractor

import (
	"strings"
)

// BuildMarkdownSymbolTree extracts headings from a Markdown document to build a symbol tree
func BuildMarkdownSymbolTree(source []rune) (*Symbol, error) {
	sourceStr := string(source)
	lines := strings.Split(sourceStr, "\n")

	// Create root symbol
	root := &Symbol{
		Name:     "Document",
		Type:     SymbolModule,
		Language: LangMarkdown,
		Position: Position{Line: 1, Column: 1},
		Children: []*Symbol{},
	}

	// Set language for entire tree
	defer root.SetLanguage(LangMarkdown)

	// Stack to track heading hierarchy
	// Each element is a pointer to a symbol and its heading level
	type stackEntry struct {
		symbol *Symbol
		level  int
	}
	stack := []stackEntry{{symbol: root, level: 0}}

	// Track which lines are inside code blocks for Setext heading detection
	lineInCodeBlock := make(map[int]bool)

	// First pass: identify which lines are in code blocks
	tempInCodeBlock := false
	tempDelimiter := ""
	for lineNum, line := range lines {
		trimmedLine := strings.TrimSpace(line)

		// Check for code block delimiters (``` or ~~~)
		if strings.HasPrefix(trimmedLine, "```") || strings.HasPrefix(trimmedLine, "~~~") {
			if !tempInCodeBlock {
				// Entering a code block
				tempInCodeBlock = true
				if strings.HasPrefix(trimmedLine, "```") {
					tempDelimiter = "```"
				} else {
					tempDelimiter = "~~~"
				}
			} else if strings.HasPrefix(trimmedLine, tempDelimiter) {
				// Exiting a code block
				tempInCodeBlock = false
				tempDelimiter = ""
			}
			lineInCodeBlock[lineNum] = true // Mark delimiter lines as in code block too
		} else if tempInCodeBlock {
			lineInCodeBlock[lineNum] = true
		}
	}

	// Second pass: extract headings
	for lineNum, line := range lines {
		trimmedLine := strings.TrimSpace(line)

		// Skip lines in code blocks
		if lineInCodeBlock[lineNum] {
			continue
		}

		// Skip empty lines
		if trimmedLine == "" {
			continue
		}

		// Check for ATX-style headings (# Heading)
		if strings.HasPrefix(line, "#") {
			level := 0
			for i, ch := range line {
				if ch == '#' {
					level++
				} else if ch == ' ' || ch == '\t' {
					// Found space after hashes
					if level > 0 && level <= 6 {
						// Extract heading text
						headingText := strings.TrimSpace(line[i+1:])

						// Remove trailing hashes if present (e.g., "## Heading ##")
						headingText = strings.TrimRight(headingText, "#")
						headingText = strings.TrimSpace(headingText)

						if headingText != "" {
							// Create symbol for this heading
							symbol := &Symbol{
								Name:     headingText,
								Type:     getHeadingSymbolType(level),
								Position: Position{Line: lineNum + 1, Column: 1},
								EndPos:   Position{Line: lineNum + 1, Column: len(line)},
								Children: []*Symbol{},
							}

							// Find parent based on heading level
							// Pop stack until we find a heading with lower level
							for len(stack) > 1 && stack[len(stack)-1].level >= level {
								stack = stack[:len(stack)-1]
							}

							// Add as child to current stack top
							parent := stack[len(stack)-1].symbol
							parent.Children = append(parent.Children, symbol)
							symbol.Parent = parent

							// Push this heading onto stack
							stack = append(stack, stackEntry{symbol: symbol, level: level})
						}
					}
					break
				} else {
					// Found non-hash, non-space character - not a valid heading
					break
				}
			}
		}

		// Check for Setext-style headings (underline with = or -)
		if lineNum > 0 && !lineInCodeBlock[lineNum-1] {
			prevLine := strings.TrimSpace(lines[lineNum-1])
			// Make sure previous line wasn't empty, wasn't an ATX heading, and wasn't a code block delimiter
			if prevLine != "" && !strings.HasPrefix(prevLine, "#") &&
			   !strings.HasPrefix(prevLine, "```") && !strings.HasPrefix(prevLine, "~~~") {
				if isSetext1(line) {
					// Level 1 heading with ===
					// Create symbol for previous line
					symbol := &Symbol{
						Name:     prevLine,
						Type:     SymbolHeading1,
						Position: Position{Line: lineNum, Column: 1}, // Use previous line number
						EndPos:   Position{Line: lineNum + 1, Column: len(line)},
						Children: []*Symbol{},
					}

					// Find parent - level 1 headings go directly under root
					for len(stack) > 1 && stack[len(stack)-1].level >= 1 {
						stack = stack[:len(stack)-1]
					}

					parent := stack[len(stack)-1].symbol
					parent.Children = append(parent.Children, symbol)
					symbol.Parent = parent

					stack = append(stack, stackEntry{symbol: symbol, level: 1})
				} else if isSetext2(line) {
					// Level 2 heading with ---
					symbol := &Symbol{
						Name:     prevLine,
						Type:     SymbolHeading2,
						Position: Position{Line: lineNum, Column: 1},
						EndPos:   Position{Line: lineNum + 1, Column: len(line)},
						Children: []*Symbol{},
					}

					// Find parent
					for len(stack) > 1 && stack[len(stack)-1].level >= 2 {
						stack = stack[:len(stack)-1]
					}

					parent := stack[len(stack)-1].symbol
					parent.Children = append(parent.Children, symbol)
					symbol.Parent = parent

					stack = append(stack, stackEntry{symbol: symbol, level: 2})
				}
			}
		}
	}

	// Update end position of root
	if len(lines) > 0 {
		root.EndPos = Position{Line: len(lines), Column: len(lines[len(lines)-1])}
	}

	return root, nil
}

// getHeadingSymbolType returns the appropriate symbol type for a heading level
func getHeadingSymbolType(level int) SymbolType {
	switch level {
	case 1:
		return SymbolHeading1
	case 2:
		return SymbolHeading2
	case 3:
		return SymbolHeading3
	case 4:
		return SymbolHeading4
	case 5:
		return SymbolHeading5
	case 6:
		return SymbolHeading6
	default:
		return SymbolHeading1 // Fallback, shouldn't happen
	}
}

// isSetext1 checks if a line is a Setext level 1 underline (===)
func isSetext1(line string) bool {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) < 1 {
		return false
	}

	for _, ch := range trimmed {
		if ch != '=' {
			return false
		}
	}
	return true
}

// isSetext2 checks if a line is a Setext level 2 underline (---)
func isSetext2(line string) bool {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) < 1 {
		return false
	}

	// Check if it's all dashes, but beware of horizontal rules
	// A horizontal rule needs at least 3 dashes, but can have spaces between them
	// For a Setext heading, we want a continuous line of dashes
	dashCount := 0
	for _, ch := range trimmed {
		if ch == '-' {
			dashCount++
		} else {
			return false
		}
	}

	// Accept any number of continuous dashes as a Setext heading
	return dashCount >= 1
}
