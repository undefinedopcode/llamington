// Package sessiontools exposes a llamington session's []agent.Tool surface to
// the Claude Code CLI as an MCP server, without re-implementing the tools.
//
// Architecture: the llamington binary, re-executed as `llamington mcp-tools`
// with ACP_TOOLS_SOCKET set, runs in "bridge mode". Instead of registering its
// hardcoded standalone tool set, it dials a Unix domain socket hosted by the
// llamington bridge and
// (1) lists the session's tools at startup (schemas only — handlers stay in the
// bridge process), and (2) forwards each MCP tool call back over the socket.
// The bridge dispatches on the session's already-assembled []agent.Tool slice,
// so permissions, plan reminders, and plan-update notifications behave exactly
// as they do for the native (Ollama/Anthropic) agent loop.
//
// Wire protocol: newline-delimited JSON over a Unix domain socket, one fresh
// connection per request (mirrors ccperm). Every message has a "type"
// discriminator:
//
//	{"type":"list","session_id":"..."}                 → ListResponse
//	{"type":"call","session_id":"...","name":...,...}  → CallResponse
package sessiontools

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"
)

// RequestType discriminates the two message kinds on the socket.
type RequestType string

const (
	// TypeList asks the bridge for the session's tool schemas.
	TypeList RequestType = "list"
	// TypeCall asks the bridge to execute one tool and return its string result.
	TypeCall RequestType = "call"
)

// SocketEnvVar names the env var the bridge-mode MCP subprocess reads to find
// the bridge's session-tool socket. When unset, `llamington mcp-tools` runs in
// standalone mode (its hardcoded tool set).
const SocketEnvVar = "ACP_TOOLS_SOCKET"

// SessionEnvVar names the env var carrying the llamington session ID. The
// bridge listener uses it to scope tool lookup when one socket serves many
// sessions.
const SessionEnvVar = "ACP_SESSION_ID"

// ToolSpec is the declarative half of agent.Tool: everything except the
// Handler closure, which stays in the bridge process. Parameters is a JSON
// Schema blob, identical to agent.Tool.Parameters.
type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// Request is the single envelope for both message kinds. Type selects the
// operation; Name/Args are only meaningful for TypeCall.
type Request struct {
	Type      RequestType    `json:"type"`
	SessionID string         `json:"session_id"`
	Name      string         `json:"name,omitempty"`
	Args      map[string]any `json:"args,omitempty"`
}

// Response is the reply envelope. Exactly one of Tools/Result is set,
// depending on the request type. Error is non-empty on failure (the request
// was received and rejected; transport failures surface as dial/read errors
// instead).
type Response struct {
	Tools  []ToolSpec `json:"tools,omitempty"`
	Result string     `json:"result,omitempty"`
	Error  string     `json:"error,omitempty"`
}

// SpecFromMCP converts an mcp.Tool declaration into a ToolSpec. The MCP
// server's InputSchema is marshaled back to a JSON Schema blob so ToolSpec
// round-trips losslessly with ToMCP.
func SpecFromMCP(t mcp.Tool) (ToolSpec, error) {
	params, err := json.Marshal(t.InputSchema)
	if err != nil {
		return ToolSpec{}, fmt.Errorf("marshal schema for %q: %w", t.Name, err)
	}
	return ToolSpec{
		Name:        t.Name,
		Description: t.Description,
		Parameters:  params,
	}, nil
}

// ToMCP converts a ToolSpec back into an mcp.Tool declaration. An empty
// Parameters becomes a minimal open object schema. The handler is wired
// separately by the serving process (it forwards over the socket).
func (s ToolSpec) ToMCP() (mcp.Tool, error) {
	schema := mcp.ToolInputSchema{Type: "object"}
	if len(s.Parameters) > 0 {
		if err := json.Unmarshal(s.Parameters, &schema); err != nil {
			return mcp.Tool{}, fmt.Errorf("parse schema for %q: %w", s.Name, err)
		}
		if schema.Type == "" {
			schema.Type = "object"
		}
	}
	return mcp.Tool{
		Name:        s.Name,
		Description: s.Description,
		InputSchema: schema,
	}, nil
}

// ValidateListRequest reports whether req is a well-formed TypeList request.
func ValidateListRequest(req Request) error {
	if req.Type != TypeList {
		return fmt.Errorf("not a list request (type=%q)", req.Type)
	}
	if req.SessionID == "" {
		return errors.New("session_id is required")
	}
	return nil
}

// ValidateCallRequest reports whether req is a well-formed TypeCall request.
func ValidateCallRequest(req Request) error {
	if req.Type != TypeCall {
		return fmt.Errorf("not a call request (type=%q)", req.Type)
	}
	if req.SessionID == "" {
		return errors.New("session_id is required")
	}
	if req.Name == "" {
		return errors.New("name is required")
	}
	return nil
}
