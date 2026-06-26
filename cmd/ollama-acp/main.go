// ollama-acp exposes Ollama via the Agent Client Protocol (ACP).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/bridge"
	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/permcheck"
	"github.com/undefinedopcode/ollama-acp/internal/rag"
	"github.com/undefinedopcode/ollama-acp/internal/session"
	"github.com/undefinedopcode/ollama-acp/internal/transcript"
	"github.com/undefinedopcode/ollama-acp/internal/transport"
)

const (
	agentName    = "ollama-acp"
	agentVersion = "0.1.1"
)

func main() {
	// Set up debug logging to file
	logFile, err := os.OpenFile("/tmp/ollama-acp-debug.log", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err == nil {
		slog.SetDefault(slog.New(slog.NewTextHandler(logFile, &slog.HandlerOptions{Level: slog.LevelDebug})))
		defer logFile.Close()
		slog.Info("ollama-acp starting")
	}

	// Parse flags
	configPath := flag.String("config", config.DefaultConfigPath(), "Configuration file path")
	model := flag.String("model", "", "Model override (e.g., ollama:llama3.1 or openai:model-name)")
	providerURL := flag.String("provider-url", "", "Provider API URL (for OpenAI-compatible endpoints like LM Studio)")
	apiKey := flag.String("api-key", "", "API key for authenticated providers (Mistral, OpenAI)")
	contextSize := flag.Int("context-size", 0, "Context window size in tokens (0 = auto-detect)")
	flag.Parse()

	// Load .env file for API keys and other environment variables
	if err := config.LoadEnvFile("~/.ollama-acp/.env"); err != nil {
		slog.Warn("failed to load .env file", "error", err)
	}

	// Load configuration
	cfg, err := config.Load(*configPath)
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	// Apply overrides
	if *model != "" {
		cfg.Model = *model
		// Re-resolve API key if model was overridden and no explicit API key was provided
		if *apiKey == "" && cfg.APIKey == "" {
			cfg.APIKey = config.ResolveAPIKey(cfg.Model, "")
		}
	}
	if *providerURL != "" {
		cfg.ProviderURL = *providerURL
	}
	if *apiKey != "" {
		cfg.APIKey = *apiKey
	}
	if *contextSize > 0 {
		cfg.ContextSize = *contextSize
	}

	// Create transcript logger
	logger, err := transcript.NewLogger(cfg.TranscriptDir)
	if err != nil {
		slog.Error("failed to create transcript logger", "error", err)
		os.Exit(1)
	}
	defer logger.Close()

	// Create transport
	trans := transport.NewStdioTransport(os.Stdin, os.Stdout)

	// Create handler
	handler := transport.NewHandler(trans, logger)

	// Create session manager
	sessionMgr := session.NewManager()
	defer sessionMgr.CloseAll()

	// Create bridge
	brg := bridge.NewBridge(handler, bridge.BridgeConfig{
		Model:             cfg.Model,
		ProviderURL:       cfg.ProviderURL,
		APIKey:            cfg.APIKey,
		ContextSize:       cfg.ContextSize,
		ModelContextSizes: cfg.ModelContextSizes,
	})

	// Configure RAG if enabled
	if cfg.RAG != nil {
		ragCfg := &rag.Config{
			Enabled:        cfg.RAG.Enabled,
			EmbeddingModel: cfg.RAG.EmbeddingModel,
			EmbeddingURL:   cfg.RAG.EmbeddingURL,
			MaxFragments:   cfg.RAG.MaxFragments,
			MinSimilarity:  cfg.RAG.MinSimilarity,
			ChunkSize:      cfg.RAG.ChunkSize,
		}
		brg.SetRAGConfig(ragCfg)
	}

	// Create server and register handlers
	srv := &Server{
		handler:    handler,
		sessionMgr: sessionMgr,
		bridge:     brg,
		logger:     logger,
	}
	srv.registerHandlers()

	// Setup context with cancellation
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Handle shutdown signals
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		slog.Info("shutting down")
		cancel()
	}()

	// Run the handler loop
	if err := handler.Run(ctx); err != nil && ctx.Err() == nil {
		slog.Error("handler error", "error", err)
		os.Exit(1)
	}
}

// Server handles ACP protocol methods.
type Server struct {
	handler    *transport.Handler
	sessionMgr *session.Manager
	bridge     *bridge.Bridge
	logger     *transcript.Logger
}

// registerHandlers registers all ACP method handlers.
func (s *Server) registerHandlers() {
	s.handler.Register(acp.MethodInitialize, s.handleInitialize)
	s.handler.Register(acp.MethodSessionNew, s.handleSessionNew)
	s.handler.Register(acp.MethodSessionLoadContext, s.handleSessionLoadContext)
	s.handler.Register(acp.MethodSessionPrompt, s.handleSessionPrompt)
	s.handler.Register(acp.MethodSessionCancel, s.handleSessionCancel)
	s.handler.Register(acp.MethodSessionGetPrompt, s.handleGetSystemPrompt)
	s.handler.Register(acp.MethodSessionSetPrompt, s.handleSetSystemPrompt)
	s.handler.Register(acp.MethodSessionListPermissions, s.handleListPermissions)
	s.handler.Register(acp.MethodSessionClearPermissions, s.handleClearPermissions)
}

// handleListPermissions returns the cached permission rules for a session.
func (s *Server) handleListPermissions(ctx context.Context, params json.RawMessage) (any, error) {
	var req struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal session/list_permissions request: %w", err)
	}
	return &acp.ListPermissionsResponse{Rules: s.bridge.ListPermissions(req.SessionID)}, nil
}

// handleClearPermissions clears the cached permission rules for a session.
func (s *Server) handleClearPermissions(ctx context.Context, params json.RawMessage) (any, error) {
	var req struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal session/clear_permissions request: %w", err)
	}
	return &acp.ClearPermissionsResponse{Cleared: s.bridge.ClearPermissions(req.SessionID)}, nil
}

// handleInitialize handles the initialize method.
func (s *Server) handleInitialize(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.InitializeRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal initialize request: %w", err)
	}

	// Store client capabilities
	s.sessionMgr.SetClientCapabilities(req.ClientCapabilities)

	// Build response
	resp := &acp.InitializeResponse{
		ProtocolVersion: acp.ProtocolVersion,
		AgentCapabilities: &acp.AgentCapabilities{
			MCPCapabilities: &acp.MCPCapabilities{
				MCPServers: true,
			},
			PromptCapabilities: &acp.PromptCapabilities{
				Text: true,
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
			},
		},
		AgentInfo: &acp.Implementation{
			Name:    agentName,
			Version: agentVersion,
		},
		AuthMethods: []acp.AuthMethod{}, // No auth required
	}

	return resp, nil
}

// handleSessionNew handles the session/new method.
func (s *Server) handleSessionNew(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.NewSessionRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal session/new request: %w", err)
	}

	// Create session
	sess, err := s.sessionMgr.NewSession(&req)
	if err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}

	// Start transcript logging for this session
	if err := s.logger.StartSession(sess.ID, sess.CWD); err != nil {
		slog.Warn("failed to start transcript", "error", err)
	}

	// Setup MCPHost for this session (forward client RAG config if provided)
	if err := s.bridge.SetupSession(ctx, sess, req.RAG); err != nil {
		s.sessionMgr.CloseSession(sess.ID)
		return nil, fmt.Errorf("setup session: %w", err)
	}

	resp := &acp.NewSessionResponse{
		SessionID: sess.ID,
	}

	return resp, nil
}

// handleSessionLoadContext handles the session/load_context method.
// This loads conversation history into the agent's context.
func (s *Server) handleSessionLoadContext(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.SessionLoadRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal session/load request: %w", err)
	}

	// Get session
	sess, err := s.sessionMgr.GetSession(req.SessionID)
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
					Content:    tmsg.ToolOutput,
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
				Content:    msg.ToolOutput,
			})
		}
	}

	// Restore the history
	a.RestoreHistory(agentMessages)

	slog.Debug("session context restored", "session", req.SessionID, "messages", len(agentMessages))

	return map[string]any{"success": true, "messagesLoaded": len(agentMessages)}, nil
}

// handleSessionPrompt handles the session/prompt method.
func (s *Server) handleSessionPrompt(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.PromptRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal session/prompt request: %w", err)
	}

	// Get session
	sess, err := s.sessionMgr.GetSession(req.SessionID)
	if err != nil {
		return nil, fmt.Errorf("get session: %w", err)
	}

	// Extract text from content blocks
	var text string
	for _, block := range req.Prompt {
		if block.Type == "text" {
			if text != "" {
				text += "\n"
			}
			text += block.Text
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
		OnToolApproval: func(toolName, toolArgs string) (bool, error) {
			// Server-side auto-approval for allowed bash commands. Uses
			// conservative matching (no shell metacharacters, token-boundary
			// prefixes) so an allowlist entry can't be widened by command
			// chaining — see permcheck.
			if toolName == "bash" && len(sess.AllowedBashPrefixes) > 0 {
				var args struct {
					Command string `json:"command"`
				}
				if err := json.Unmarshal([]byte(toolArgs), &args); err == nil {
					if permcheck.IsCommandAllowed(args.Command, sess.AllowedBashPrefixes) {
						return true, nil
					}
				}
			}

			// Generate ID here first (approval happens before OnToolCall)
			id := getToolCallID(toolName, toolArgs)
			// Send pending status before requesting permission
			s.bridge.SendToolCallUpdate(ctx, sess.ID, acp.ToolCallUpdate{
				ToolCallID: id,
				Title:      toolName,
				Kind:       bridge.GetToolKindFromName(toolName),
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
				Kind:       bridge.GetToolKindFromName(name),
				Status:     acp.ToolStatusInProgress,
				RawInput:   json.RawMessage(args),
			})
		},
		OnToolResult: func(name, args, result string, isError bool) {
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
				// Wrap result in MCP-like format so extractMCPText can find it
				wrapped := map[string]string{"text": text}
				rawOutput, _ = json.Marshal(wrapped)
			}

			s.bridge.SendToolCallUpdate(ctx, sess.ID, acp.ToolCallUpdate{
				ToolCallID: id,
				Title:      name,
				Kind:       bridge.GetToolKindFromName(name),
				Status:     status,
				RawInput:   json.RawMessage(args),
				RawOutput:  rawOutput,
				Content:    content,
			})
		},
		OnChunk: func(chunk string) {
			s.bridge.SendMessageChunk(ctx, sess.ID, chunk)
		},
		OnCompacted: func(summary string, tokensBefore, tokensAfter int) {
			// Refresh TUI status bar token count
			if a := sess.Agent(); a != nil {
				info := a.ContextInfo()
				s.bridge.SendContextInfo(ctx, sess.ID, info.EstimatedTokens, info.MaxTokens)
			}
			// Notify user
			s.bridge.SendCommandOutput(ctx, sess.ID,
				fmt.Sprintf("[Auto-compact] Conversation history summarized to save context space. (%d → %d tokens)",
					tokensBefore, tokensAfter))
		},
	}

	// Process prompt
	_, stopReason, err := sess.Prompt(ctx, text, callbacks)
	if err != nil {
		slog.Error("prompt error", "error", err)
		// Still return a response with the stop reason
	}

	// Send context usage info after prompt completes
	if a := sess.Agent(); a != nil {
		info := a.ContextInfo()
		s.bridge.SendContextInfo(ctx, sess.ID, info.EstimatedTokens, info.MaxTokens)
	}

	resp := &acp.PromptResponse{
		StopReason: stopReason,
	}

	return resp, nil
}

// handleSessionCancel handles the session/cancel notification.
func (s *Server) handleSessionCancel(ctx context.Context, params json.RawMessage) (any, error) {
	var req struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal session/cancel request: %w", err)
	}

	// Get session and cancel
	sess, err := s.sessionMgr.GetSession(req.SessionID)
	if err != nil {
		slog.Warn("cancel: session not found", "sessionId", req.SessionID)
		return nil, nil // Notification, no response needed
	}

	sess.Cancel()
	return nil, nil // Notification, no response needed
}

// handleGetSystemPrompt returns the current system prompt.
func (s *Server) handleGetSystemPrompt(ctx context.Context, params json.RawMessage) (any, error) {
	var req struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal request: %w", err)
	}

	sess, err := s.sessionMgr.GetSession(req.SessionID)
	if err != nil {
		return nil, fmt.Errorf("session not found: %w", err)
	}

	agent := sess.Agent()
	if agent == nil {
		return nil, fmt.Errorf("no agent for session")
	}

	return map[string]string{"prompt": agent.SystemPrompt()}, nil
}

// handleSetSystemPrompt updates the system prompt.
func (s *Server) handleSetSystemPrompt(ctx context.Context, params json.RawMessage) (any, error) {
	var req struct {
		SessionID string `json:"sessionId"`
		Prompt    string `json:"prompt"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("unmarshal request: %w", err)
	}

	sess, err := s.sessionMgr.GetSession(req.SessionID)
	if err != nil {
		return nil, fmt.Errorf("session not found: %w", err)
	}

	agent := sess.Agent()
	if agent == nil {
		return nil, fmt.Errorf("no agent for session")
	}

	agent.SetSystemPrompt(req.Prompt)
	return map[string]bool{"success": true}, nil
}

// handleSlashCommand handles slash commands like /clear, /context.
func (s *Server) handleSlashCommand(ctx context.Context, sess *session.Session, text string) (any, error) {
	// Parse command and args
	parts := strings.Fields(text)
	if len(parts) == 0 {
		return &acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	}

	cmd := strings.TrimPrefix(parts[0], "/")
	args := parts[1:] // command arguments

	var result string

	switch cmd {
	case "help":
		// List available commands
		result = "Available commands:\n"
		result += "  /help           - List available commands\n"
		result += "  /time           - Display current time\n"
		result += "  /clear          - Clear conversation history\n"
		result += "  /compact        - Compress context by summarizing old messages\n"
		result += "  /context        - Show token usage and context info\n"
		result += "  /cache          - Show prompt caching statistics (Anthropic only)\n"
		result += "  /model [name]   - Show or switch model (preserves context)\n"
		result += "  /models         - List available models from provider\n"
		result += "  /rag            - Show RAG status\n"
		result += "  /rag reload     - Reload knowledge from LLAMINGTON.md\n"
		result += "  /rag search <q> - Debug: search for matching fragments"

	case "clear":
		// Clear the agent's message history
		if agent := sess.Agent(); agent != nil {
			agent.ClearMessages()
			result = "Conversation history cleared."
		} else {
			result = "No active session to clear."
		}

	case "compact":
		// Compress context using LLM-powered summarization
		if a := sess.Agent(); a != nil {
			before := a.ContextInfo()
			summary, err := a.CompactHistoryWithContext(ctx)
			after := a.ContextInfo()
			if err != nil {
				result = fmt.Sprintf("Compaction failed: %v", err)
			} else if summary != "" {
				result = fmt.Sprintf("Context compacted (LLM-powered).\nBefore: %d messages, ~%d tokens\nAfter: %d messages, ~%d tokens",
					before.MessageCount, before.EstimatedTokens,
					after.MessageCount, after.EstimatedTokens)
				// Send updated context info
				s.bridge.SendContextInfo(ctx, sess.ID, after.EstimatedTokens, after.MaxTokens)
			} else {
				result = "Nothing to compact (conversation too short)."
			}
		} else {
			result = "No active session."
		}

	case "context":
		// Show context/token usage info
		if agent := sess.Agent(); agent != nil {
			messages := agent.Messages()
			info := agent.ContextInfo()
			result = fmt.Sprintf("Messages: %d\nEstimated tokens: %d\nMax context: %d\nUsage: %.1f%%",
				len(messages),
				info.EstimatedTokens,
				info.MaxTokens,
				float64(info.EstimatedTokens)/float64(info.MaxTokens)*100,
			)
		} else {
			result = "No active session."
		}

	case "cache":
		// Show cache performance statistics (Anthropic only)
		if agent := sess.Agent(); agent != nil {
			stats := agent.CacheStats()
			if !stats.ProviderSupported {
				result = fmt.Sprintf("Unavailable for '%s' (Anthropic only)", agent.Model())
			} else if stats.TotalRequests == 0 {
				result = "No cache statistics yet (no requests made)"
			} else {
				// Calculate metrics
				totalCacheTokens := stats.CacheWriteTokens + stats.CacheReadTokens
				var hitRate float64
				if totalCacheTokens > 0 {
					hitRate = float64(stats.CacheReadTokens) / float64(totalCacheTokens) * 100
				}

				result = fmt.Sprintf("Prompt Cache Statistics:\n"+
					"Total requests: %d\n"+
					"Cache write tokens: %d (cache misses)\n"+
					"Cache read tokens: %d (cache hits)\n"+
					"Cache hit rate: %.1f%%\n\n"+
					"Last request:\n"+
					"  Write: %d tokens\n"+
					"  Read: %d tokens",
					stats.TotalRequests,
					stats.CacheWriteTokens,
					stats.CacheReadTokens,
					hitRate,
					stats.LastCacheWriteTokens,
					stats.LastCacheReadTokens,
				)
			}
		} else {
			result = "No active session."
		}

	case "model":
		// Show or switch model
		if agent := sess.Agent(); agent != nil {
			if len(args) == 0 {
				// Show current model
				result = fmt.Sprintf("Current model: %s", agent.Model())
			} else {
				// Switch model
				newModel := args[0]
				oldModel := agent.Model()

				// Unload old model to free VRAM
				if err := unloadOllamaModel(oldModel); err != nil {
					slog.Warn("failed to unload old model", "model", oldModel, "error", err)
				}

				agent.SetModel(newModel)
				result = fmt.Sprintf("Switched from %s to %s (context preserved, old model unloaded)", oldModel, newModel)
			}
		} else {
			result = "No active session."
		}

	case "models":
		// List available models from current provider
		models, err := s.bridge.ListModels()
		if err != nil {
			result = fmt.Sprintf("Error listing models: %v", err)
		} else if len(models) == 0 {
			result = "No models found."
		} else {
			result = "Available models:\n"
			for _, m := range models {
				result += fmt.Sprintf("  %s\n", m)
			}
			result = strings.TrimSuffix(result, "\n")
		}

	case "time":
		// Show current time
		result = fmt.Sprintf("Current time: %s", time.Now().Format(time.RFC3339))

	case "rag":
		// RAG management commands
		ragMgr := s.bridge.RAGManager(sess.ID)

		if len(args) == 0 {
			// Show status
			if ragMgr == nil {
				result = "RAG: not configured for this session"
			} else {
				result = ragMgr.Status().FormatStatus()
			}
		} else {
			switch args[0] {
			case "reload":
				if ragMgr == nil {
					result = "RAG: not configured for this session"
				} else {
					if err := ragMgr.Reload(ctx, sess.CWD); err != nil {
						result = fmt.Sprintf("RAG reload failed: %v", err)
					} else {
						status := ragMgr.Status()
						result = fmt.Sprintf("RAG reloaded: %d fragments", status.FragmentCount)
					}
				}
			case "search":
				if ragMgr == nil {
					result = "RAG: not configured for this session"
				} else if len(args) < 2 {
					result = "Usage: /rag search <query>"
				} else {
					query := strings.Join(args[1:], " ")
					results := ragMgr.Search(ctx, query, 5)
					if len(results) == 0 {
						result = "No matching fragments found."
					} else {
						var sb strings.Builder
						sb.WriteString(fmt.Sprintf("Top %d results for \"%s\":\n\n", len(results), query))
						for i, r := range results {
							// Show boosted score with indicator if boosted
							scoreStr := fmt.Sprintf("%.2f", r.BoostedScore)
							if r.Boosted {
								scoreStr += "*" // asterisk indicates project boost applied
							}
							sb.WriteString(fmt.Sprintf("%d. [%s] %s\n", i+1, scoreStr, r.Section))
							sb.WriteString(fmt.Sprintf("   Source: %s\n", r.Source))
							// Truncate content for display
							content := r.Content
							if len(content) > 100 {
								content = content[:100] + "..."
							}
							sb.WriteString(fmt.Sprintf("   %s\n\n", content))
						}
						result = sb.String()
					}
				}
			default:
				result = "Unknown rag subcommand. Use: /rag, /rag reload, /rag search <query>"
			}
		}

	default:
		result = fmt.Sprintf("Unknown command: /%s\nType /help for available commands.", cmd)
	}

	// Send result as command output (renders differently than assistant messages)
	s.bridge.SendCommandOutput(ctx, sess.ID, result)

	return &acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}

// unloadOllamaModel unloads a model from memory to free VRAM.
func unloadOllamaModel(model string) error {
	// Strip "ollama:" prefix if present
	model = strings.TrimPrefix(model, "ollama:")

	reqBody := map[string]any{
		"model":      model,
		"keep_alive": 0, // Unload immediately
	}
	body, _ := json.Marshal(reqBody)

	resp, err := http.Post("http://localhost:11434/api/generate", "application/json", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// Drain response body (Ollama streams even empty responses)
	io.Copy(io.Discard, resp.Body)
	return nil
}

// listOllamaModels queries the Ollama API for available models.
func listOllamaModels() ([]string, error) {
	resp, err := http.Get("http://localhost:11434/api/tags")
	if err != nil {
		return nil, fmt.Errorf("connect to Ollama: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("Ollama returned %d: %s", resp.StatusCode, string(body))
	}

	var result struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	var names []string
	for _, m := range result.Models {
		names = append(names, m.Name)
	}
	return names, nil
}
