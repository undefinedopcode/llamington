package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// helper: an agent with a single tool wired up, using a no-op mock provider.
func agentWithTool(t *testing.T, tool Tool, opts ...Option) *Agent {
	t.Helper()
	base := []Option{WithModel("test"), WithTools([]Tool{tool})}
	return New(&mockProvider{}, append(base, opts...)...)
}

func mustArgs(t *testing.T, m map[string]any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	return b
}

// TOOL-8: a tool that returns a ToolResultError should have its text surfaced
// verbatim (with isError=true) and NOT wrapped in the generic "Error: " prefix.
// This mirrors what mcp.go now does for MCP IsError results.
func TestExecuteToolResultErrorUnwrapped(t *testing.T) {
	const raw = "[ERROR] file not found: /nope"
	tool := Tool{
		Name: "reader",
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			return "", &ToolResultError{Text: raw}
		},
	}
	a := agentWithTool(t, tool)

	result, _, isError := a.executeTool(context.Background(), ToolCall{Name: "reader"})
	if !isError {
		t.Fatalf("expected isError=true")
	}
	if result != raw {
		t.Fatalf("expected verbatim text %q, got %q", raw, result)
	}
	if strings.Contains(result, "Error:") || strings.Contains(result, "tool error:") {
		t.Fatalf("result should not be re-wrapped, got %q", result)
	}
}

// A plain error still gets the generic "Error: " prefix (unchanged behaviour).
func TestExecuteToolGenericErrorWrapped(t *testing.T) {
	tool := Tool{
		Name: "boomer",
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			return "", errorsNew("boom")
		},
	}
	a := agentWithTool(t, tool)

	result, _, isError := a.executeTool(context.Background(), ToolCall{Name: "boomer"})
	if !isError {
		t.Fatalf("expected isError=true")
	}
	if result != "Error: boom" {
		t.Fatalf("expected 'Error: boom', got %q", result)
	}
}

// small local helper so the test file doesn't need the errors import name to
// clash with anything; keeps intent obvious.
func errorsNew(s string) error { return &simpleErr{s} }

type simpleErr struct{ s string }

func (e *simpleErr) Error() string { return e.s }

// TOOL-8: a hung (non-exempt) tool is abandoned after the per-call timeout with
// an actionable error, without waiting for the parent context.
func TestExecuteToolTimeout(t *testing.T) {
	tool := Tool{
		Name: "hang",
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			<-ctx.Done() // block until the agent's per-call timeout cancels us
			return "", ctx.Err()
		},
	}
	a := agentWithTool(t, tool, WithToolCallTimeout(50*time.Millisecond))

	start := time.Now()
	result, _, isError := a.executeTool(context.Background(), ToolCall{Name: "hang"})
	elapsed := time.Since(start)

	if !isError {
		t.Fatalf("expected isError=true on timeout")
	}
	if !strings.Contains(result, "timed out") {
		t.Fatalf("expected a timeout message, got %q", result)
	}
	if !strings.Contains(result, "hang") {
		t.Fatalf("timeout message should name the tool, got %q", result)
	}
	if elapsed > time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
}

// Exempt tools (bash/terminal) are NOT given a deadline: their handler must see
// a context without a deadline so their own timeout mechanism governs.
func TestExecuteToolExemptNoDeadline(t *testing.T) {
	var sawDeadline bool
	tool := Tool{
		Name: "bash",
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			_, sawDeadline = ctx.Deadline()
			return "ok", nil
		},
	}
	a := agentWithTool(t, tool, WithToolCallTimeout(50*time.Millisecond))

	result, _, isError := a.executeTool(context.Background(), ToolCall{Name: "bash"})
	if isError {
		t.Fatalf("unexpected error result: %q", result)
	}
	if result != "ok" {
		t.Fatalf("expected 'ok', got %q", result)
	}
	if sawDeadline {
		t.Fatalf("exempt tool should NOT receive a context deadline")
	}
}

// A non-exempt tool DOES receive a deadline.
func TestExecuteToolNonExemptHasDeadline(t *testing.T) {
	var sawDeadline bool
	tool := Tool{
		Name: "fetch",
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			_, sawDeadline = ctx.Deadline()
			return "ok", nil
		},
	}
	a := agentWithTool(t, tool, WithToolCallTimeout(time.Minute))

	if _, _, isError := a.executeTool(context.Background(), ToolCall{Name: "fetch"}); isError {
		t.Fatalf("unexpected error result")
	}
	if !sawDeadline {
		t.Fatalf("non-exempt tool should receive a context deadline")
	}
}

// Disabling the timeout (<=0) means no deadline is applied at all.
func TestExecuteToolTimeoutDisabled(t *testing.T) {
	var sawDeadline bool
	tool := Tool{
		Name: "fetch",
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			_, sawDeadline = ctx.Deadline()
			return "ok", nil
		},
	}
	a := agentWithTool(t, tool, WithToolCallTimeout(0))

	if _, _, isError := a.executeTool(context.Background(), ToolCall{Name: "fetch"}); isError {
		t.Fatalf("unexpected error result")
	}
	if sawDeadline {
		t.Fatalf("disabled timeout should not apply a deadline")
	}
}

func TestDefaultTimeoutExempt(t *testing.T) {
	cases := map[string]bool{
		"bash":                 true,
		"terminal_create":      true,
		"acp-tools__terminal":  true,
		"read":                 false,
		"grep":                 false,
		"someserver__web_grep": false,
	}
	for name, want := range cases {
		if got := defaultTimeoutExempt(name); got != want {
			t.Errorf("defaultTimeoutExempt(%q) = %v, want %v", name, got, want)
		}
	}
}

// Ensure args still parse through the timeout-wrapped path.
func TestExecuteToolArgsFlowThrough(t *testing.T) {
	var got string
	tool := Tool{
		Name: "echo",
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			got, _ = args["msg"].(string)
			return got, nil
		},
	}
	a := agentWithTool(t, tool, WithToolCallTimeout(time.Minute))

	call := ToolCall{Name: "echo", Args: mustArgs(t, map[string]any{"msg": "hi"})}
	if result, _, isError := a.executeTool(context.Background(), call); isError || result != "hi" {
		t.Fatalf("expected 'hi', got %q (isError=%v)", result, isError)
	}
	if got != "hi" {
		t.Fatalf("handler did not receive args, got %q", got)
	}
}
