package agent

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
)

// runToolCalls executes one model turn's batch of tool calls and appends every
// result to a.messages in the batch's original call order.
//
// Approvals always run serially first — the TUI can only present one
// permission dialog at a time. Execution is then concurrent when every pending
// call is a parallel-safe kind (read/search/fetch): models that batch
// independent lookups (Grok, GLM) pay the latency of the slowest call instead
// of the sum. Any mutating or executing call (edit/write/bash/delete/unknown
// kinds) keeps the whole batch sequential, preserving strict ordering
// semantics for side effects.
func (a *Agent) runToolCalls(ctx context.Context, calls []ToolCall, callbacks *AgentCallbacks) error {
	type outcome struct {
		result   string
		display  string
		isError  bool
		resolved bool // settled without execution (unknown tool / denied); never compressed
	}
	outcomes := make([]outcome, len(calls))
	var pending []int

	// Phase 1 (serial): existence checks, approvals, and "in progress"
	// notifications, in call order.
	for i, call := range calls {
		if !a.hasTool(call.Name) {
			msg := fmt.Sprintf("[ERROR] Unknown tool: %s. Check available tools and try again.", call.Name)
			outcomes[i] = outcome{result: msg, isError: true, resolved: true}
			if callbacks != nil && callbacks.OnToolResult != nil {
				callbacks.OnToolResult(call, msg, "", true)
			}
			continue
		}

		// Check approval (sends "pending" status)
		if callbacks != nil && callbacks.OnApproval != nil {
			approved, reason, err := callbacks.OnApproval(call)
			if err != nil {
				return fmt.Errorf("approval: %w", err)
			}
			if !approved {
				// Build denial message. An optional reason (e.g. from the
				// auto-mode risk assessor) is included so the model and the
				// user understand *why* the call was blocked, not just that
				// it was.
				denied := "[DENIED] User denied this tool call. STOP and ask the user how to proceed. Do NOT retry."
				if reason != "" {
					denied = fmt.Sprintf("[DENIED] %s STOP and ask the user how to proceed. Do NOT retry.", reason)
				}
				outcomes[i] = outcome{result: denied, resolved: true}
				if callbacks.OnToolResult != nil {
					callbacks.OnToolResult(call, denied, "", true)
				}
				continue
			}
		}

		// Tool approved - notify it's starting (sends "in_progress" status)
		if callbacks != nil && callbacks.OnToolCall != nil {
			callbacks.OnToolCall(call)
		}
		pending = append(pending, i)
	}

	execOne := func(i int) (string, string, bool) {
		call := calls[i]
		slog.Debug("agent executing tool", "name", call.Name, "id", call.ID)
		result, display, isError := a.executeTool(ctx, call)
		slog.Debug("agent tool result", "name", call.Name, "is_error", isError, "result_len", len(result))
		return result, display, isError
	}

	// Phase 2: execute pending calls.
	if a.batchParallelizable(calls, pending) {
		var wg sync.WaitGroup
		// Callbacks fire as each call completes, serialized: the transport and
		// TUI pair updates by tool call ID, but the callback chain itself is
		// not written for concurrent invocation.
		var cbMu sync.Mutex
		for _, i := range pending {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				result, display, isError := execOne(i)
				outcomes[i] = outcome{result: result, display: display, isError: isError}
				if callbacks != nil && callbacks.OnToolResult != nil {
					cbMu.Lock()
					callbacks.OnToolResult(calls[i], result, display, isError)
					cbMu.Unlock()
				}
			}(i)
		}
		wg.Wait()
	} else {
		for _, i := range pending {
			result, display, isError := execOne(i)
			outcomes[i] = outcome{result: result, display: display, isError: isError}
			if callbacks != nil && callbacks.OnToolResult != nil {
				// Send the full model-facing result plus any display-only
				// payload to the callback; only the (possibly compressed)
				// model-facing result is appended to a.messages below.
				callbacks.OnToolResult(calls[i], result, display, isError)
			}
		}
	}

	// Phase 3 (serial): append results to history in original call order,
	// compressing oversized executed results.
	for i, call := range calls {
		o := outcomes[i]
		stored := o.result
		if !o.resolved && a.contextManager != nil && a.maxToolResult > 0 {
			stored = a.contextManager.CompressToolResultWithName(call.Name, o.result, a.maxToolResult)
		}
		a.messages = append(a.messages, Message{
			Role:       RoleTool,
			ToolCallID: call.ID,
			Name:       call.Name,
			Content:    stored,
		})
	}
	return nil
}

// hasTool reports whether a tool with the given name is registered.
func (a *Agent) hasTool(name string) bool {
	for i := range a.tools {
		if a.tools[i].Name == name {
			return true
		}
	}
	return false
}

// batchParallelizable reports whether the pending calls of a batch may execute
// concurrently: more than one call, all of parallel-safe kinds.
func (a *Agent) batchParallelizable(calls []ToolCall, pending []int) bool {
	if len(pending) < 2 {
		return false
	}
	for _, i := range pending {
		if !parallelSafeKind(GetToolKindFromName(calls[i].Name)) {
			return false
		}
	}
	return true
}
