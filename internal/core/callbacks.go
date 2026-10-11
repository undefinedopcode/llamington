package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"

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
	set := s.newToolCallbackSet(ctx, sess)
	return set.promptCallbacks()
}

// toolCallbackSet bundles the tool-lifecycle callbacks that stream a turn's
// activity to the client, plus the ID-tracking map that pairs calls to
// results. The prompt path builds one per turn; the idle path (unsolicited
// claude turns, e.g. background-task completions) keeps ONE for the session's
// lifetime so an unsolicited turn's pending card and its later lifecycle
// updates share IDs.
type toolCallbackSet struct {
	srv  *server
	sess *session.Session
	// ctx is the streaming/approval context captured at construction. For
	// prompt callbacks it is the RPC handler's ctx (turn-scoped); for the
	// idle set it is context.Background() (the set outlives turns).
	ctx context.Context
	// toolCallIDs maps name+args -> ToolCallID, pairing a call's lifecycle
	// events (approval → in_progress → result) to one ID.
	toolCallIDs map[string]string
	mu          sync.Mutex
}

// newToolCallbackSet constructs the set. ctx must outlive the callbacks' use;
// the ID map is owned by the set (one map per set).
func (s *server) newToolCallbackSet(ctx context.Context, sess *session.Session) *toolCallbackSet {
	return &toolCallbackSet{
		srv:         s,
		sess:        sess,
		ctx:         ctx,
		toolCallIDs: make(map[string]string),
	}
}

// getToolCallID returns the stable ID for a name+args pair, minting one on
// first sight.
//
// The key uses canonicalToolKey, not the raw args string: the same tool call's
// lifecycle events can carry differently-serialized args. With the claude code
// provider, the approval path (can_use_tool control request) decodes the input
// to a map and re-marshals it (Go sorts object keys), while OnToolCall/
// OnToolResult carry the tool_use block's raw bytes in claude's original key
// order. Keying on the raw string minted TWO IDs for one call, so the Pending
// update's ID never received a terminal status — the TUI status line
// accumulated zombie "running Edit, Edit, ..." entries.
func (set *toolCallbackSet) getToolCallID(name, args string) string {
	key := canonicalToolKey(name, args)
	set.mu.Lock()
	defer set.mu.Unlock()
	if id, ok := set.toolCallIDs[key]; ok {
		return id
	}
	id := uuid.New().String()
	set.toolCallIDs[key] = id
	return id
}

// dropToolCallID forgets a call once it reached a terminal status.
func (set *toolCallbackSet) dropToolCallID(name, args string) {
	set.mu.Lock()
	defer set.mu.Unlock()
	delete(set.toolCallIDs, canonicalToolKey(name, args))
}

// approve routes a tool approval through the authz waterfall and, when
// unresolved, the interactive permission dialog. Shared by the prompt path
// and the idle path — an unsolicited turn's tools deserve the same gating.
func (set *toolCallbackSet) approve(toolName, toolArgs string) (bool, string, error) {
	s := set.srv
	ctx := set.ctx
	sess := set.sess
	// Authorization runs through the internal/authz pipeline, which encodes
	// the SEC-4 waterfall in one place: a built-in deny stage → static
	// allowlist → optional LLM risk assessor → interactive ask. The deny
	// stage runs BEFORE the allowlist so an irreversible action (rm -rf, dd,
	// mkfs, git push --force, delete, secret writes, ...) can never be
	// auto-approved just because a rule matches. Anything the pipeline does
	// not resolve to Allow/Deny falls through to the interactive permission
	// dialog below.
	//
	// Bash is always eligible for auto mode. Non-bash tools are eligible only
	// when auto mode is active for the session AND the tool is in the
	// session's enabled-kinds set (AutoModeEnabledFor).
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
		// For bash, parse the structured command/cwd arguments the same way
		// as before so the shell pipeline sees the exact command.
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
			// Generate the tool call ID so the denial is tracked like any
			// other tool result.
			id := set.getToolCallID(toolName, toolArgs)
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
	id := set.getToolCallID(toolName, toolArgs)
	// Send pending status before requesting permission
	s.bridge.SendToolCallUpdate(ctx, sess.ID, acp.ToolCallUpdate{
		ToolCallID: id,
		Title:      toolName,
		Kind:       agent.GetToolKindFromName(toolName),
		Status:     acp.ToolStatusPending,
		RawInput:   json.RawMessage(toolArgs),
	})
	return s.bridge.ApproveToolCall(ctx, sess.ID, id, toolName, toolArgs)
}

// toolCall emits the in_progress update for a tool call.
func (set *toolCallbackSet) toolCall(name, args string) {
	s := set.srv
	id := set.getToolCallID(name, args)
	s.bridge.SendToolCallUpdate(set.ctx, set.sess.ID, acp.ToolCallUpdate{
		ToolCallID: id,
		Title:      name,
		Kind:       agent.GetToolKindFromName(name),
		Status:     acp.ToolStatusInProgress,
		RawInput:   json.RawMessage(args),
	})
}

// toolResult emits the terminal update for a tool call, with the display
// normalization the TUI expects (bash JSON, MCP wrapping, planner plan_update).
func (set *toolCallbackSet) toolResult(name, args, result, display string, isError bool) {
	s := set.srv
	ctx := set.ctx
	sess := set.sess
	status := acp.ToolStatusCompleted
	if isError {
		status = acp.ToolStatusFailed
	}
	id := set.getToolCallID(name, args)
	set.dropToolCallID(name, args)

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

	// After a planner tool mutates the plan, emit a plan_update so a UI can
	// render the live plan state without parsing tool text.
	if s.bridge.IsPlannerTool(name) {
		s.bridge.SendPlanUpdate(ctx, sess.ID, s.bridge.Plan(sess.ID))
	}
}

// promptCallbacks projects the set onto session.PromptCallbacks for the
// ordinary per-turn path.
func (set *toolCallbackSet) promptCallbacks() session.PromptCallbacks {
	s := set.srv
	ctx := set.ctx
	sess := set.sess
	return session.PromptCallbacks{
		OnToolApproval: set.approve,
		OnToolCall:     set.toolCall,
		OnToolResult:   set.toolResult,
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

// idleHandler projects the set onto agent.IdleTurnHandler for unsolicited
// claude turns (background-task completions): the same tool gating and the
// same streaming, plus the agent_message finalize marker so the client flushes
// the turn's chunks into a permanent message — exactly how cron-fired turns
// finalize (see the TUI's async-turn handling).
func (set *toolCallbackSet) idleHandler() agent.IdleTurnHandler {
	s := set.srv
	sess := set.sess
	return agent.IdleTurnHandler{
		OnChunk: func(chunk string) {
			s.bridge.SendMessageChunk(context.Background(), sess.ID, chunk)
		},
		OnToolCall: func(call agent.ToolCall) {
			set.toolCall(call.Name, string(call.Args))
		},
		OnToolResult: func(call agent.ToolCall, result, display string, isError bool) {
			set.toolResult(call.Name, string(call.Args), result, display, isError)
		},
		OnApproval: func(call agent.ToolCall) (bool, string, error) {
			return set.approve(call.Name, string(call.Args))
		},
		OnUnsolicitedTurn: func(text string) {
			// Finalize the streamed turn: agent_message tells the client to
			// flush accumulated chunks into a permanent message (async-turn
			// finalize marker), then refresh the context display.
			s.bridge.SendMessage(context.Background(), sess.ID)
			if a := sess.Agent(); a != nil {
				info := a.ContextInfo()
				s.bridge.SendContextInfo(context.Background(), sess.ID, info.EstimatedTokens, info.MaxTokens, a.Model())
			}
		},
	}
}

// wireIdleTurnHandler installs the idle handler on the session's provider when
// it is a Claude Code provider (the only provider that runs unsolicited turns
// today). Idempotent: each call constructs a fresh set (the previous handler's
// map dies with it) and the provider keeps its own copy. Called after agent
// creation in the session paths that may attach a claude provider: session
// new, model switch, and session restore.
func (s *server) wireIdleTurnHandler(sess *session.Session) {
	a := sess.Agent()
	if a == nil {
		return
	}
	ccp, ok := a.Provider().(*agent.ClaudeCodeProvider)
	if !ok {
		return
	}
	set := s.newToolCallbackSet(context.Background(), sess)
	ccp.SetIdleTurnHandler(set.idleHandler())
}
