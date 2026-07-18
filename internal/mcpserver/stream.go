package mcpserver

import (
	"context"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// ProgressEvent is one incremental event emitted during a prompt_stream call.
// It is sent as the params of an MCP notifications/progress message.
type ProgressEvent struct {
	Type      string `json:"type"`            // "chunk" | "tool_call" | "tool_result"
	Text      string `json:"text,omitempty"`  // for "chunk"
	ToolCallID string `json:"toolCallId,omitempty"`
	ToolName  string `json:"toolName,omitempty"`
	ToolKind  string `json:"toolKind,omitempty"`
	Status    string `json:"status,omitempty"`
}

// promptStreamTool is the streaming variant of prompt. It emits progress
// notifications (assistant chunks, tool-call starts/completions) keyed to the
// caller's _meta.progressToken, then returns the same structured result as
// prompt.
func promptStreamTool() mcp.Tool {
	return mcp.Tool{
		Name:        "prompt_stream",
		Description: "Like prompt, but emits incremental notifications/progress events as the agent runs: 'chunk' (assistant text), 'tool_call' (tool started), and 'tool_result' (tool finished). Pass _meta.progressToken in the request to receive them. The final tool result is identical to prompt.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"session_id": map[string]any{"type": "string", "description": "Session id from create_session."},
				"text":       map[string]any{"type": "string", "description": "The user prompt to send."},
			},
			Required: []string{"session_id", "text"},
		},
	}
}

// handlePromptStream runs a prompt while forwarding recorder events as MCP
// progress notifications. The progress token is taken from the request
// _meta; when absent, the call behaves like the blocking prompt (no
// notifications emitted, same final result).
func (s *Server) handlePromptStream(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return mcp.NewToolResultError("prompt_stream expects a JSON object of arguments"), nil
	}
	sessionID := stringArg(args, "session_id")
	text := stringArg(args, "text")
	if sessionID == "" || text == "" {
		return mcp.NewToolResultError("prompt_stream requires session_id and text"), nil
	}

	ms, ok := s.registry.Get(sessionID)
	if !ok {
		return mcp.NewToolResultErrorf("session not found: %s", sessionID), nil
	}

	token := req.Params.Meta.ProgressToken
	if token != nil {
		// Wire the progress sink: processMsg will forward events to this
		// callback in addition to recording them.
		ms.progressMu.Lock()
		ms.onProgress = func(ev ProgressEvent) {
			params := map[string]any{
				"progressToken": token,
				"progress":      ev,
			}
			_ = s.mcp.SendNotificationToClient(ctx, "notifications/progress", params)
		}
		ms.progressMu.Unlock()
		defer func() {
			ms.progressMu.Lock()
			ms.onProgress = nil
			ms.progressMu.Unlock()
		}()
	}

	pr := ms.Prompt(ctx, text)
	return jsonResult(pr)
}

// emitProgress forwards an event to the progress sink if one is set. Called from
// processMsg.
func (ms *managedSession) emitProgress(ev ProgressEvent) {
	ms.progressMu.Lock()
	sink := ms.onProgress
	ms.progressMu.Unlock()
	if sink != nil {
		sink(ev)
	}
}

// progressEventFromUpdate derives a ProgressEvent from a SessionUpdate, if it
// is one of the streamable kinds. Returns ok=false for non-streamable updates
// (context_info, command_output).
func progressEventFromUpdate(u acp.SessionUpdate) (ProgressEvent, bool) {
	switch u.SessionUpdate {
	case acp.UpdateTypeAgentMessageChunk, acp.UpdateTypeAgentMessage:
		text := extractText(u.Content)
		if text == "" {
			return ProgressEvent{}, false
		}
		return ProgressEvent{Type: "chunk", Text: text}, true
	case acp.UpdateTypeToolCall:
		return ProgressEvent{
			Type:       "tool_call",
			ToolCallID: u.ToolCallID,
			ToolName:   toolNameFromTitle(u.Title),
			ToolKind:   string(u.Kind),
			Status:     string(u.Status),
		}, true
	case acp.UpdateTypeToolCallUpdate:
		ev := ProgressEvent{
			Type:       "tool_result",
			ToolCallID: u.ToolCallID,
			ToolName:   toolNameFromTitle(u.Title),
			ToolKind:   string(u.Kind),
			Status:     string(u.Status),
		}
		if len(u.RawOutput) > 0 {
			ev.Text = truncate(unquoteJSONOutput(u.RawOutput), 200)
		}
		return ev, true
	}
	return ProgressEvent{}, false
}

// Ensure the fmt import stays used when the error branch above is trimmed.
var _ = fmt.Sprintf