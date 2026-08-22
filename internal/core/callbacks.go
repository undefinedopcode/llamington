package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/authz"
	"github.com/undefinedopcode/ollama-acp/internal/session"
)

// canonicalToolKey returns a stable name+args key for matching a tool call's
// lifecycle events (approval → in_progress → result) to a single ToolCallID.
// The args JSON is round-tripped through encoding/json — which sorts object
// keys and normalizes whitespace — so two semantically-identical argument
// payloads produce the same key regardless of how their emitter serialized
// them (e.g. the claude code approval path re-marshals a decoded map while
// the tool_use block carries the provider's original bytes). Non-JSON args
// fall back to the raw string, preserving the old behaviour.
func canonicalToolKey(name, args string) string {
	var v any
	if err := json.Unmarshal([]byte(args), &v); err != nil {
		return name + args
	}
	b, err := json.Marshal(v)
	if err != nil {
		return name + args
	}
	return name + string(b)
}

// buildPromptCallbacks constructs the PromptCallbacks that stream a turn's
// tool calls, chunks, and compaction events to the client (and run the bash
// authz waterfall + interactive permission dialog). It is shared by the
// session/prompt RPC handler and the cron fire path (Engine.EnqueueCronPrompt)
// so a fired scheduled turn is indistinguishable from a user turn on the wire.
//
// ctx and sess are captured by the closures; the caller is responsible for
// their lifetime (ctx must live for the whole turn).
func (s *server) buildPromptCallbacks(ctx context.Context, sess *session.Session) session.PromptCallbacks {
	// Tool call ID generation and tracking: name+args -> ID for matching calls
	// to results. Per-turn map; safe because the queue runs one turn at a time.
	//
	// The key uses canonicalToolKey, not the raw args string: the same tool
	// call's lifecycle events can carry differently-serialized args. With the
	// claude code provider, the approval path (can_use_tool control request)
	// decodes the input to a map and re-marshals it (Go sorts object keys),
	// while OnToolCall/OnToolResult carry the tool_use block's raw bytes in
	// claude's original key order. Keying on the raw string minted TWO IDs for
	// one call, so the Pending update's ID never received a terminal status —
	// the TUI status line accumulated zombie "running Edit, Edit, ..." entries.
	toolCallIDs := make(map[string]string)
	getToolCallID := func(name, args string) string {
		key := canonicalToolKey(name, args)
		if id, ok := toolCallIDs[key]; ok {
			return id
		}
		id := uuid.New().String()
		toolCallIDs[key] = id
		return id
	}

	return session.PromptCallbacks{
		OnToolApproval: func(toolName, toolArgs string) (bool, string, error) {
			// Authorization runs through the internal/authz pipeline, which
			// encodes the SEC-4 waterfall in one place: a built-in deny stage →
			// static allowlist → optional LLM risk assessor → interactive ask.
			// The deny stage runs BEFORE the allowlist so an irreversible action
			// (rm -rf, dd, mkfs, git push --force, delete, secret writes, ...)
			// can never be auto-approved just because a rule matches. Anything
			// the pipeline does not resolve to Allow/Deny falls through to the
			// interactive permission dialog below.
			//
			// Bash is always eligible for auto mode. Non-bash tools are eligible
			// only when auto mode is active for the session AND the tool is in
			// the session's enabled-kinds set (AutoModeEnabledFor).
			kind := agent.GetToolKindFromName(toolName)
			eligible := toolName == "bash" || s.bridge.AutoModeEnabledFor(sess.ID, toolName)
			if eligible {
				var args map[string]any
				_ = json.Unmarshal([]byte(toolArgs), &args)
				req := authz.ToolRequest{
					Name: toolName,
					Kind: string(kind),
					Args: args,
					CWD:  sess.CWD,
				}
				// For bash, parse the structured command/cwd arguments the same
				// way as before so the shell pipeline sees the exact command.
				if toolName == "bash" {
					var b struct {
						Command string `json:"command"`
						Cwd     string `json:"cwd"`
					}
					if err := json.Unmarshal([]byte(toolArgs), &b); err == nil {
						req.Command = b.Command
						if b.Cwd != "" {
							req.CWD = b.Cwd
						}
					}
				}
				pipeline := authz.NewPipeline(
					authz.WithAllowedPrefixes(sess.AllowedBashPrefixes),
					authz.WithAssessor(s.bridge.RiskAssessor(sess.ID)),
				)
				decision := pipeline.Check(ctx, req)
				switch decision.Action {
				case authz.Allow:
					slog.Info("tool auto-approved", "tool", toolName, "stage", decision.Stage, "reason", decision.Reason)
					return true, "", nil
				case authz.Deny:
					reason := "Auto-mode denied this call."
					if decision.Reason != "" {
						reason = "Auto-mode denied: " + decision.Reason
					}
					slog.Info("tool auto-denied", "tool", toolName, "stage", decision.Stage, "reason", decision.Reason)
					// Generate the tool call ID so the denial is tracked
					// like any other tool result.
					id := getToolCallID(toolName, toolArgs)
					s.bridge.SendToolCallUpdate(ctx, sess.ID, acp.ToolCallUpdate{
						ToolCallID: id,
						Title:      toolName,
						Kind:       kind,
						Status:     acp.ToolStatusFailed,
						RawInput:   json.RawMessage(toolArgs),
					})
					return false, reason, nil
				default: // authz.Ask: fall through to interactive dialog.
					slog.Info("tool asks user", "tool", toolName, "stage", decision.Stage, "reason", decision.Reason)
				}
			}

			// Interactive permission dialog on the client.
			// Generate ID here first (approval happens before OnToolCall)
			id := getToolCallID(toolName, toolArgs)
			// Send pending status before requesting permission
			s.bridge.SendToolCallUpdate(ctx, sess.ID, acp.ToolCallUpdate{
				ToolCallID: id,
				Title:      toolName,
				Kind:       agent.GetToolKindFromName(toolName),
				Status:     acp.ToolStatusPending,
				RawInput:   json.RawMessage(toolArgs),
			})
			return s.bridge.ApproveToolCall(ctx, sess.ID, id, toolName, toolArgs)
		},
		OnToolCall: func(name, args string) {
			id := getToolCallID(name, args)
			s.bridge.SendToolCallUpdate(ctx, sess.ID, acp.ToolCallUpdate{
				ToolCallID: id,
				Title:      name,
				Kind:       agent.GetToolKindFromName(name),
				Status:     acp.ToolStatusInProgress,
				RawInput:   json.RawMessage(args),
			})
		},
		OnToolResult: func(name, args, result, display string, isError bool) {
			status := acp.ToolStatusCompleted
			if isError {
				status = acp.ToolStatusFailed
			}
			id := getToolCallID(name, args)
			delete(toolCallIDs, canonicalToolKey(name, args))

			// Parse tool result to extract content for display
			var content []acp.ToolCallContent
			var rawOutput json.RawMessage

			// Get the text content - either from MCP format or raw
			text := result

			// Try to parse as MCP content format first (for backward compatibility)
			var mcpResult struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			}
			if err := json.Unmarshal([]byte(result), &mcpResult); err == nil && len(mcpResult.Content) > 0 {
				text = mcpResult.Content[0].Text
			}

			// Handle bash tool specially - parse structured JSON if present
			if name == "bash" {
				var bashResult struct {
					ExitCode int    `json:"exitCode"`
					Stdout   string `json:"stdout"`
					Stderr   string `json:"stderr"`
				}
				if err := json.Unmarshal([]byte(text), &bashResult); err == nil {
					// Use structured rawOutput for bash
					rawOutput, _ = json.Marshal(bashResult)
					// Display combined output in content
					displayText := bashResult.Stdout
					if bashResult.Stderr != "" {
						if displayText != "" {
							displayText += "\n"
						}
						displayText += bashResult.Stderr
					}
					if displayText != "" {
						content = append(content, acp.ToolCallContent{
							Type: "content",
							Content: &acp.ContentBlock{
								Type: "text",
								Text: displayText,
							},
						})
					}
				}
			}

			// Default: use text as content if not already set
			if len(content) == 0 && text != "" {
				content = append(content, acp.ToolCallContent{
					Type: "content",
					Content: &acp.ContentBlock{
						Type: "text",
						Text: text,
					},
				})
			}

			if rawOutput == nil {
				// Wrap result in MCP-like format so extractMCPText can find it.
				// A display-only payload (e.g. replace_lines' removed lines, sent
				// via the agent display side channel) is a JSON object whose keys
				// — such as "old_content" — are merged in at the top level next to
				// "text". The TUI reads those keys for rendering (see
				// internal/llamington/render_tool.go); the model never sees them
				// because the display payload is kept out of the agent's message
				// history. On session restore the sibling keys are stripped before
				// replay so they never re-enter model context (see
				// handleSessionLoadContext / modelToolOutput).
				wrapped := map[string]json.RawMessage{}
				if display != "" {
					if err := json.Unmarshal([]byte(display), &wrapped); err != nil {
						wrapped = map[string]json.RawMessage{}
					}
				}
				wrapped["text"], _ = json.Marshal(text)
				rawOutput, _ = json.Marshal(wrapped)
			}

			s.bridge.SendToolCallUpdate(ctx, sess.ID, acp.ToolCallUpdate{
				ToolCallID: id,
				Title:      name,
				Kind:       agent.GetToolKindFromName(name),
				Status:     status,
				RawInput:   json.RawMessage(args),
				RawOutput:  rawOutput,
				Content:    content,
			})

			// After a planner tool mutates the plan, emit a plan_update so a
			// UI can render the live plan state without parsing tool text.
			if s.bridge.IsPlannerTool(name) {
				s.bridge.SendPlanUpdate(ctx, sess.ID, s.bridge.Plan(sess.ID))
			}
		},
		OnChunk: func(chunk string) {
			s.bridge.SendMessageChunk(ctx, sess.ID, chunk)
		},
		OnCompacted: func(summary string, tokensBefore, tokensAfter int) {
			// Refresh TUI status bar token count
			if a := sess.Agent(); a != nil {
				info := a.ContextInfo()
				s.bridge.SendContextInfo(ctx, sess.ID, info.EstimatedTokens, info.MaxTokens, a.Model())
			}
			// Notify user
			s.bridge.SendCommandOutput(ctx, sess.ID,
				fmt.Sprintf("[Auto-compact] Conversation history summarized to save context space. (%d → %d tokens)",
					tokensBefore, tokensAfter))
		},
	}
}
