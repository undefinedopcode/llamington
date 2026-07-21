package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/version"
)

// Server is the stdio MCP server exposing Llamington agent sessions.
type Server struct {
	registry *SessionRegistry
	mcp      *server.MCPServer
}

// NewServer constructs the MCP server with all tools registered against the
// given default config. It does not start serving; call Serve.
//
// The config's active model (the first entry in the Models list, or the legacy
// top-level Model field when Models is empty) is folded onto the config before
// the registry is built, so the default in-process client binds the model the
// user actually selected — not the stale top-level Model field. This mirrors
// the TUI and one-shot entrypoints, both of which call cfg.ActiveModel() and
// cfg.ForModel(...) before constructing a client. Without this fold the MCP
// server always fell back to the top-level Model field and ignored the Models
// list, so it picked the wrong model whenever the legacy field disagreed with
// the selected entry.
func NewServer(cfg *config.Config) *Server {
	effective := cfg
	if active := cfg.ActiveModel(); active.Model != "" && active.Model != cfg.Model {
		effective = cfg.ForModel(active)
	}
	registry := NewSessionRegistry(effective)
	s := &Server{
		registry: registry,
		mcp: server.NewMCPServer(
			"llamington",
			version.Version,
			server.WithToolCapabilities(true),
		),
	}
	s.registerTools()

	// Enable the built-in subagent tool inside MCP-host-driven sessions too,
	// unless disabled by config. Self-injecting the adapter lets subagents nest
	// up to MaxSubagentDepth. The runner wraps this server's own registry, so a
	// subagent spawned from an MCP-managed session runs as another managed
	// session on the same registry.
	if effective.MaxSubagentDepth > 0 {
		runner := NewSubagentRunner(registry)
		registry.SetSubagentRunner(runner)
	}
	return s
}

// Serve runs the MCP server on stdio until the connection closes or the
// process is signaled. It returns the process exit code.
func (s *Server) Serve() int {
	if err := server.ServeStdio(s.mcp); err != nil {
		fmt.Fprintf(os.Stderr, "mcp server error: %v\n", err)
		return 1
	}
	s.registry.CloseAll()
	return 0
}

// registerTools wires each MCP tool to its handler.
func (s *Server) registerTools() {
	s.mcp.AddTool(createSessionTool(), s.handleCreateSession)
	s.mcp.AddTool(promptTool(), s.handlePrompt)
	s.mcp.AddTool(promptStreamTool(), s.handlePromptStream)
	s.mcp.AddTool(getSessionStateTool(), s.handleGetSessionState)
	s.mcp.AddTool(getSessionOutputTool(), s.handleGetSessionOutput)
	s.mcp.AddTool(cancelPromptTool(), s.handleCancelPrompt)
	s.mcp.AddTool(closeSessionTool(), s.handleCloseSession)
}

// --- tool definitions ---

func createSessionTool() mcp.Tool {
	return mcp.Tool{
		Name:        "create_session",
		Description: "Create a new Llamington agent session. A session owns its conversation history and an in-process LLM engine. When model is set, a dedicated engine is built for that model; otherwise the server's default model is used. allowed_tools restricts the tools advertised to the model (empty = all tools). Returns a session_id for use with the other tools.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"cwd": map[string]any{
					"type":        "string",
					"description": "Working directory for the session. Defaults to the server's working directory.",
				},
				"model": map[string]any{
					"type":        "string",
					"description": "Optional model name (from the server config's models list) to use for this session. Omit to use the default model.",
				},
				"allowed_tools": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Tools the model may use. If non-empty, only these tools are advertised; everything else is hidden. Empty = all tools.",
				},
				"max_turns": map[string]any{
					"type":        "integer",
					"description": "Maximum agent turns per prompt (0 = use config default).",
				},
				"mcp_servers": map[string]any{
					"type":        "array",
					"description": "Extra MCP tool servers to connect for this session (in addition to the built-in file/shell tools). Each entry is {name, command, args, env, type} for stdio or {name, url, headers, type} for http. When omitted, the server's config mcpServers are used; pass an empty array [] to connect none.",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"name":    map[string]any{"type": "string"},
							"command": map[string]any{"type": []any{"string", "array"}, "items": map[string]any{"type": "string"}, "description": "Executable, or [exe, arg1, ...]."},
							"args":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							"env":     map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
							"type":    map[string]any{"type": "string", "enum": []any{"stdio", "http"}, "description": "Transport. Defaults to stdio when command is set, http when url is set."},
							"url":     map[string]any{"type": "string", "description": "HTTP/SSE server URL."},
							"headers": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
						},
					},
				},
			},
		},
	}
}

func promptTool() mcp.Tool {
	return mcp.Tool{
		Name:        "prompt",
		Description: "Send a prompt to a session and block until the agent turn completes. Returns the final assistant text, a structured list of tool calls (with one-line summaries), file edits, and a human-readable session summary. Permissions for tool calls are auto-granted; interactive questions are cancelled.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"session_id": map[string]any{
					"type":        "string",
					"description": "Session id from create_session.",
				},
				"text": map[string]any{
					"type":        "string",
					"description": "The user prompt to send.",
				},
			},
			Required: []string{"session_id", "text"},
		},
	}
}

func getSessionStateTool() mcp.Tool {
	return mcp.Tool{
		Name:        "get_session_state",
		Description: "Return lightweight status for a session: whether a prompt is active, creation time, chunk/tool-call/file-edit counts, and stop reason. No large payloads.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"session_id": map[string]any{"type": "string", "description": "Session id from create_session."},
			},
			Required: []string{"session_id"},
		},
	}
}

func getSessionOutputTool() mcp.Tool {
	return mcp.Tool{
		Name:        "get_session_output",
		Description: "Return the full structured output of a session: assistant text, tool call records (name, args, result, summary, status), normalized file edits, and a human-readable summary. Set include_raw_tool_results=false to omit raw tool args/results for a smaller payload.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"session_id": map[string]any{"type": "string", "description": "Session id from create_session."},
				"include_raw_tool_results": map[string]any{
					"type":        "boolean",
					"description": "Include raw tool args and results in the tool call records (default false).",
				},
			},
			Required: []string{"session_id"},
		},
	}
}

func cancelPromptTool() mcp.Tool {
	return mcp.Tool{
		Name:        "cancel_prompt",
		Description: "Cancel the currently in-flight prompt for a session, if any.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"session_id": map[string]any{"type": "string", "description": "Session id from create_session."},
			},
			Required: []string{"session_id"},
		},
	}
}

func closeSessionTool() mcp.Tool {
	return mcp.Tool{
		Name:        "close_session",
		Description: "Close and remove a session, releasing its engine (if it had a per-session model).",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"session_id": map[string]any{"type": "string", "description": "Session id from create_session."},
			},
			Required: []string{"session_id"},
		},
	}
}

// --- handlers ---

func (s *Server) handleCreateSession(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return mcp.NewToolResultError("create_session expects a JSON object of arguments"), nil
	}
	createReq := CreateSessionRequest{
		CWD:          stringArg(args, "cwd"),
		Model:        stringArg(args, "model"),
		AllowedTools: stringSliceArg(args, "allowed_tools"),
		MaxTurns:     intArg(args, "max_turns"),
		MCPServers:   mcpServersArg(args, "mcp_servers"),
	}
	if createReq.CWD == "" {
		if wd, err := os.Getwd(); err == nil {
			createReq.CWD = wd
		}
	}

	id := uuid.New().String()
	ms, err := s.registry.Create(ctx, id, createReq)
	if err != nil {
		return mcp.NewToolResultErrorf("create_session: %v", err), nil
	}
	return jsonResult(map[string]any{"session_id": ms.id})
}

func (s *Server) handlePrompt(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return mcp.NewToolResultError("prompt expects a JSON object of arguments"), nil
	}
	sessionID := stringArg(args, "session_id")
	text := stringArg(args, "text")
	if sessionID == "" || text == "" {
		return mcp.NewToolResultError("prompt requires session_id and text"), nil
	}

	ms, ok := s.registry.Get(sessionID)
	if !ok {
		return mcp.NewToolResultErrorf("session not found: %s", sessionID), nil
	}

	pr := ms.Prompt(ctx, text)
	return jsonResult(pr)
}

func (s *Server) handleGetSessionState(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return mcp.NewToolResultError("get_session_state expects a JSON object of arguments"), nil
	}
	sessionID := stringArg(args, "session_id")
	if sessionID == "" {
		return mcp.NewToolResultError("get_session_state requires session_id"), nil
	}
	ms, ok := s.registry.Get(sessionID)
	if !ok {
		return mcp.NewToolResultErrorf("session not found: %s", sessionID), nil
	}
	return jsonResult(ms.recorder.State())
}

func (s *Server) handleGetSessionOutput(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return mcp.NewToolResultError("get_session_output expects a JSON object of arguments"), nil
	}
	sessionID := stringArg(args, "session_id")
	if sessionID == "" {
		return mcp.NewToolResultError("get_session_output requires session_id"), nil
	}
	includeRaw := boolArg(args, "include_raw_tool_results", false)
	ms, ok := s.registry.Get(sessionID)
	if !ok {
		return mcp.NewToolResultErrorf("session not found: %s", sessionID), nil
	}
	return jsonResult(ms.recorder.Snapshot(includeRaw))
}

func (s *Server) handleCancelPrompt(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return mcp.NewToolResultError("cancel_prompt expects a JSON object of arguments"), nil
	}
	sessionID := stringArg(args, "session_id")
	if sessionID == "" {
		return mcp.NewToolResultError("cancel_prompt requires session_id"), nil
	}
	ms, ok := s.registry.Get(sessionID)
	if !ok {
		return mcp.NewToolResultErrorf("session not found: %s", sessionID), nil
	}
	if err := ms.Cancel(ctx); err != nil {
		return mcp.NewToolResultErrorf("cancel_prompt: %v", err), nil
	}
	return jsonResult(map[string]any{"cancelled": true})
}

func (s *Server) handleCloseSession(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return mcp.NewToolResultError("close_session expects a JSON object of arguments"), nil
	}
	sessionID := stringArg(args, "session_id")
	if sessionID == "" {
		return mcp.NewToolResultError("close_session requires session_id"), nil
	}
	if err := s.registry.Close(sessionID); err != nil {
		return mcp.NewToolResultErrorf("close_session: %v", err), nil
	}
	return jsonResult(map[string]any{"closed": true})
}

// --- arg helpers ---

func stringArg(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func stringSliceArg(args map[string]any, key string) []string {
	v, ok := args[key]
	if !ok || v == nil {
		return nil
	}
	// JSON arrays unmarshal to []any.
	if arr, ok := v.([]any); ok {
		out := make([]string, 0, len(arr))
		for _, e := range arr {
			if s, ok := e.(string); ok {
				s = strings.TrimSpace(s)
				if s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	}
	return nil
}

func intArg(args map[string]any, key string) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

func boolArg(args map[string]any, key string, def bool) bool {
	if v, ok := args[key].(bool); ok {
		return v
	}
	return def
}

// mcpServersArg extracts the mcp_servers array from create_session arguments.
// It returns nil when the key is absent so the caller (SessionRegistry.Create)
// can apply the config default. A non-nil slice (possibly empty) means the
// caller explicitly supplied mcp_servers, so an empty array means "connect
// none" and overrides the config default. The nil-vs-empty distinction is what
// carries the intent; no separate flag is needed.
//
// Each entry arrives as map[string]any (JSON objects unmarshal to that); it is
// re-marshaled to JSON and decoded into acp.MCPServer so the FlexibleCommand and
// FlexibleEnv unmarshalers handle the string-or-array and map-or-array shapes.
func mcpServersArg(args map[string]any, key string) []acp.MCPServer {
	v, ok := args[key]
	if !ok {
		return nil
	}
	arr, ok := v.([]any)
	if !ok {
		return []acp.MCPServer{} // present but wrong type: treat as explicitly empty
	}
	out := make([]acp.MCPServer, 0, len(arr))
	for _, e := range arr {
		b, err := json.Marshal(e)
		if err != nil {
			continue
		}
		var srv acp.MCPServer
		if err := json.Unmarshal(b, &srv); err == nil {
			out = append(out, srv)
		}
	}
	return out
}

// jsonResult wraps a Go value as a structured MCP tool result. It includes a
// text fallback so clients that ignore structured content still see JSON.
func jsonResult(v any) (*mcp.CallToolResult, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return mcp.NewToolResultErrorf("marshal result: %v", err), nil
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.NewTextContent(string(b)),
		},
		StructuredContent: v,
	}, nil
}

// --- entrypoint used by cmd/llamington ---

// Serve is the convenience entrypoint: build a server from cfg and run it on
// stdio, returning the exit code.
func Serve(cfg *config.Config) int {
	return NewServer(cfg).Serve()
}

// Ensure acp import is retained (used by registry; this is a compile-time
// anchor for documentation).
var _ = acp.StopReasonEndTurn