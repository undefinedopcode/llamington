package agent

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// slowTool returns a Tool whose handler sleeps for d, records concurrency
// against the shared gauge, and echoes its name.
func slowTool(name string, d time.Duration, cur, peak *int32) Tool {
	return Tool{
		Name:        name,
		Description: "test tool",
		Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			n := atomic.AddInt32(cur, 1)
			for {
				p := atomic.LoadInt32(peak)
				if n <= p || atomic.CompareAndSwapInt32(peak, p, n) {
					break
				}
			}
			time.Sleep(d)
			atomic.AddInt32(cur, -1)
			return "result-" + name, nil
		},
	}
}

func batchResponses(calls []ToolCall) []ChatResponse {
	return []ChatResponse{
		{ToolCalls: calls, FinishReason: "tool_calls"},
		{Content: "done", FinishReason: "stop"},
	}
}

// A batch of read-kind tools executes concurrently, and results land in
// history in the original call order regardless of completion order.
func TestToolBatchParallelExecution(t *testing.T) {
	var cur, peak int32
	// "read" and "grep" are parallel-safe kinds. slow finishes last despite
	// being first in the batch, so order preservation is actually exercised.
	tools := []Tool{
		slowTool("read", 80*time.Millisecond, &cur, &peak),
		slowTool("grep", 10*time.Millisecond, &cur, &peak),
	}
	provider := &mockProvider{responses: batchResponses([]ToolCall{
		{ID: "c1", Name: "read", Args: json.RawMessage(`{}`)},
		{ID: "c2", Name: "grep", Args: json.RawMessage(`{}`)},
	})}
	a := New(provider, WithModel("test"), WithTools(tools))

	start := time.Now()
	if _, err := a.Run(context.Background(), "go", nil, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	elapsed := time.Since(start)

	if atomic.LoadInt32(&peak) < 2 {
		t.Errorf("peak concurrency = %d, want 2 (calls did not overlap)", peak)
	}
	if elapsed > 150*time.Millisecond {
		t.Errorf("batch took %v, want ~80ms (slowest call), not the sum", elapsed)
	}

	// Results appended in call order: c1 (slow) before c2 (fast).
	var toolMsgs []Message
	for _, m := range a.messages {
		if m.Role == RoleTool {
			toolMsgs = append(toolMsgs, m)
		}
	}
	if len(toolMsgs) != 2 {
		t.Fatalf("got %d tool messages, want 2", len(toolMsgs))
	}
	if toolMsgs[0].ToolCallID != "c1" || toolMsgs[0].Content != "result-read" {
		t.Errorf("first result = %s/%s, want c1/result-read", toolMsgs[0].ToolCallID, toolMsgs[0].Content)
	}
	if toolMsgs[1].ToolCallID != "c2" || toolMsgs[1].Content != "result-grep" {
		t.Errorf("second result = %s/%s, want c2/result-grep", toolMsgs[1].ToolCallID, toolMsgs[1].Content)
	}
}

// A batch containing a mutating kind (edit) must stay strictly sequential.
func TestToolBatchMutatingStaysSequential(t *testing.T) {
	var cur, peak int32
	tools := []Tool{
		slowTool("read", 30*time.Millisecond, &cur, &peak),
		slowTool("edit", 30*time.Millisecond, &cur, &peak),
	}
	provider := &mockProvider{responses: batchResponses([]ToolCall{
		{ID: "c1", Name: "read", Args: json.RawMessage(`{}`)},
		{ID: "c2", Name: "edit", Args: json.RawMessage(`{}`)},
	})}
	a := New(provider, WithModel("test"), WithTools(tools))

	if _, err := a.Run(context.Background(), "go", nil, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if atomic.LoadInt32(&peak) != 1 {
		t.Errorf("peak concurrency = %d, want 1 (mutating batch must be sequential)", peak)
	}
}

// Denied and unknown-tool calls settle in phase 1 but their results must still
// appear in history at their original batch position.
func TestToolBatchDenialAndUnknownOrdering(t *testing.T) {
	var cur, peak int32
	tools := []Tool{
		slowTool("read", 5*time.Millisecond, &cur, &peak),
		slowTool("grep", 5*time.Millisecond, &cur, &peak),
	}
	provider := &mockProvider{responses: batchResponses([]ToolCall{
		{ID: "c1", Name: "read", Args: json.RawMessage(`{}`)},
		{ID: "c2", Name: "nonexistent", Args: json.RawMessage(`{}`)},
		{ID: "c3", Name: "grep", Args: json.RawMessage(`{}`)},
	})}
	a := New(provider, WithModel("test"), WithTools(tools))

	var mu sync.Mutex
	var notified []string
	callbacks := &AgentCallbacks{
		OnApproval: func(call ToolCall) (bool, string, error) {
			return call.Name != "grep", "", nil // deny c3
		},
		OnToolResult: func(call ToolCall, result, display string, isError bool) {
			mu.Lock()
			notified = append(notified, call.ID)
			mu.Unlock()
		},
	}
	if _, err := a.Run(context.Background(), "go", nil, callbacks); err != nil {
		t.Fatalf("Run: %v", err)
	}

	var toolMsgs []Message
	for _, m := range a.messages {
		if m.Role == RoleTool {
			toolMsgs = append(toolMsgs, m)
		}
	}
	if len(toolMsgs) != 3 {
		t.Fatalf("got %d tool messages, want 3", len(toolMsgs))
	}
	wantOrder := []string{"c1", "c2", "c3"}
	for i, want := range wantOrder {
		if toolMsgs[i].ToolCallID != want {
			t.Errorf("history position %d = %s, want %s", i, toolMsgs[i].ToolCallID, want)
		}
	}
	if toolMsgs[0].Content != "result-read" {
		t.Errorf("c1 content = %q, want result-read", toolMsgs[0].Content)
	}
	if want := "[ERROR] Unknown tool: nonexistent"; len(toolMsgs[1].Content) < len(want) || toolMsgs[1].Content[:len(want)] != want {
		t.Errorf("c2 content = %q, want unknown-tool error", toolMsgs[1].Content)
	}
	if want := "[DENIED]"; toolMsgs[2].Content[:len(want)] != want {
		t.Errorf("c3 content = %q, want denial", toolMsgs[2].Content)
	}
	if len(notified) != 3 {
		t.Errorf("OnToolResult fired %d times, want 3 (%v)", len(notified), notified)
	}
}
