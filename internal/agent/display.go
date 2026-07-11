package agent

import "context"

// displaySink captures a display-only payload produced by a tool during a single
// tool call. It is a structured side channel: the payload is delivered to the
// TUI (via the OnToolResult callback) but never appended to the model's message
// history, so display-only content (e.g. the removed lines a replace_lines edit
// shows on the red side of its diff) does not consume model context.
type displaySink struct {
	payload string
}

type displaySinkKey struct{}

// withDisplaySink returns a context carrying a fresh displaySink and the sink
// itself. executeTool installs one per tool call so an in-process tool handler
// (see internal/agent/mcp.go) can report display-only output for that call.
func withDisplaySink(ctx context.Context) (context.Context, *displaySink) {
	s := &displaySink{}
	return context.WithValue(ctx, displaySinkKey{}, s), s
}

// setToolDisplayOutput records a display-only payload for the tool call whose
// context this is. It is a no-op when no sink is installed, so handlers can call
// it unconditionally.
func setToolDisplayOutput(ctx context.Context, payload string) {
	if s, ok := ctx.Value(displaySinkKey{}).(*displaySink); ok && s != nil {
		s.payload = payload
	}
}
