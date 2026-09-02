package llamington

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// perfEditTool is an expanded edit block with a 40-line diff — the shape that
// dominated long-session render time before the lexer and details caches.
func perfEditTool(id string) *ToolCallState {
	var oldLines, newLines []string
	for i := 0; i < 40; i++ {
		oldLines = append(oldLines, fmt.Sprintf("\tif x%d := compute(%d); x%d > 0 {", i, i, i))
		newLines = append(newLines, fmt.Sprintf("\tif x%d := computeFast(%d); x%d >= 0 {", i, i, i))
	}
	in, _ := json.Marshal(map[string]string{
		"file_path":  "/home/april/projects/ollama-acp/internal/llamington/model.go",
		"old_string": strings.Join(oldLines, "\n"),
		"new_string": strings.Join(newLines, "\n"),
	})
	out, _ := json.Marshal(map[string]string{"text": "Edited model.go (lines 100-140)"})
	return &ToolCallState{ID: id, Title: "edit", Status: "completed", RawInput: string(in), RawOutput: string(out), Expanded: true}
}

// perfTranscript builds a synthetic long session: n rounds of (user prompt,
// assistant markdown, an expanded edit diff, a collapsed read), roughly the
// shape of a long tool-heavy coding session.
func perfTranscript(n int) Model {
	m := newStreamingTestModel()
	m.width, m.height = 160, 50
	m.viewport.Width, m.viewport.Height = 160, 44
	m.updateMarkdownRenderer()

	readOut, _ := json.Marshal(map[string]string{"text": strings.Repeat("some line of file content here\n", 400)})
	readIn, _ := json.Marshal(map[string]string{"file_path": "/home/april/projects/ollama-acp/internal/llamington/model.go"})
	md := strings.Repeat("Here is a paragraph of **assistant** prose with `code` and a list:\n\n- one\n- two\n\n```go\nfunc f() {}\n```\n\n", 4)

	for i := 0; i < n; i++ {
		edit := perfEditTool(fmt.Sprintf("e%d", i))
		read := &ToolCallState{ID: fmt.Sprintf("r%d", i), Title: "read", Status: "completed", RawInput: string(readIn), RawOutput: string(readOut)}
		m.toolCalls[edit.ID] = edit
		m.toolCalls[read.ID] = read
		m.messages = append(m.messages,
			ChatMessage{Role: "user", Content: fmt.Sprintf("please do step %d", i), Timestamp: time.Now()},
			ChatMessage{Role: "assistant", Content: md, Timestamp: time.Now()},
			ChatMessage{Role: "tool", ToolCall: edit, Timestamp: time.Now()},
			ChatMessage{Role: "tool", ToolCall: read, Timestamp: time.Now()},
		)
	}
	return m
}

// BenchmarkRenderChatWarm is the steady-state cost of a full transcript
// re-render (spinner tick during tool activity, hover transition while
// scrolling) once every per-message cache is populated.
func BenchmarkRenderChatWarm(b *testing.B) {
	m := perfTranscript(50)
	m.renderChat()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.renderChat()
	}
}

// BenchmarkRenderChatCold is the first render of a resumed session: every
// cache misses. This is the bound on how long /resume of a long transcript
// takes to paint.
func BenchmarkRenderChatCold(b *testing.B) {
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		m := perfTranscript(50)
		b.StartTimer()
		m.renderChat()
	}
}

// BenchmarkToolBlockEditExpanded is one expanded edit block rendered fresh
// (cache miss), which is dominated by per-line syntax highlighting.
func BenchmarkToolBlockEditExpanded(b *testing.B) {
	m := newStreamingTestModel()
	m.width = 160
	tc := perfEditTool("e")
	for i := 0; i < b.N; i++ {
		tc.detailsValid = false
		m.renderToolCall(tc)
	}
}

// TestToolDetailsCacheInvalidation guards the cache key: the body must be
// rebuilt when any input that changes the rendering changes, and reused when
// nothing has.
func TestToolDetailsCacheInvalidation(t *testing.T) {
	m := newStreamingTestModel()
	m.width = 160
	tc := perfEditTool("e")

	first := m.renderToolDetailsCached(tc)
	if !tc.detailsValid {
		t.Fatal("cache not populated after first render")
	}
	if got := m.renderToolDetailsCached(tc); got != first {
		t.Error("second render with unchanged inputs differs from the first")
	}

	// Narrow enough that the ~40-column diff lines are truncated: without a
	// color profile (as under `go test`) lines aren't padded to the width, so
	// a merely smaller width would render identically.
	m.width = 40
	narrow := m.renderToolDetailsCached(tc)
	if narrow == first {
		t.Error("width change did not rebuild the cached details")
	}

	tc.RawOutput = strings.Replace(tc.RawOutput, "100-140", "200-240", 1)
	if got := m.renderToolDetailsCached(tc); got == narrow {
		t.Error("raw output change did not rebuild the cached details")
	}
}
