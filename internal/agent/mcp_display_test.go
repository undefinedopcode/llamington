package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

func userAnnotatedText(text string) mcp.TextContent {
	return mcp.TextContent{
		Annotated: mcp.Annotated{
			Annotations: &mcp.Annotations{Audience: []mcp.Role{mcp.RoleUser}},
		},
		Type: "text",
		Text: text,
	}
}

// TestSplitMCPContentExcludesDisplayFromModel verifies that a display-only
// (Audience:["user"]) content item is routed to the display payload and kept
// out of the model-facing text — mirroring what replace_lines emits.
func TestSplitMCPContentExcludesDisplayFromModel(t *testing.T) {
	result := &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.TextContent{Type: "text", Text: "Replaced lines 2-2 (new lines 2-2)"},
			userAnnotatedText(`{"old_content":"b\n"}`),
		},
	}

	modelText, display := splitMCPContent(result)

	if strings.Contains(modelText, "old_content") {
		t.Fatalf("model-facing text leaked display payload: %q", modelText)
	}
	if modelText != "Replaced lines 2-2 (new lines 2-2)" {
		t.Errorf("model text = %q, want the prose message", modelText)
	}
	if display != `{"old_content":"b\n"}` {
		t.Errorf("display = %q, want the old_content JSON", display)
	}
}

// TestIsDisplayOnly covers the audience classification rules.
func TestIsDisplayOnly(t *testing.T) {
	cases := []struct {
		name     string
		audience []mcp.Role
		nilAnnot bool
		want     bool
	}{
		{name: "no annotation", nilAnnot: true, want: false},
		{name: "empty audience", audience: nil, want: false},
		{name: "user only", audience: []mcp.Role{mcp.RoleUser}, want: true},
		{name: "user and assistant", audience: []mcp.Role{mcp.RoleUser, mcp.RoleAssistant}, want: false},
		{name: "assistant only", audience: []mcp.Role{mcp.RoleAssistant}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item := mcp.TextContent{Type: "text", Text: "x"}
			if !tc.nilAnnot {
				item.Annotations = &mcp.Annotations{Audience: tc.audience}
			}
			if got := isDisplayOnly(item); got != tc.want {
				t.Errorf("isDisplayOnly = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestExecuteToolReturnsDisplayPayload verifies the side channel round-trips
// through executeTool: a handler that records a display payload has it surfaced
// as the third return value while the model-facing result is unaffected.
func TestExecuteToolReturnsDisplayPayload(t *testing.T) {
	tool := Tool{
		Name: "sider",
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			setToolDisplayOutput(ctx, `{"old_content":"gone\n"}`)
			return "done", nil
		},
	}
	a := agentWithTool(t, tool)

	result, display, isError := a.executeTool(context.Background(), ToolCall{Name: "sider"})
	if isError {
		t.Fatalf("unexpected error")
	}
	if result != "done" {
		t.Errorf("result = %q, want %q", result, "done")
	}
	if display != `{"old_content":"gone\n"}` {
		t.Errorf("display = %q, want the recorded payload", display)
	}
}
