package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// validators maps file extensions to validation functions.
// Each validator returns an error message (empty if valid) and an error if validation couldn't run.
var validators = map[string]func(filePath string) (string, error){
	".go":   validateGo,
	".py":   validatePython,
	".js":   validateJS,
	".ts":   validateTS,
	".json": validateJSON,
	".yaml": validateYAML,
	".yml":  validateYAML,
}

// validateFile runs the appropriate validator for the given file.
// Returns validation error message (empty if valid) and error if validation couldn't run.
func validateFile(filePath string) (string, error) {
	ext := filepath.Ext(filePath)
	if validator, ok := validators[ext]; ok {
		return validator(filePath)
	}
	return "", nil // No validator for this file type
}

// validateGo checks Go code using go vet on the containing package.
// Vetting the package (not a single file) avoids false errors from in-package dependencies.
// Falls back to vetting the single file if no go.mod is found (e.g. standalone scripts).
func validateGo(filePath string) (string, error) {
	pkgDir := filepath.Dir(filePath)

	// Try to vet the package first; fall back to single file if outside a module.
	cmd := exec.Command("go", "vet", ".")
	cmd.Dir = pkgDir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		// If there's no go.mod, fall back to vetting the individual file
		if strings.Contains(errMsg, "go.mod file not found") {
			return validateGoFile(filePath)
		}
		return cleanGoVetOutput(errMsg, err)
	}
	return "", nil
}

// validateGoFile vets a single Go file (used as fallback outside a module).
func validateGoFile(filePath string) (string, error) {
	cmd := exec.Command("go", "vet", filePath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		return cleanGoVetOutput(strings.TrimSpace(stderr.String()), err)
	}
	return "", nil
}

// cleanGoVetOutput strips noise from go vet stderr output.
func cleanGoVetOutput(errMsg string, err error) (string, error) {
	if errMsg != "" {
		lines := strings.Split(errMsg, "\n")
		var cleaned []string
		for _, line := range lines {
			if strings.HasPrefix(line, "#") {
				continue
			}
			if strings.HasPrefix(line, "vet: ") {
				line = strings.TrimPrefix(line, "vet: ")
			}
			if line != "" {
				cleaned = append(cleaned, line)
			}
		}
		if len(cleaned) > 0 {
			return strings.Join(cleaned, "\n"), nil
		}
	}
	return fmt.Sprintf("go vet error: %v", err), nil
}

// validatePython checks Python syntax using py_compile.
func validatePython(filePath string) (string, error) {
	// Try python3 first, fall back to python
	pythonCmd := "python3"
	if _, err := exec.LookPath("python3"); err != nil {
		if _, err := exec.LookPath("python"); err != nil {
			return "", nil // No Python available, skip validation
		}
		pythonCmd = "python"
	}

	cmd := exec.Command(pythonCmd, "-m", "py_compile", filePath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg != "" {
			return errMsg, nil
		}
		return fmt.Sprintf("python syntax check failed: %v", err), nil
	}
	return "", nil
}

// validateJS checks JavaScript syntax using node --check.
func validateJS(filePath string) (string, error) {
	if _, err := exec.LookPath("node"); err != nil {
		return "", nil // No Node.js available, skip validation
	}

	cmd := exec.Command("node", "--check", filePath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg != "" {
			return errMsg, nil
		}
		return fmt.Sprintf("node syntax check failed: %v", err), nil
	}
	return "", nil
}

// validateTS checks TypeScript syntax.
// Tries tsc --noEmit first, falls back to basic node --check (won't catch TS-specific errors).
func validateTS(filePath string) (string, error) {
	// Try tsc first for proper TypeScript checking
	if _, err := exec.LookPath("tsc"); err == nil {
		cmd := exec.Command("tsc", "--noEmit", "--allowJs", "--checkJs", filePath)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr

		err := cmd.Run()
		if err != nil {
			errMsg := strings.TrimSpace(stderr.String())
			if errMsg != "" {
				return errMsg, nil
			}
			return fmt.Sprintf("tsc check failed: %v", err), nil
		}
		return "", nil
	}

	// Fall back to node for basic syntax (won't catch TS-specific errors)
	return validateJS(filePath)
}

// validateJSON checks JSON syntax using Go's json.Unmarshal.
func validateJSON(filePath string) (string, error) {
	content, err := os.ReadFile(filePath)
	if err != nil {
		return "", fmt.Errorf("failed to read file: %w", err)
	}

	var v any
	if err := json.Unmarshal(content, &v); err != nil {
		// Extract useful error info
		if syntaxErr, ok := err.(*json.SyntaxError); ok {
			line, col := findJSONPosition(content, syntaxErr.Offset)
			return fmt.Sprintf("JSON syntax error at line %d, column %d: %s", line, col, syntaxErr.Error()), nil
		}
		return fmt.Sprintf("JSON parse error: %v", err), nil
	}
	return "", nil
}

// findJSONPosition converts a byte offset to line and column numbers.
func findJSONPosition(content []byte, offset int64) (line, col int) {
	line = 1
	col = 1
	for i := int64(0); i < offset && i < int64(len(content)); i++ {
		if content[i] == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	return line, col
}

// validateYAML checks YAML syntax using Go's yaml.v3.
func validateYAML(filePath string) (string, error) {
	content, err := os.ReadFile(filePath)
	if err != nil {
		return "", fmt.Errorf("failed to read file: %w", err)
	}

	var v any
	if err := yaml.Unmarshal(content, &v); err != nil {
		return fmt.Sprintf("YAML parse error: %v", err), nil
	}
	return "", nil
}

// getErrorContext extracts lines around the error location for context.
// Returns empty string if line number cannot be determined.
func getErrorContext(filePath string, errMsg string) string {
	lineNum := extractLineNumber(errMsg)
	if lineNum == 0 {
		return ""
	}

	file, err := os.Open(filePath)
	if err != nil {
		return ""
	}
	defer file.Close()

	// Read relevant lines (lineNum-2 to lineNum+2)
	scanner := bufio.NewScanner(file)
	var lines []string
	currentLine := 0

	startLine := lineNum - 2
	if startLine < 1 {
		startLine = 1
	}
	endLine := lineNum + 2

	for scanner.Scan() {
		currentLine++
		if currentLine >= startLine && currentLine <= endLine {
			marker := "  "
			if currentLine == lineNum {
				marker = "> "
			}
			lines = append(lines, fmt.Sprintf("%s%4d: %s", marker, currentLine, scanner.Text()))
		}
		if currentLine > endLine {
			break
		}
	}

	if len(lines) == 0 {
		return ""
	}

	return fmt.Sprintf("Context (lines %d-%d):\n%s", startLine, min(currentLine, endLine), strings.Join(lines, "\n"))
}

// extractLineNumber attempts to find a line number in an error message.
// Supports common formats: ":N:", "line N", "Line N", "(N,", etc.
func extractLineNumber(errMsg string) int {
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`:(\d+):`),          // file.go:47:15
		regexp.MustCompile(`:(\d+)\b`),         // file.go:47
		regexp.MustCompile(`line (\d+)`),       // line 47
		regexp.MustCompile(`Line (\d+)`),       // Line 47
		regexp.MustCompile(`\((\d+),`),         // (47, 15)
		regexp.MustCompile(`at line (\d+)`),    // at line 47
		regexp.MustCompile(`on line (\d+)`),    // on line 47
	}

	for _, re := range patterns {
		if match := re.FindStringSubmatch(errMsg); len(match) > 1 {
			if num, err := strconv.Atoi(match[1]); err == nil && num > 0 {
				return num
			}
		}
	}
	return 0
}

// formatValidationError creates a formatted validation error message with context.
func formatValidationError(filePath, validationErr string) string {
	var result strings.Builder
	result.WriteString("Syntax check failed:\n")
	result.WriteString(validationErr)

	if context := getErrorContext(filePath, validationErr); context != "" {
		result.WriteString("\n\n")
		result.WriteString(context)
	}

	return result.String()
}
