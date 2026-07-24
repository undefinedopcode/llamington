package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/authz"
	"github.com/undefinedopcode/ollama-acp/internal/bridge"
	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/session"
	"github.com/undefinedopcode/ollama-acp/internal/transcript"
	"github.com/undefinedopcode/ollama-acp/internal/transport"
)

// server handles ACP protocol methods. It is an internal binding of an Engine
// onto a specific transport.Handler; the Engine owns the long-lived state
// (session manager, transcript logger) while the bridge drives client
// callbacks.
type server struct {
	engine *Engine
	bridge *bridge.Bridge
}

// register registers all ACP method handlers onto the handler.
func (s *server) register(handler *transport.Handler) {
	handler.Register(acp.MethodInitialize, s.handleInitialize)
	handler.Register(acp.MethodSessionNew, s.handleSessionNew)
	handler.Register(acp.MethodSessionList, s.handleSessionList)
	handler.Register(acp.MethodSessionLoad, s.handleSessionLoad)
	handler.Register(acp.MethodSessionLoadContext, s.handleSessionLoadContext)
	handler.Register(acp.MethodSessionPrompt, s.handleSessionPrompt)
	handler.Register(acp.MethodSessionCancel, s.handleSessionCancel)
	handler.Register(acp.MethodSessionGetPrompt, s.handleGetSystemPrompt)
	handler.Register(acp.MethodSessionSetPrompt, s.handleSetSystemPrompt)
	handler.Register(acp.MethodSessionListPermissions, s.handleListPermissions)
	handler.Register(acp.MethodSessionClearPermissions, s.handleClearPermissions)
}

// handleListPermissions returns the cached permission rules for a session.
func (s *server) handleListPermissions(ctx context.Context, params json.RawMessage) (any, error) {
	var req struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal session/list_permissions request: %w", err)
	}
	return &acp.ListPermissionsResponse{Rules: s.bridge.ListPermissions(req.SessionID)}, nil
}

// handleClearPermissions clears the cached permission rules for a session.
func (s *server) handleClearPermissions(ctx context.Context, params json.RawMessage) (any, error) {
	var req struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal session/clear_permissions request: %w", err)
	}
	return &acp.ClearPermissionsResponse{Cleared: s.bridge.ClearPermissions(req.SessionID)}, nil
}

// handleInitialize handles the initialize method.
func (s *server) handleInitialize(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.InitializeRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal initialize request: %w", err)
	}

	// Store client capabilities
	s.engine.sessionMgr.SetClientCapabilities(req.ClientCapabilities)

	// Build response
	resp := &acp.InitializeResponse{
		ProtocolVersion: acp.ProtocolVersion,
		AgentCapabilities: &acp.AgentCapabilities{
			MCPCapabilities: &acp.MCPCapabilities{
				MCPServers: true,
			},
			PromptCapabilities: &acp.PromptCapabilities{
				Text:  true,
				Image: true,
			},
			Commands: []acp.SlashCommand{
				{Name: "help", Description: "List available commands"},
				{Name: "clear", Description: "Clear conversation history"},
				{Name: "compact", Description: "Compress context by summarizing old messages"},
				{Name: "context", Description: "Show token usage and context info"},
				{Name: "cache", Description: "Show prompt caching statistics (Anthropic only)"},
				{Name: "model", Description: "Show or switch model (preserves context)", Args: "[name]"},
				{Name: "models", Description: "List available Ollama models"},
				{Name: "time", Description: "Display current time"},
				{Name: "rag", Description: "Show RAG status or manage knowledge", Args: "[reload|search <query>]"},
				{Name: "memory", Description: "Show memory status or list entries", Args: "[list|search <query>|decay|autorecall [on|off]]"},
				{Name: "auto", Description: "Show or toggle LLM auto-approval mode for bash", Args: "[on|off]"},
				{Name: "vision", Description: "Show or toggle image-captioning proxy for non-vision models", Args: "[on|off]"},
			},
		},
		AgentInfo: &acp.Implementation{
			Name:    agentName,
			Version: agentVersion,
		},
		AuthMethods: []acp.AuthMethod{}, // No auth required
		Model:       s.engine.cfg.Model,
	}

	return resp, nil
}

// handleSessionNew handles the session/new method.
func (s *server) handleSessionNew(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.NewSessionRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal session/new request: %w", err)
	}

	// Default an empty/root CWD to the server's working directory. The web UI
	// sends cwd "/" because the browser has no real project path; without this
	// its transcripts would land in an empty/unnamed project folder separate
	// from the TUI's, so /resume and the web sidebar would disagree.
	if req.CWD == "" || req.CWD == "/" {
		if wd, err := os.Getwd(); err == nil {
			req.CWD = wd
		}
	}

	// Fall back to the server's config defaults for bash prefixes and auto
	// mode when the client omits them. The TUI and the MCP registry both
	// forward these from config, but the web UI's session/new request only
	// carries cwd — without this fallback every bash call would skip the
	// allowlist/assessor waterfall and prompt interactively, making the web
	// UI noticeably chattier than the TUI even with identical config.
	if req.AllowedBashPrefixes == nil {
		req.AllowedBashPrefixes = s.engine.cfg.AllowedBashPrefixes
	}
	if req.AutoMode == nil {
		req.AutoMode = s.engine.cfg.AutoMode.ToSessionConfig()
	}
	// Same fallback for the vision proxy: the TUI and MCP registry forward
	// this from config, but the web UI's session/new request only carries cwd.
	// Without it, image attachments to a non-vision main model flow straight
	// through to the provider, which returns "model does not support images".
	if req.VisionProxy == nil {
		req.VisionProxy = s.engine.cfg.VisionProxy.ToSessionConfig()
	}

	// Create session
	sess, err := s.engine.sessionMgr.NewSession(&req)
	if err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}

	// Start transcript logging for this session
	if err := s.engine.logger.StartSession(sess.ID, sess.CWD); err != nil {
		slog.Warn("failed to start transcript", "error", err)
	}

	// Setup MCPHost for this session (forward client RAG config if provided)
	if err := s.bridge.SetupSession(ctx, sess, req.RAG); err != nil {
		s.engine.sessionMgr.CloseSession(sess.ID)
		return nil, fmt.Errorf("setup session: %w", err)
	}

	resp := &acp.NewSessionResponse{
		SessionID: sess.ID,
	}

	return resp, nil
}

// displayOnlyOutputKeys are the top-level keys a tool's RawOutput may carry that
// are meant for the TUI only and must never be replayed into the model's context
// on session restore. They are injected by the agent display side channel (see
// internal/core/handlers.go OnToolResult and internal/agent/display.go); the
// canonical example is replace_lines' "old_content" (the red-diff side).
var displayOnlyOutputKeys = []string{"old_content"}

// modelToolOutput returns the model-facing form of a persisted tool RawOutput,
// stripping display-only keys so restored history matches what the model saw
// live (where display payloads never entered its context). Non-object outputs
// (e.g. bash's structured {"exitCode",...} or plain text) and outputs without
// any display-only key are returned unchanged.
func modelToolOutput(rawOutput string) string {
	if rawOutput == "" {
		return rawOutput
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rawOutput), &obj); err != nil {
		return rawOutput // not a JSON object — leave as-is
	}
	stripped := false
	for _, k := range displayOnlyOutputKeys {
		if _, ok := obj[k]; ok {
			delete(obj, k)
			stripped = true
		}
	}
	if !stripped {
		return rawOutput
	}
	cleaned, err := json.Marshal(obj)
	if err != nil {
		return rawOutput
	}
	return string(cleaned)
}

// handleSessionLoadContext handles the session/load_context method.
// This loads conversation history into the agent's context.
func (s *server) handleSessionLoadContext(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.SessionLoadRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal session/load request: %w", err)
	}

	// Get session
	sess, err := s.engine.sessionMgr.GetSession(req.SessionID)
	if err != nil {
		return nil, fmt.Errorf("get session: %w", err)
	}

	// Get agent
	a := sess.Agent()
	if a == nil {
		return nil, fmt.Errorf("session has no agent")
	}

	// Convert messages to agent format.
	// Tool results must follow an assistant message that contains matching
	// ToolCalls entries, otherwise providers like Ollama reject the sequence.
	// The transcript stores tool calls as separate "tool" messages without
	// this pairing, so we reconstruct it here by grouping consecutive tool
	// messages and synthesizing an assistant message with ToolCalls.
	var agentMessages []agent.Message
	toolCounter := 0
	for i := 0; i < len(req.Messages); i++ {
		msg := req.Messages[i]
		switch msg.Role {
		case "user":
			agentMessages = append(agentMessages, agent.Message{
				Role:    agent.RoleUser,
				Content: msg.Content,
			})
		case "assistant":
			// Check if the next messages are tool calls — if so, fold them
			// into this assistant message's ToolCalls and emit tool results.
			var toolCalls []agent.ToolCall
			var toolResults []agent.Message
			for i+1 < len(req.Messages) && req.Messages[i+1].Role == "tool" {
				i++
				tmsg := req.Messages[i]
				toolCounter++
				callID := fmt.Sprintf("restored_%d", toolCounter)
				toolCalls = append(toolCalls, agent.ToolCall{
					ID:   callID,
					Name: tmsg.ToolName,
					Args: json.RawMessage(tmsg.ToolInput),
				})
				toolResults = append(toolResults, agent.Message{
					Role:       agent.RoleTool,
					ToolCallID: callID,
					Name:       tmsg.ToolName,
					Content:    modelToolOutput(tmsg.ToolOutput),
				})
			}
			agentMessages = append(agentMessages, agent.Message{
				Role:      agent.RoleAssistant,
				Content:   msg.Content,
				ToolCalls: toolCalls,
			})
			agentMessages = append(agentMessages, toolResults...)
		case "tool":
			// Tool message not preceded by an assistant message — synthesize one.
			toolCounter++
			callID := fmt.Sprintf("restored_%d", toolCounter)
			agentMessages = append(agentMessages, agent.Message{
				Role: agent.RoleAssistant,
				ToolCalls: []agent.ToolCall{{
					ID:   callID,
					Name: msg.ToolName,
					Args: json.RawMessage(msg.ToolInput),
				}},
			})
			agentMessages = append(agentMessages, agent.Message{
				Role:       agent.RoleTool,
				ToolCallID: callID,
				Name:       msg.ToolName,
				Content:    modelToolOutput(msg.ToolOutput),
			})
		}
	}

	// Restore the history
	a.RestoreHistory(agentMessages)

	slog.Debug("session context restored", "session", req.SessionID, "messages", len(agentMessages))

	return map[string]any{"success": true, "messagesLoaded": len(agentMessages)}, nil
}

// handleSessionList lists resumable transcript sessions for the caller's
// project (keyed by the caller session's CWD), excluding the caller's own
// session. This is the server-side backing for the web UI's chat-history list
// and mirrors the TUI /resume picker (which uses transcript.ListSessions with
// the model's cwd).
func (s *server) handleSessionList(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.SessionListRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal session/list request: %w", err)
	}

	cwd := "/"
	if sess, err := s.engine.sessionMgr.GetSession(req.SessionID); err == nil && sess.CWD != "" {
		cwd = sess.CWD
	}

	transcriptDir := s.engine.cfg.TranscriptDir
	if transcriptDir == "" {
		transcriptDir = config.DefaultConfig().TranscriptDir
	}

	sessions, err := transcript.ListSessions(transcriptDir, cwd)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}

	out := make([]acp.SessionSummary, 0, len(sessions))
	for _, si := range sessions {
		if si.ID == req.SessionID {
			continue // can't resume the session you're in
		}
		out = append(out, acp.SessionSummary{
			ID:        si.ID,
			StartTime: si.StartTime,
			Preview:   si.Preview,
		})
	}
	return &acp.SessionListResponse{Sessions: out}, nil
}

// handleSessionLoad reads a transcript session's full conversation history and
// returns it as ContextMessages, ready for the client to render and (optionally)
// feed back via session/load_context. Loading a different session does NOT mutate
// the caller's live agent context — the client decides when to call
// session/load_context with the returned messages.
func (s *server) handleSessionLoad(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.SessionGetRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal session/load request: %w", err)
	}
	if req.SessionID == "" {
		return nil, fmt.Errorf("sessionId is required")
	}

	transcriptDir := s.engine.cfg.TranscriptDir
	if transcriptDir == "" {
		transcriptDir = config.DefaultConfig().TranscriptDir
	}

	// Locate the transcript file. ListSessions filters by the caller's project
	// folder, but session/load should resolve any session id regardless of
	// project, so search all project folders.
	path, err := transcript.FindSession(transcriptDir, req.SessionID)
	if err != nil {
		return nil, fmt.Errorf("find session %s: %w", req.SessionID, err)
	}

	msgs, err := transcript.LoadConversation(path)
	if err != nil {
		return nil, fmt.Errorf("load conversation: %w", err)
	}

	out := make([]acp.ContextMessage, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, acp.ContextMessage{
			Role:       m.Role,
			Content:    m.Content,
			ToolName:   m.ToolName,
			ToolInput:  m.ToolInput,
			ToolOutput: m.ToolOutput,
		})
	}
	return &acp.SessionGetResponse{Messages: out}, nil
}
// handleSessionPrompt handles the session/prompt method.
func (s *server) handleSessionPrompt(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.PromptRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal session/prompt request: %w", err)
	}

	// Get session
	sess, err := s.engine.sessionMgr.GetSession(req.SessionID)
	if err != nil {
		return nil, fmt.Errorf("get session: %w", err)
	}

	// Extract text and images from content blocks
	var text string
	var images []agent.ImageContent
	for _, block := range req.Prompt {
		switch block.Type {
		case "text":
			if text != "" {
				text += "\n"
			}
			text += block.Text
		case "image":
			if block.Source != nil && block.Source.Data != "" {
				images = append(images, agent.ImageContent{
					MediaType: block.Source.MediaType,
					Data:      block.Source.Data,
				})
			}
		}
	}

	// Handle slash commands
	if strings.HasPrefix(text, "/") {
		return s.handleSlashCommand(ctx, sess, text)
	}

	// Tool call ID generation and tracking
	toolCallIDs := make(map[string]string) // name+args -> ID for matching calls to results

	// Helper to get or create tool call ID
	getToolCallID := func(name, args string) string {
		key := name + args
		if id, ok := toolCallIDs[key]; ok {
			return id
		}
		id := uuid.New().String()
		toolCallIDs[key] = id
		return id
	}

	// Create callbacks for streaming updates
	callbacks := session.PromptCallbacks{
		OnToolApproval: func(toolName, toolArgs string) (bool, string, error) {
			// Bash authorization runs through the internal/authz pipeline, which
			// encodes the full SEC-4 waterfall in one place: built-in denylist →
			// prefix allowlist → optional LLM risk assessor → interactive ask.
			// The denylist runs BEFORE the allowlist so an irreversible command
			// (rm -rf, dd, mkfs, git push --force, ...) can never be
			// auto-approved just because a prefix matches. Anything the pipeline
			// does not resolve to Allow/Deny falls through to the interactive
			// permission dialog below.
			if toolName == "bash" {
				var args struct {
					Command string `json:"command"`
					Cwd     string `json:"cwd"`
				}
				if err := json.Unmarshal([]byte(toolArgs), &args); err == nil {
					cwd := args.Cwd
					if cwd == "" {
						cwd = sess.CWD
					}
					pipeline := authz.NewPipeline(
						authz.WithAllowedPrefixes(sess.AllowedBashPrefixes),
						authz.WithAssessor(s.bridge.RiskAssessor(sess.ID)),
					)
					decision := pipeline.Check(ctx, args.Command, cwd)
					switch decision.Action {
					case authz.Allow:
						slog.Info("bash auto-approved", "command", args.Command, "stage", decision.Stage, "reason", decision.Reason)
						return true, "", nil
					case authz.Deny:
						reason := "Auto-mode denied this command."
						if decision.Reason != "" {
							reason = "Auto-mode denied: " + decision.Reason
						}
						slog.Info("bash auto-denied", "command", args.Command, "stage", decision.Stage, "reason", decision.Reason)
						// Generate the tool call ID so the denial is tracked
						// like any other tool result.
						id := getToolCallID(toolName, toolArgs)
						s.bridge.SendToolCallUpdate(ctx, sess.ID, acp.ToolCallUpdate{
							ToolCallID: id,
							Title:      toolName,
							Kind:       agent.GetToolKindFromName(toolName),
							Status:     acp.ToolStatusFailed,
							RawInput:   json.RawMessage(toolArgs),
						})
						return false, reason, nil
					default: // authz.Ask: fall through to interactive dialog.
						slog.Info("bash asks user", "command", args.Command, "stage", decision.Stage, "reason", decision.Reason)
					}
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
			delete(toolCallIDs, name+args)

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

	// Process prompt
	_, stopReason, err := sess.Prompt(ctx, text, images, callbacks)
	if err != nil {
		slog.Error("prompt error", "error", err)
		// Surface the underlying engine/LLM error as a JSON-RPC error instead of
		// masking it behind a "refusal" stop reason. Cancellation (stop reason
		// "cancelled") is an expected outcome, not an error, so it is returned as
		// a normal response. Everything else (provider unreachable, HTTP error,
		// decode failure) must reach the caller so a headless client can tell a
		// broken backend apart from a genuine model refusal.
		if stopReason == acp.StopReasonCancelled {
			// Cancellation is user-initiated and expected — no notification.
			return &acp.PromptResponse{StopReason: stopReason}, nil
		}
		s.bridge.NotifyTurnEnd(stopReason, err)
		return nil, fmt.Errorf("prompt failed: %w", err)
	}

	// Signal end of streaming so the client finalizes accumulated chunks.
	s.bridge.SendMessage(ctx, sess.ID)

	// Send context usage info after prompt completes
	if a := sess.Agent(); a != nil {
		info := a.ContextInfo()
		s.bridge.SendContextInfo(ctx, sess.ID, info.EstimatedTokens, info.MaxTokens, a.Model())
	}

	s.bridge.NotifyTurnEnd(stopReason, nil)

	resp := &acp.PromptResponse{
		StopReason: stopReason,
	}

	return resp, nil
}

// handleSessionCancel handles the session/cancel notification.
func (s *server) handleSessionCancel(ctx context.Context, params json.RawMessage) (any, error) {
	var req struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal session/cancel request: %w", err)
	}

	// Get session and cancel
	sess, err := s.engine.sessionMgr.GetSession(req.SessionID)
	if err != nil {
		slog.Warn("cancel: session not found", "sessionId", req.SessionID)
		return nil, nil // Notification, no response needed
	}

	sess.Cancel()
	return nil, nil // Notification, no response needed
}

// handleGetSystemPrompt returns the current system prompt.
func (s *server) handleGetSystemPrompt(ctx context.Context, params json.RawMessage) (any, error) {
	var req struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal request: %w", err)
	}

	sess, err := s.engine.sessionMgr.GetSession(req.SessionID)
	if err != nil {
		return nil, fmt.Errorf("session not found: %w", err)
	}

	a := sess.Agent()
	if a == nil {
		return nil, fmt.Errorf("no agent for session")
	}

	return map[string]string{"prompt": a.SystemPrompt()}, nil
}

// handleSetSystemPrompt updates the system prompt.
func (s *server) handleSetSystemPrompt(ctx context.Context, params json.RawMessage) (any, error) {
	var req struct {
		SessionID string `json:"sessionId"`
		Prompt    string `json:"prompt"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal request: %w", err)
	}

	sess, err := s.engine.sessionMgr.GetSession(req.SessionID)
	if err != nil {
		return nil, fmt.Errorf("session not found: %w", err)
	}

	a := sess.Agent()
	if a == nil {
		return nil, fmt.Errorf("no agent for session")
	}

	a.SetSystemPrompt(req.Prompt)
	return map[string]bool{"success": true}, nil
}
