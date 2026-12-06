package llamington

import (
	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

// ConnectedMsg is sent when the in-process engine connection is established.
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

// StreamTickMsg drives throttled re-rendering of the in-progress streaming
// buffer so live text appears without re-rendering the whole transcript on
// every token.
type StreamTickMsg struct{}

// ModelSwitchedMsg is sent when model switch completes successfully. The new
// Client is delivered here (rather than mutated onto the Model from the
// switchModel goroutine) so the Model's client/config fields are only ever
// touched from the bubbletea Update goroutine — see ARCH-3's data-race note.
type ModelSwitchedMsg struct {
	Client     *Client
	SessionID  string
	ModelName  string
	ModelIndex int
}

// ModelSwitchErrorMsg is sent when model switch fails.
type ModelSwitchErrorMsg struct {
	Err error
}

// CopyFlashMsg shows a transient confirmation in the status line after the
// user clicks a message to copy its text to the clipboard. A scheduled
// CopyFlashClearMsg later clears it so the line doesn't linger forever.
type CopyFlashMsg struct {
	Text string // short confirmation, e.g. "Copied 142 chars"
}

// CopyFlashClearMsg clears a transient copy confirmation.
type CopyFlashClearMsg struct{}

// WorkflowPollMsg re-queries the workflow store while the /workflows dialog is
// open, so a running instance's step list and status update without the user
// pressing refresh. Gen is the dialog generation the tick was scheduled for:
// closing and reopening the dialog starts a new chain, and a tick from the
// old one must not start a second.
type WorkflowPollMsg struct{ Gen int }

// StragglerWindowCloseMsg closes the late-straggler window opened when a turn
// ended, if it is still the window identified by Gen (see openStragglerWindow).
type StragglerWindowCloseMsg struct{ Gen int }

// ErrorToastClearMsg clears the transient error toast (lastError) after it has
// been on screen long enough to be read, so it doesn't linger over the
// transcript forever. Mirrors CopyFlashClearMsg.
type ErrorToastClearMsg struct{}

// ShellCommandDoneMsg is emitted when a `!command` (shell mode) the user typed
// in the prompt finishes. Output is the combined stdout+stderr; Err is the
// exit error (nil on success). The TUI renders this locally and then sends a
// framing user message to the model so it can react to what already ran.
type ShellCommandDoneMsg struct {
	Command string
	Output  string
	Err     error
}
