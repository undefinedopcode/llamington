package main

import (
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
		name          string
		content       string
		target        string
		expectFound   bool
		expectMatch   string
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
			match, found := findFuzzyWhitespaceMatch(tt.content, tt.target)
			if found != tt.expectFound {
				t.Errorf("findFuzzyWhitespaceMatch() found = %v, want %v", found, tt.expectFound)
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

	match, found := findFuzzyWhitespaceMatch(content, target)
	if !found {
		t.Fatal("expected to find a match")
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
