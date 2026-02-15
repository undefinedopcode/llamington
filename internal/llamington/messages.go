package llamington

import (
	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

// ConnectedMsg is sent when connection to ollama-acp is established.
type ConnectedMsg struct {
	SessionID string
}

// DisconnectedMsg is sent when connection is lost.
type DisconnectedMsg struct {
	Err error
}

// SessionUpdateMsg wraps session updates from the agent.
type SessionUpdateMsg struct {
	Update acp.SessionUpdate
}

// PromptDoneMsg is sent when a prompt completes.
type PromptDoneMsg struct {
	StopReason string
}

// PermissionRequestMsg is sent when permission is needed.
type PermissionRequestMsg struct {
	RequestID *jsonrpc.RequestID
	Request   acp.RequestPermissionRequest
}

// FSReadRequestMsg is sent when file read is needed.
type FSReadRequestMsg struct {
	RequestID *jsonrpc.RequestID
	Request   acp.ReadTextFileRequest
}

// FSWriteRequestMsg is sent when file write is needed.
type FSWriteRequestMsg struct {
	RequestID *jsonrpc.RequestID
	Request   acp.WriteTextFileRequest
}

// TerminalRequestMsg is sent for terminal operations.
type TerminalRequestMsg struct {
	RequestID *jsonrpc.RequestID
	Method    string
	Params    []byte
}

// AskUserQuestionMsg is sent when the agent asks the user a question.
type AskUserQuestionMsg struct {
	RequestID *jsonrpc.RequestID
	Request   acp.AskUserQuestionRequest
}

// ErrorMsg wraps errors for the UI.
type ErrorMsg struct {
	Err error
}

// PromptSendingMsg indicates a prompt is being sent.
type PromptSendingMsg struct{}

// ModelSwitchedMsg is sent when model switch completes successfully.
type ModelSwitchedMsg struct {
	SessionID string
	ModelName string
}

// ModelSwitchErrorMsg is sent when model switch fails.
type ModelSwitchErrorMsg struct {
	Err error
}
