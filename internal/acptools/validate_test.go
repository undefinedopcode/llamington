package acptools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

func TestValidateGo(t *testing.T) {
	// Create a temporary file with broken Go code
	tmpDir := t.TempDir()
	brokenFile := filepath.Join(tmpDir, "broken.go")

	// Missing closing brace - actual syntax error
	brokenCode := `package main

func main() {
	x := 1
	if x == 1 {
		fmt.Println(x)
	// missing closing brace for if
}
`
	if err := os.WriteFile(brokenFile, []byte(brokenCode), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	errMsg, err := validateGo(brokenFile)
	if err != nil {
		t.Fatalf("validateGo error: %v", err)
	}
	if errMsg == "" {
		t.Error("expected validation error for broken Go code, got none")
	}
	// Should mention line 8 (EOF error due to missing brace)
	if !strings.Contains(errMsg, "8") && !strings.Contains(errMsg, "expected") {
		t.Errorf("expected error to mention line number or 'expected', got: %s", errMsg)
	}
}

func TestValidateJSON(t *testing.T) {
	tmpDir := t.TempDir()
	brokenFile := filepath.Join(tmpDir, "broken.json")

	brokenJSON := `{
  "name": "test"
  "missing": "comma"
}`
	if err := os.WriteFile(brokenFile, []byte(brokenJSON), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	errMsg, err := validateJSON(brokenFile)
	if err != nil {
		t.Fatalf("validateJSON error: %v", err)
	}
	if errMsg == "" {
		t.Error("expected validation error for broken JSON, got none")
	}
	if !strings.Contains(errMsg, "line 3") {
		t.Errorf("expected error to mention line 3, got: %s", errMsg)
	}
}

func TestValidateYAML(t *testing.T) {
	tmpDir := t.TempDir()
	brokenFile := filepath.Join(tmpDir, "broken.yaml")

	brokenYAML := `name: test
  bad indent: here
`
	if err := os.WriteFile(brokenFile, []byte(brokenYAML), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	errMsg, err := validateYAML(brokenFile)
	if err != nil {
		t.Fatalf("validateYAML error: %v", err)
	}
	if errMsg == "" {
		t.Error("expected validation error for broken YAML, got none")
	}
}

func TestExtractLineNumber(t *testing.T) {
	tests := []struct {
		errMsg   string
		expected int
	}{
		{"file.go:47:15: undefined: foo", 47},
		{"file.go:123: syntax error", 123},
		{"line 42: something wrong", 42},
		{"Line 99 has an error", 99},
		{"error at (10, 5)", 10},
		{"SyntaxError at line 77", 77},
		{"no line number here", 0},
	}

	for _, tt := range tests {
		got := extractLineNumber(tt.errMsg)
		if got != tt.expected {
			t.Errorf("extractLineNumber(%q) = %d, want %d", tt.errMsg, got, tt.expected)
		}
	}
}

func TestGetErrorContext(t *testing.T) {
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.txt")

	content := `line 1
line 2
line 3
line 4
line 5
line 6
line 7
`
	if err := os.WriteFile(testFile, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	context := getErrorContext(testFile, "error at line 4")
	if context == "" {
		t.Error("expected context output, got empty string")
	}
	if !strings.Contains(context, "line 4") {
		t.Errorf("context should contain 'line 4', got: %s", context)
	}
	if !strings.Contains(context, ">") {
		t.Errorf("context should have error marker '>': %s", context)
	}
}

// TestGetErrorContextFiltersOtherFile is the TOOL-5 fix: go vet runs
// package-wide, so an error from ANOTHER file must not be contextualized using
// the edited file's lines.
func TestGetErrorContextFiltersOtherFile(t *testing.T) {
	tmpDir := t.TempDir()
	edited := filepath.Join(tmpDir, "edited.go")
	if err := os.WriteFile(edited, []byte("l1\nl2\nl3\nl4\nl5\nl6\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Vet-style error attributed to a DIFFERENT file.
	errMsg := "./other.go:3:2: undefined: foo"
	if ctx := getErrorContext(edited, errMsg); ctx != "" {
		t.Errorf("expected no context for error in another file, got:\n%s", ctx)
	}
}

// TestGetErrorContextMatchesEditedFile verifies context IS shown when the vet
// error belongs to the edited file.
func TestGetErrorContextMatchesEditedFile(t *testing.T) {
	tmpDir := t.TempDir()
	edited := filepath.Join(tmpDir, "edited.go")
	if err := os.WriteFile(edited, []byte("l1\nl2\nl3\nl4\nl5\nl6\n"), 0644); err != nil {
		t.Fatal(err)
	}

	errMsg := "./edited.go:3:2: undefined: foo"
	ctx := getErrorContext(edited, errMsg)
	if ctx == "" {
		t.Fatal("expected context for error in the edited file")
	}
	if !strings.Contains(ctx, "l3") {
		t.Errorf("context should include line 3, got:\n%s", ctx)
	}
}

// TestGetErrorContextFileRefWrongFileNoFallback verifies that when output IS
// file-attributed but no line references the edited file, we do NOT fall back
// to a bare "line N" match from the same message.
func TestGetErrorContextFileRefWrongFileNoFallback(t *testing.T) {
	tmpDir := t.TempDir()
	edited := filepath.Join(tmpDir, "edited.go")
	if err := os.WriteFile(edited, []byte("l1\nl2\nl3\nl4\nl5\nl6\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// File-attributed to other.go, but also contains a stray "line 2".
	errMsg := "./other.go:5:2: something about line 2"
	if ctx := getErrorContext(edited, errMsg); ctx != "" {
		t.Errorf("expected no context, got:\n%s", ctx)
	}
}

func TestValidateFileNoValidator(t *testing.T) {
	// Files without validators should return empty
	errMsg, err := validateFile("/some/file.txt")
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	if errMsg != "" {
		t.Errorf("expected empty errMsg for .txt file, got: %s", errMsg)
	}
}

func TestParamError(t *testing.T) {
	received := map[string]any{
		"file_path":  "test.go",
		"new_string": "replacement",
	}
	result := paramError("old_string", received,
		[]string{"file_path", "old_string", "new_string"},
		[]string{"replace_all"},
		`{"file_path": "main.go", "old_string": "old", "new_string": "new"}`)

	if !result.IsError {
		t.Error("expected IsError to be true")
	}
	if len(result.Content) != 1 {
		t.Fatalf("expected 1 content item, got %d", len(result.Content))
	}

	text := result.Content[0].(mcp.TextContent).Text

	// Check all required parts are present
	checks := []string{
		"Missing required parameter: old_string",
		"file_path",
		"new_string",
		"Required:",
		"Optional: replace_all",
		"Example:",
	}
	for _, check := range checks {
		if !strings.Contains(text, check) {
			t.Errorf("expected error to contain %q, got:\n%s", check, text)
		}
	}
}

func TestParamErrorTruncatesLongStrings(t *testing.T) {
	longString := strings.Repeat("a", 100)
	received := map[string]any{
		"content": longString,
	}
	result := paramError("file_path", received,
		[]string{"file_path", "content"},
		nil,
		`{"file_path": "test.txt", "content": "..."}`)

	text := result.Content[0].(mcp.TextContent).Text

	// Should contain truncated string (40 chars + "...")
	if strings.Contains(text, longString) {
		t.Error("expected long string to be truncated")
	}
	if !strings.Contains(text, "...") {
		t.Error("expected truncation indicator '...'")
	}
}

func TestFindNearbyContentHint(t *testing.T) {
	content := `package main

func handleFoo() {
	// do foo stuff
}

func handleBar() {
	// do bar stuff
}

func handleBaz() {
	// do baz stuff
}
`
	// Looking for handleBar but with wrong content
	target := `func handleBar() {
	// wrong content here
}`
	hint := findNearbyContentHint(content, target)

	if hint == "" {
		t.Error("expected to find nearby content hint")
	}
	if !strings.Contains(hint, "handleBar") {
		t.Errorf("hint should mention handleBar, got: %s", hint)
	}
	if !strings.Contains(hint, "Similar content found") {
		t.Errorf("hint should have header, got: %s", hint)
	}
}

func TestFindNearbyContentHintNoMatch(t *testing.T) {
	content := `package main

func main() {
	fmt.Println("hello")
}
`
	// Looking for something completely unrelated
	target := "xyzzyNotInFile"
	hint := findNearbyContentHint(content, target)

	if hint != "" {
		t.Errorf("expected no hint for unrelated content, got: %s", hint)
	}
}

// insertFixture is a small file whose marker comment sits on line 3.
const insertFixture = `package main

// --- Marker ---

func main() {
}
`

func TestHandleInsert(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.go")

	if err := os.WriteFile(testFile, []byte(insertFixture), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	// Insert before the marker (line 3).
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{
		"file_path": testFile,
		"line":      float64(3),
		"content":   "// inserted before",
	}

	result, err := handleInsert(ctx, req)
	if err != nil {
		t.Fatalf("handleInsert error: %v", err)
	}
	if result.IsError {
		t.Fatalf("expected success, got error: %v", result.Content)
	}

	content, _ := os.ReadFile(testFile)
	if !strings.Contains(string(content), "// inserted before\n// --- Marker ---") {
		t.Errorf("content not inserted before line 3: %s", content)
	}
}

func TestHandleInsertAfter(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.go")

	if err := os.WriteFile(testFile, []byte(insertFixture), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	// Inserting before line 4 places content immediately after the marker.
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{
		"file_path": testFile,
		"line":      float64(4),
		"content":   "// inserted after",
	}

	result, err := handleInsert(ctx, req)
	if err != nil {
		t.Fatalf("handleInsert error: %v", err)
	}
	if result.IsError {
		t.Fatalf("expected success, got error: %v", result.Content)
	}

	content, _ := os.ReadFile(testFile)
	if !strings.Contains(string(content), "// --- Marker ---\n// inserted after") {
		t.Errorf("content not inserted after the marker: %s", content)
	}
}

func TestHandleInsertRequiresLine(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.go")

	if err := os.WriteFile(testFile, []byte(insertFixture), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	// Omitting the required line number should produce a parameter error.
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{
		"file_path": testFile,
		"content":   "// no line given",
	}

	result, err := handleInsert(ctx, req)
	if err != nil {
		t.Fatalf("handleInsert error: %v", err)
	}
	if !result.IsError {
		t.Fatal("expected error when line is missing")
	}
	text := result.Content[0].(mcp.TextContent).Text
	if !strings.Contains(text, "line") {
		t.Errorf("error should mention the missing 'line' parameter, got: %s", text)
	}
}

func TestHandleInsertBeyondEOF(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.go")

	if err := os.WriteFile(testFile, []byte(insertFixture), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{
		"file_path": testFile,
		"line":      float64(9999),
		"content":   "// too far",
	}

	result, err := handleInsert(ctx, req)
	if err != nil {
		t.Fatalf("handleInsert error: %v", err)
	}
	if !result.IsError {
		t.Fatal("expected error for line beyond end of file")
	}
}
