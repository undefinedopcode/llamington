package acp

import "github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"

// ACP-specific error codes (in addition to standard JSON-RPC codes).
const (
	ErrAuthRequired     = -32000
	ErrResourceNotFound = -32002
	ErrSessionNotFound  = -32003
	ErrPermissionDenied = -32004
)

// NewAuthRequiredError creates an authentication required error.
func NewAuthRequiredError(id *jsonrpc.RequestID) *jsonrpc.Response {
	return jsonrpc.NewError(id, ErrAuthRequired, "Authentication required", nil)
}

// NewSessionNotFoundError creates a session not found error.
func NewSessionNotFoundError(id *jsonrpc.RequestID, sessionID string) *jsonrpc.Response {
	return jsonrpc.NewError(id, ErrSessionNotFound, "Session not found: "+sessionID, nil)
}

// NewPermissionDeniedError creates a permission denied error.
func NewPermissionDeniedError(id *jsonrpc.RequestID, reason string) *jsonrpc.Response {
	return jsonrpc.NewError(id, ErrPermissionDenied, "Permission denied: "+reason, nil)
}
