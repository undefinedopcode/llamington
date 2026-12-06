package acptools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

// resultText extracts the first text content block from a tool result.
func resultText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatalf("result has no content")
	}
	tc, ok := res.Content[0].(mcp.TextContent)
	if !ok {
		t.Fatalf("result content is not text: %T", res.Content[0])
	}
	return tc.Text
}

func TestHandleInsertTrailingNewlineCases(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		line    int
		content string
		want    string
		wantErr string // substring expected in error text; "" means success
	}{
		{
			name:    "trailing-nl insert at start",
			file:    "a\nb\nc\n",
			line:    1,
			content: "X\n",
			want:    "X\na\nb\nc\n",
		},
		{
			name:    "trailing-nl insert in middle",
			file:    "a\nb\nc\n",
			line:    2,
			content: "X\n",
			want:    "a\nX\nb\nc\n",
		},
		{
			name:    "trailing-nl insert at end (line == count+1)",
			file:    "a\nb\nc\n",
			line:    4,
			content: "X\n",
			want:    "a\nb\nc\nX\n",
		},
		{
			name:    "trailing-nl insert beyond end reports true count",
			file:    "a\nb\nc\n",
			line:    5,
			content: "X\n",
			wantErr: "beyond end of file (3 lines)",
		},
		{
			name:    "trailing-nl content without trailing newline",
			file:    "a\nb\n",
			line:    2,
			content: "X",
			want:    "a\nX\nb\n",
		},
		{
			name:    "trailing-nl multi-line content with trailing newline (no extra blank)",
			file:    "a\nb\n",
			line:    2,
			content: "X\nY\n",
			want:    "a\nX\nY\nb\n",
		},
		{
			name:    "no-trailing-nl insert at end preserves no trailing newline",
			file:    "a\nb",
			line:    3,
			content: "X\n",
			want:    "a\nb\nX",
		},
		{
			name:    "no-trailing-nl insert in middle preserves state",
			file:    "a\nb",
			line:    2,
			content: "X\n",
			want:    "a\nX\nb",
		},
		{
			name:    "no-trailing-nl beyond end reports true count",
			file:    "a\nb",
			line:    4,
			content: "X\n",
			wantErr: "beyond end of file (2 lines)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			withCWD(t, dir)
			p := filepath.Join(dir, "f.txt")
			if err := os.WriteFile(p, []byte(tt.file), 0644); err != nil {
				t.Fatalf("write: %v", err)
			}
			res, err := handleInsert(context.Background(), mkReq(map[string]any{
				"file_path": "f.txt",
				"line":      float64(tt.line),
				"content":   tt.content,
			}))
			if err != nil {
				t.Fatalf("handleInsert returned err: %v", err)
			}
			if tt.wantErr != "" {
				if !res.IsError {
					t.Fatalf("expected error, got success: %q", resultText(t, res))
				}
				if got := resultText(t, res); !strings.Contains(got, tt.wantErr) {
					t.Errorf("error = %q, want substring %q", got, tt.wantErr)
				}
				// File must be unchanged on error.
				if got := content(t, p); got != tt.file {
					t.Errorf("file changed on error: %q", got)
				}
				return
			}
			if res.IsError {
				t.Fatalf("unexpected error: %q", resultText(t, res))
			}
			if got := content(t, p); got != tt.want {
				t.Errorf("file = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHandleReplaceLinesTrailingNewlineCases(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		start   int
		end     int
		newC    string
		want    string
		wantErr string
	}{
		{
			name:  "trailing-nl replace last real line",
			file:  "a\nb\nc\n",
			start: 3, end: 3,
			newC: "Z\n",
			want: "a\nb\nZ\n",
		},
		{
			name:  "trailing-nl replace middle range",
			file:  "a\nb\nc\nd\n",
			start: 2, end: 3,
			newC: "X\n",
			want: "a\nX\nd\n",
		},
		{
			name:  "trailing-nl replacement newline does not add blank",
			file:  "a\nb\nc\n",
			start: 2, end: 2,
			newC: "X\n",
			want: "a\nX\nc\n",
		},
		{
			name:  "trailing-nl delete via empty new_content",
			file:  "a\nb\nc\n",
			start: 2, end: 2,
			newC: "",
			want: "a\nc\n",
		},
		{
			name:  "trailing-nl end_line at phantom line rejected with true count",
			file:  "a\nb\nc\n",
			start: 4, end: 4,
			newC:    "X\n",
			wantErr: "beyond end of file (3 lines)",
		},
		{
			name:  "no-trailing-nl replace last preserves state",
			file:  "a\nb\nc",
			start: 3, end: 3,
			newC: "Z\n",
			want: "a\nb\nZ",
		},
		{
			name:  "no-trailing-nl end beyond reports true count",
			file:  "a\nb",
			start: 3, end: 3,
			newC:    "X\n",
			wantErr: "beyond end of file (2 lines)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			withCWD(t, dir)
			p := filepath.Join(dir, "f.txt")
			if err := os.WriteFile(p, []byte(tt.file), 0644); err != nil {
				t.Fatalf("write: %v", err)
			}
			res, err := handleReplaceLines(context.Background(), mkReq(map[string]any{
				"file_path":   "f.txt",
				"start_line":  float64(tt.start),
				"end_line":    float64(tt.end),
				"new_content": tt.newC,
			}))
			if err != nil {
				t.Fatalf("handleReplaceLines returned err: %v", err)
			}
			if tt.wantErr != "" {
				if !res.IsError {
					t.Fatalf("expected error, got success: %q", resultText(t, res))
				}
				if got := resultText(t, res); !strings.Contains(got, tt.wantErr) {
					t.Errorf("error = %q, want substring %q", got, tt.wantErr)
				}
				if got := content(t, p); got != tt.file {
					t.Errorf("file changed on error: %q", got)
				}
				return
			}
			if res.IsError {
				t.Fatalf("unexpected error: %q", resultText(t, res))
			}
			if got := content(t, p); got != tt.want {
				t.Errorf("file = %q, want %q", got, tt.want)
			}
		})
	}
}
