package acptools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeWhitespace(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "no change needed",
			input:    "hello world",
			expected: "hello world",
		},
		{
			name:     "collapse multiple spaces",
			input:    "hello    world",
			expected: "hello world",
		},
		{
			name:     "tabs to space",
			input:    "hello\tworld",
			expected: "hello world",
		},
		{
			name:     "mixed tabs and spaces",
			input:    "hello \t  \t world",
			expected: "hello world",
		},
		{
			name:     "trim trailing whitespace",
			input:    "hello world   ",
			expected: "hello world",
		},
		{
			name:     "preserve leading space as single",
			input:    "    hello",
			expected: " hello",
		},
		{
			name:     "multiline with varied indentation",
			input:    "func foo() {\n\t\treturn 1\n\t}",
			expected: "func foo() {\n return 1\n }",
		},
		{
			name:     "multiline with trailing spaces",
			input:    "line1   \nline2\t\t\nline3",
			expected: "line1\nline2\nline3",
		},
		{
			name:     "empty string",
			input:    "",
			expected: "",
		},
		{
			name:     "only whitespace",
			input:    "   \t  ",
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := normalizeWhitespace(tt.input)
			if result != tt.expected {
				t.Errorf("normalizeWhitespace(%q) = %q, want %q", tt.input, result, tt.expected)
			}
		})
	}
}

func TestFindFuzzyWhitespaceMatch(t *testing.T) {
	tests := []struct {
		name        string
		content     string
		target      string
		expectFound bool
		expectMatch string
	}{
		{
			name:        "exact match returns exact",
			content:     "hello world",
			target:      "hello world",
			expectFound: true,
			expectMatch: "hello world",
		},
		{
			name:        "spaces vs tabs",
			content:     "func() {\n\treturn 1\n}",
			target:      "func() {\n    return 1\n}",
			expectFound: true,
			expectMatch: "func() {\n\treturn 1\n}",
		},
		{
			name:        "extra spaces in target",
			content:     "if (x == 1) {\n\treturn true;\n}",
			target:      "if (x == 1)   {\n  return true;\n}",
			expectFound: true,
			expectMatch: "if (x == 1) {\n\treturn true;\n}",
		},
		{
			name:        "trailing whitespace difference",
			content:     "hello world\nfoo bar",
			target:      "hello world   \nfoo bar",
			expectFound: true,
			expectMatch: "hello world\nfoo bar",
		},
		{
			name:        "no match - different content",
			content:     "hello world",
			target:      "goodbye world",
			expectFound: false,
			expectMatch: "",
		},
		{
			name:        "no match - different line count",
			content:     "line1\nline2",
			target:      "line1\nline2\nline3",
			expectFound: false,
			expectMatch: "",
		},
		{
			name:        "match in middle of file",
			content:     "header\n\nfunc foo() {\n\treturn 1\n}\n\nfooter",
			target:      "func foo() {\n  return 1\n}",
			expectFound: true,
			expectMatch: "func foo() {\n\treturn 1\n}",
		},
		{
			name:        "single line match in multiline content",
			content:     "line1\nline2\nline3",
			target:      "line2",
			expectFound: true,
			expectMatch: "line2",
		},
		{
			name:        "empty target",
			content:     "hello world",
			target:      "",
			expectFound: false, // empty target shouldn't match
			expectMatch: "",
		},
		{
			name:        "indentation normalization",
			content:     "class Foo:\n\t\tdef bar(self):\n\t\t\t\treturn 42",
			target:      "class Foo:\n  def bar(self):\n    return 42",
			expectFound: true,
			expectMatch: "class Foo:\n\t\tdef bar(self):\n\t\t\t\treturn 42",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			match, count := findFuzzyWhitespaceMatch(tt.content, tt.target)
			found := count > 0
			if found != tt.expectFound {
				t.Errorf("findFuzzyWhitespaceMatch() found = %v (count %d), want %v", found, count, tt.expectFound)
			}
			if found && match != tt.expectMatch {
				t.Errorf("findFuzzyWhitespaceMatch() match = %q, want %q", match, tt.expectMatch)
			}
		})
	}
}

func TestFuzzyMatchPreservesOriginalContent(t *testing.T) {
	// This test verifies that when we find a fuzzy match,
	// we return the ORIGINAL content from the file, not the normalized version
	content := "func example() {\n\t\tif true {\n\t\t\t\treturn \"hello\"\n\t\t}\n}"
	target := "func example() {\n  if true {\n    return \"hello\"\n  }\n}"

	match, count := findFuzzyWhitespaceMatch(content, target)
	if count == 0 {
		t.Fatal("expected to find a match")
	}
	if count != 1 {
		t.Fatalf("expected exactly one match, got %d", count)
	}

	// The match should be the original content with tabs, not spaces
	if match != content {
		t.Errorf("expected original content preserved\ngot:  %q\nwant: %q", match, content)
	}

	// Verify the match contains tabs (original) not spaces (target)
	if !contains(match, "\t") {
		t.Error("expected match to contain tabs from original content")
	}
}

func contains(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// TestFindFuzzyWhitespaceMatchCountsAllWindows verifies the ambiguity count:
// a target that matches two whitespace-normalized windows reports count 2.
func TestFindFuzzyWhitespaceMatchCountsAllWindows(t *testing.T) {
	// Tab-indented in the file, space-indented in the target: exact match would
	// fail, but both blocks match once whitespace is normalized.
	content := "func one() {\n\tvalue := compute()\n}\n\nfunc two() {\n\tvalue := compute()\n}\n"
	target := "    value := compute()"

	match, count := findFuzzyWhitespaceMatch(content, target)
	if count != 2 {
		t.Fatalf("count = %d, want 2", count)
	}
	// The returned match is the first window's ORIGINAL whitespace (a tab).
	if match != "\tvalue := compute()" {
		t.Errorf("match = %q, want tab-indented first window", match)
	}
}

// TestEditAmbiguousFuzzyMatchErrors verifies handleEdit refuses to edit when a
// fuzzy match is ambiguous, mirroring the exact-match multiple-occurrence guard.
func TestEditAmbiguousFuzzyMatchErrors(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)
	p := filepath.Join(dir, "f.go")
	orig := "func one() {\n\tvalue := compute()\n}\n\nfunc two() {\n\tvalue := compute()\n}\n"
	os.WriteFile(p, []byte(orig), 0644)

	res, err := handleEdit(context.Background(), mkReq(map[string]any{
		"file_path":  "f.go",
		"old_string": "    value := compute()", // space-indented, matches both blocks fuzzily
		"new_string": "value := recompute()",
	}))
	if err != nil {
		t.Fatalf("handleEdit err: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected ambiguity error, got success: %q", resultText(t, res))
	}
	if got := resultText(t, res); !strings.Contains(got, "appears 2 times") {
		t.Errorf("error = %q, want multiple-occurrence message", got)
	}
	// File must be untouched.
	if got := content(t, p); got != orig {
		t.Errorf("file changed on ambiguous edit: %q", got)
	}
}

// TestEditUniqueFuzzyMatchApplies verifies a single fuzzy match still edits.
func TestEditUniqueFuzzyMatchApplies(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)
	p := filepath.Join(dir, "f.go")
	orig := "func one() {\n\tvalue := compute()\n}\n"
	os.WriteFile(p, []byte(orig), 0644)

	res, err := handleEdit(context.Background(), mkReq(map[string]any{
		"file_path":  "f.go",
		"old_string": "    value := compute()", // space-indented, matches the single tab-indented block
		"new_string": "\tvalue := recompute()",
	}))
	if err != nil {
		t.Fatalf("handleEdit err: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error: %q", resultText(t, res))
	}
	want := "func one() {\n\tvalue := recompute()\n}\n"
	if got := content(t, p); got != want {
		t.Errorf("file = %q, want %q", got, want)
	}
}

// TestEditAbsentNewStringErrors verifies that omitting new_string entirely is a
// parameter error, not a silent deletion of the matched text.
func TestEditAbsentNewStringErrors(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)
	p := filepath.Join(dir, "f.txt")
	orig := "keep\nDELETEME\nkeep\n"
	os.WriteFile(p, []byte(orig), 0644)

	res, err := handleEdit(context.Background(), mkReq(map[string]any{
		"file_path":  "f.txt",
		"old_string": "DELETEME\n",
		// new_string intentionally absent
	}))
	if err != nil {
		t.Fatalf("handleEdit err: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected error for absent new_string, got success: %q", resultText(t, res))
	}
	if got := resultText(t, res); !strings.Contains(got, "new_string") {
		t.Errorf("error = %q, want it to mention new_string", got)
	}
	// The matched text must NOT have been deleted.
	if got := content(t, p); got != orig {
		t.Errorf("file changed despite absent new_string: %q", got)
	}
}

// TestEditExplicitEmptyNewStringDeletes verifies an explicitly empty new_string
// is a legitimate deletion.
func TestEditExplicitEmptyNewStringDeletes(t *testing.T) {
	dir := t.TempDir()
	withCWD(t, dir)
	p := filepath.Join(dir, "f.txt")
	os.WriteFile(p, []byte("keep\nDELETEME\nkeep\n"), 0644)

	res, err := handleEdit(context.Background(), mkReq(map[string]any{
		"file_path":  "f.txt",
		"old_string": "DELETEME\n",
		"new_string": "",
	}))
	if err != nil {
		t.Fatalf("handleEdit err: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error: %q", resultText(t, res))
	}
	if got := content(t, p); got != "keep\nkeep\n" {
		t.Errorf("file = %q, want deletion result", got)
	}
}
