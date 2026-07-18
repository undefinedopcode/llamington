// Package mcpserver exposes Llamington agent sessions over a stdio MCP server.
//
// It is a thin layer above the existing in-process client (internal/llamington)
// and engine (internal/core): it does not duplicate agent/bridge logic. Each
// managed session owns an in-process client (for a per-session model) or shares
// a default one, drives it through the same JSON-RPC methods the TUI uses, and
// records session/update notifications into a SessionRecorder for structured
// inspection by the MCP host.
package mcpserver

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/bridge"
)

// maxRawResultLen caps the raw tool output stored on a ToolCallRecord so a
// giant tool result (e.g. cat of a large file) does not blow up the snapshot.
const maxRawResultLen = 4096

// ToolCallRecord is one tool invocation within a session.
type ToolCallRecord struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"` // read|search|edit|delete|execute|fetch|other
	Title   string `json:"title"`
	Args    string `json:"args"`    // raw JSON args (RawInput), truncated
	Result  string `json:"result"`  // raw output, truncated
	Summary string `json:"summary"` // one-line ToolSummarizer output
	IsError bool   `json:"isError"`
	Status  string `json:"status"` // pending|in_progress|completed|failed
}

// FileEdit is a normalized file mutation extracted from a tool call.
type FileEdit struct {
	Tool     string `json:"tool"`               // edit, write, insert, replace_lines, move, copy, delete, undo_edit
	Path     string `json:"path"`               // primary target
	DestPath string `json:"destPath,omitempty"` // move/copy
	Op       string `json:"op"`                 // edit|create|insert|replace|move|copy|delete|undo
	IsError  bool   `json:"isError,omitempty"`
}

// SessionSnapshot is an immutable view of a recorder at a point in time.
type SessionSnapshot struct {
	SessionID     string           `json:"session_id"`
	Active        bool             `json:"active"`
	CreatedAt     time.Time        `json:"created_at"`
	Chunks        int              `json:"chunks"`
	ToolCallCount int              `json:"tool_call_count"`
	FileEditCount int              `json:"file_edit_count"`
	StopReason    string           `json:"stopReason,omitempty"`
	Error         string           `json:"error,omitempty"`
	AssistantText string           `json:"assistant_text"`
	ToolCalls     []ToolCallRecord `json:"tool_calls"`
	FileEdits     []FileEdit       `json:"file_edits"`
	Summary       string           `json:"summary,omitempty"`
}

// SessionRecorder accumulates session/update events for one session. It is fed
// by the per-session notification pump and is safe for concurrent use.
type SessionRecorder struct {
	mu            sync.Mutex
	sessionID     string
	assistantText strings.Builder
	toolCalls     []ToolCallRecord
	toolIdx       map[string]int // ToolCallID -> index into toolCalls
	fileEdits     []FileEdit
	stopReason    string
	active        bool
	errored       bool
	errMsg        string
	createdAt     time.Time
	chunks        int

	summarizer *agent.ToolSummarizer
}

// NewSessionRecorder creates a recorder for the given ACP session ID.
func NewSessionRecorder(sessionID string) *SessionRecorder {
	return &SessionRecorder{
		sessionID: sessionID,
		createdAt: time.Now(),
		toolIdx:   make(map[string]int),
		summarizer: agent.NewToolSummarizer(),
	}
}

// SetActive marks whether a prompt is in flight.
func (r *SessionRecorder) SetActive(active bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.active = active
}

// SetStopReason records the reason the last prompt turn ended.
func (r *SessionRecorder) SetStopReason(reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopReason = reason
}

// SetError records a connection/error event and marks the session inactive.
func (r *SessionRecorder) SetError(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errored = true
	r.active = false
	if err != nil {
		r.errMsg = err.Error()
	}
}

// RecordUpdate processes a single acp.SessionUpdate, classifying and
// summarizing it into the recorder's state.
func (r *SessionRecorder) RecordUpdate(u acp.SessionUpdate) {
	switch u.SessionUpdate {
	case acp.UpdateTypeAgentMessageChunk, acp.UpdateTypeAgentMessage, acp.UpdateTypeCommandOutput:
		r.appendChunk(u)
	case acp.UpdateTypeToolCall, acp.UpdateTypeToolCallUpdate:
		r.upsertToolCall(u)
	case acp.UpdateTypeContextInfo:
		// Informational only; not recorded into the structured output.
	}
}

// appendChunk extracts text from the polymorphic Content field and appends it.
// Content arrives as either *acp.ContentBlock, acp.ContentBlock, or
// map[string]any depending on the JSON-RPC unmarshal path; all three are
// handled.
func (r *SessionRecorder) appendChunk(u acp.SessionUpdate) {
	text := extractText(u.Content)
	if text == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.assistantText.WriteString(text)
	r.chunks++
}

// upsertToolCall inserts or updates a ToolCallRecord keyed by ToolCallID.
func (r *SessionRecorder) upsertToolCall(u acp.SessionUpdate) {
	if u.ToolCallID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	rec, idx, ok := r.lookupLocked(u.ToolCallID)
	if !ok {
		rec = ToolCallRecord{
			ID:    u.ToolCallID,
			Name:  toolNameFromTitle(u.Title),
			Title: u.Title,
			Kind:  string(u.Kind),
		}
		// Title often encodes the tool name ("Edit file_path"), so prefer the
		// kind classification from the bridge when the update lacks Kind.
		if rec.Kind == "" {
			rec.Kind = string(bridge.GetToolKindFromName(rec.Name))
		}
		r.toolCalls = append(r.toolCalls, rec)
		idx = len(r.toolCalls) - 1
		r.toolIdx[u.ToolCallID] = idx
	}

	if u.Status != "" {
		r.toolCalls[idx].Status = string(u.Status)
	}
	if len(u.RawInput) > 0 {
		r.toolCalls[idx].Args = truncate(string(u.RawInput), maxRawResultLen)
		// Refine the tool name from raw input if available (more reliable than title).
		if name := nameFromArgs(r.toolCalls[idx].Name, u.RawInput); name != "" {
			r.toolCalls[idx].Name = name
		}
	}
	if len(u.RawOutput) > 0 {
		out := unquoteJSONOutput(u.RawOutput)
		r.toolCalls[idx].Result = truncate(out, maxRawResultLen)
		r.toolCalls[idx].IsError = isToolError(string(u.Status), out)
		// Summarize the result for the one-line digest.
		if summary, _, ok := r.summarizer.Summarize(r.toolCalls[idx].Name, out); ok && summary != "" {
			r.toolCalls[idx].Summary = summary
		}
		// Extract a normalized file edit when the tool is an edit/delete kind.
		if fe, ok := extractFileEdit(r.toolCalls[idx].Name, r.toolCalls[idx].Args, out, r.toolCalls[idx].IsError); ok {
			fe.IsError = r.toolCalls[idx].IsError
			r.fileEdits = append(r.fileEdits, fe)
		}
	}
}

// lookupLocked fetches a record and its index by tool call ID. Caller must hold
// the mutex.
func (r *SessionRecorder) lookupLocked(id string) (ToolCallRecord, int, bool) {
	if idx, ok := r.toolIdx[id]; ok && idx < len(r.toolCalls) {
		return r.toolCalls[idx], idx, true
	}
	return ToolCallRecord{}, 0, false
}

// Snapshot returns an immutable copy of the recorder state. When includeRaw is
// false, raw tool args/results are cleared to keep the payload small.
func (r *SessionRecorder) Snapshot(includeRaw bool) SessionSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()

	toolCalls := make([]ToolCallRecord, len(r.toolCalls))
	copy(toolCalls, r.toolCalls)
	if !includeRaw {
		for i := range toolCalls {
			toolCalls[i].Args = ""
			toolCalls[i].Result = ""
		}
	}
	fileEdits := make([]FileEdit, len(r.fileEdits))
	copy(fileEdits, r.fileEdits)

	s := SessionSnapshot{
		SessionID:     r.sessionID,
		Active:        r.active,
		CreatedAt:     r.createdAt,
		Chunks:        r.chunks,
		ToolCallCount: len(r.toolCalls),
		FileEditCount: len(r.fileEdits),
		StopReason:    r.stopReason,
		Error:         r.errMsg,
		AssistantText: r.assistantText.String(),
		ToolCalls:     toolCalls,
		FileEdits:     fileEdits,
	}
	s.Summary = buildSessionSummary(s)
	return s
}

// State returns a lightweight status snapshot (no large payloads).
func (r *SessionRecorder) State() SessionSnapshot {
	return r.Snapshot(false)
}

// --- helpers ---

// extractText pulls the text string out of the polymorphic Content field of a
// SessionUpdate. It tolerates the several shapes the JSON-RPC layer may
// produce.
func extractText(content any) string {
	switch c := content.(type) {
	case nil:
		return ""
	case string:
		return c
	case *acp.ContentBlock:
		if c != nil {
			return c.Text
		}
	case acp.ContentBlock:
		return c.Text
	case map[string]any:
		if t, ok := c["text"].(string); ok {
			return t
		}
	}
	return ""
}

// toolNameFromTitle derives the tool name from a tool-call title. The bridge
// formats titles like "Edit internal/foo.go"; the leading word is the tool.
func toolNameFromTitle(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return ""
	}
	if i := strings.IndexByte(title, ' '); i > 0 {
		return strings.ToLower(title[:i])
	}
	return strings.ToLower(title)
}

// nameFromArgs confirms/derives a tool name from raw input when the title-based
// guess is empty. It returns "" when no better name can be found, leaving the
// existing name intact.
func nameFromArgs(current string, rawInput []byte) string {
	if current != "" {
		return current
	}
	return ""
}

// isToolError reports whether a tool result should be treated as an error.
func isToolError(status, output string) bool {
	if status == string(acp.ToolStatusFailed) {
		return true
	}
	// Tool handlers return errors as text (no exception); the ollama-acp-tools
	// results prefix errors with "Error:".
	return strings.HasPrefix(strings.TrimSpace(output), "Error:")
}

// unquoteJSONOutput decodes a RawOutput payload to a plain string. Tool results
// are JSON values: a plain-text result arrives as a JSON string ("ok"), while a
// structured result arrives as an object/array. For a string we return the
// unquoted text; for anything else we return the raw JSON so the caller still
// sees the content.
func unquoteJSONOutput(raw []byte) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return string(raw)
}

// truncate clamps s to at most n runes, appending an ellipsis if truncated.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	// Cut by runes to avoid splitting a multi-byte sequence.
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}