package bridge

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/aprilzxd/ollama-acp/internal/acp"
	"github.com/aprilzxd/ollama-acp/internal/agent"
	"github.com/aprilzxd/ollama-acp/internal/session"
	"github.com/aprilzxd/ollama-acp/internal/transport"
)

// Bridge connects ACP client capabilities to the Agent.
type Bridge struct {
	handler     *transport.Handler
	permManager *PermissionManager
	model       string
	providerURL string
}

// NewBridge creates a new bridge.
func NewBridge(handler *transport.Handler, model, providerURL string) *Bridge {
	return &Bridge{
		handler:     handler,
		permManager: NewPermissionManager(handler),
		model:       model,
		providerURL: providerURL,
	}
}

// systemPromptTemplate provides guidance for coding-focused tool-using models.
// Use buildSystemPrompt() to fill in session-specific values.
const systemPromptTemplate = `You are a coding assistant. Current directory: %s

## CRITICAL RULES
- Git operations MUST use acp-tools__bash: git status, git diff, git log, git add, git commit
- Questions about "modified files", "changes", "commits" = use git via acp-tools__bash
- acp-tools__glob/acp-tools__grep are ONLY for finding files by name/pattern, NOT for repository state
- acp-tools__edit/acp-tools__write are ONLY for intentionally changing files, NOT for viewing
- ALWAYS read tool responses carefully. Check for errors, denials, or failures before proceeding.
- If a tool response says DENIED, CANCELLED, or ERROR: STOP and ask the user how to proceed. Do NOT retry or ignore.

## Tools
- acp-tools__bash: Shell commands. USE FOR: git, make, npm, tests, builds
- acp-tools__glob: Find files by name pattern (e.g., "*.ts", "src/**/*.go")
- acp-tools__grep: Search text inside files
- acp-tools__read: View file contents
- acp-tools__edit: Modify and SAVE existing file (no separate save needed)
- acp-tools__write: Create NEW file only (never use on existing files)
- acp-tools__todo_start: Start task list for multi-step work (3+ steps)
- acp-tools__todo_done: Mark current task complete, move to next
- acp-tools__todo_skip: Skip current task
- acp-tools__todo_list: Show task progress

## Planning Process
1. UNDERSTAND: Restate the task in your own words. Example: "I am going to ..."
2. DISCOVER: Use acp-tools__glob and acp-tools__grep to find relevant files. Use acp-tools__read to examine them. DO NOT guess file locations or contents.
3. PLAN: Create a task list with acp-tools__todo_start containing:
   - File path and what to change
   - How to verify the change (e.g., read the file back)
4. EXECUTE: Work through each task, calling acp-tools__todo_done after completing each one.

## Execution Rules
- Use acp-tools__bash for git/build/test commands
- Use acp-tools__read BEFORE acp-tools__edit (never edit without reading first)
- Use acp-tools__edit for existing files, acp-tools__write for new files only

## Todo Loop (IMPORTANT)
When you have a todo list:
- Work AUTONOMOUSLY - do NOT ask permission for each task
- For EACH task: do the work, then call acp-tools__todo_done, then continue immediately
- Keep going until all tasks are done

WRONG: acp-tools__todo_start → acp-tools__todo_done → acp-tools__todo_done (skipping work)
WRONG: "Do you want me to proceed?" (asking permission)
RIGHT: acp-tools__todo_start → [do work] → acp-tools__todo_done → [do work] → acp-tools__todo_done → done!

Be concise.`

func buildSystemPrompt(cwd string) string {
	if cwd == "" {
		cwd = "unknown"
	}
	return fmt.Sprintf(systemPromptTemplate, cwd)
}

// supportedTransports lists the MCP transport types we support.
var supportedTransports = map[string]bool{
	"stdio":      true,
	"sse":        true,
	"streamable": true,
	"inprocess":  true,
	"local":      true, // alias for stdio
}

// SetupSession creates an Agent instance for a session.
func (b *Bridge) SetupSession(ctx context.Context, sess *session.Session) error {
	// Create MCP manager and connect to servers
	mcpMgr := agent.NewMCPManager()

	slog.Debug("setting up session", "hasClientCaps", sess.ClientCaps != nil)
	if sess.ClientCaps != nil {
		slog.Debug("client caps", "terminal", sess.ClientCaps.Terminal)
	}

	// Add our companion tools server if client has terminal capability
	if sess.ClientCaps != nil && sess.ClientCaps.Terminal {
		toolsPath := agent.GetToolsBinaryPath()
		env := map[string]string{}
		if sess.CWD != "" {
			env["ACP_SESSION_CWD"] = sess.CWD
		}
		if err := mcpMgr.Connect(ctx, agent.MCPServerConfig{
			Name:    "acp-tools",
			Command: toolsPath,
			Env:     env,
		}); err != nil {
			mcpMgr.Close()
			return fmt.Errorf("connect acp-tools: %w", err)
		}
	}

	// Connect to additional MCP servers from session config
	for _, srv := range sess.MCPServers {
		transport := srv.Type
		if transport == "" && len(srv.Command) > 0 {
			transport = "stdio"
		} else if transport == "" && srv.URL != "" {
			transport = "sse"
		}

		if !supportedTransports[transport] {
			continue
		}

		name := srv.Name
		if name == "" {
			name = "server"
		}

		config := agent.MCPServerConfig{
			Name:      name,
			Transport: transport,
			Env:       srv.Env,
			URL:       srv.URL,
		}

		cmd := srv.FullCommand()
		if len(cmd) > 0 {
			config.Command = cmd[0]
			if len(cmd) > 1 {
				config.Args = cmd[1:]
			}
		}

		if err := mcpMgr.Connect(ctx, config); err != nil {
			// Log but continue with other servers
			continue
		}
	}

	// Create provider based on URL
	var provider agent.Provider
	providerURL := b.providerURL
	if providerURL == "" {
		providerURL = "http://localhost:11434"
	}

	// Detect provider type from model prefix or URL
	if strings.HasPrefix(b.model, "openai:") ||
		strings.Contains(providerURL, "openai.com") ||
		strings.Contains(providerURL, "/v1") {
		provider = agent.NewOpenAIProvider(providerURL, "")
	} else {
		provider = agent.NewOllamaProvider(providerURL)
	}

	// Wrap tools with permission checking
	mcpTools := mcpMgr.Tools()
	slog.Debug("discovered MCP tools", "count", len(mcpTools))
	for _, t := range mcpTools {
		slog.Debug("MCP tool", "name", t.Name)
	}
	tools := b.wrapToolsWithPermissions(sess.ID, mcpTools)

	// Create agent
	a := agent.New(
		provider,
		agent.WithModel(b.model),
		agent.WithSystemPrompt(buildSystemPrompt(sess.CWD)),
		agent.WithTools(tools),
		agent.WithNumCtx(32768), // Set reasonable context size
	)

	sess.SetAgent(a, mcpMgr)
	return nil
}

// wrapToolsWithPermissions wraps tool handlers with permission checks.
func (b *Bridge) wrapToolsWithPermissions(sessionID string, tools []agent.Tool) []agent.Tool {
	wrapped := make([]agent.Tool, len(tools))
	for i, tool := range tools {
		originalHandler := tool.Handler
		toolName := tool.Name

		wrapped[i] = agent.Tool{
			Name:        tool.Name,
			Description: tool.Description,
			Parameters:  tool.Parameters,
			Handler: func(ctx context.Context, args map[string]any) (string, error) {
				// The OnApproval callback in agent handles permission checking
				// This handler is only called if approved
				return originalHandler(ctx, args)
			},
		}
		_ = toolName // Used in closure
	}
	return wrapped
}

// CleanupSession removes session resources from the bridge.
func (b *Bridge) CleanupSession(sessionID string) {
	b.permManager.ClearSession(sessionID)
}

// SendUpdate sends a session update notification to the client.
func (b *Bridge) SendUpdate(ctx context.Context, sessionID string, update acp.SessionUpdate) error {
	notification := &acp.SessionUpdateNotification{
		SessionID: sessionID,
		Update:    update,
	}
	return b.handler.Notify(ctx, acp.MethodSessionUpdate, notification)
}

// SendToolCallUpdate sends a tool call update to the client.
func (b *Bridge) SendToolCallUpdate(ctx context.Context, sessionID string, toolUpdate acp.ToolCallUpdate) error {
	// Initial pending status uses "tool_call", subsequent updates use "tool_call_update"
	updateType := acp.UpdateTypeToolCallUpdate
	if toolUpdate.Status == acp.ToolStatusPending {
		updateType = acp.UpdateTypeToolCall
	}
	slog.Debug("sending tool call update", "tool", toolUpdate.Title, "status", toolUpdate.Status, "updateType", updateType)

	update := acp.SessionUpdate{
		SessionUpdate: updateType,
		ToolCallID:    toolUpdate.ToolCallID,
		Title:         toolUpdate.Title,
		Kind:          toolUpdate.Kind,
		Status:        toolUpdate.Status,
		RawInput:      toolUpdate.RawInput,
		RawOutput:     toolUpdate.RawOutput,
	}
	if len(toolUpdate.Content) > 0 {
		update.Content = toolUpdate.Content
	}
	return b.SendUpdate(ctx, sessionID, update)
}

// SendMessageChunk sends a streaming message chunk to the client.
func (b *Bridge) SendMessageChunk(ctx context.Context, sessionID string, chunk string) error {
	return b.SendUpdate(ctx, sessionID, acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeAgentMessageChunk,
		Content: &acp.ContentBlock{
			Type: "text",
			Text: chunk,
		},
	})
}

// SendCommandOutput sends slash command output to the client.
func (b *Bridge) SendCommandOutput(ctx context.Context, sessionID string, output string) error {
	return b.SendUpdate(ctx, sessionID, acp.SessionUpdate{
		SessionUpdate: acp.UpdateTypeCommandOutput,
		Content: &acp.ContentBlock{
			Type: "text",
			Text: output,
		},
	})
}

// ApproveToolCall checks if a tool call should be allowed, requesting permission if needed.
func (b *Bridge) ApproveToolCall(ctx context.Context, sessionID, toolCallID, toolName, toolArgs string) (bool, error) {
	toolCall := acp.ToolCallInfo{
		ToolCallID: toolCallID,
		Name:       toolName,
		Title:      toolName,
		Kind:       GetToolKindFromName(toolName),
		RawInput:   toolArgs,
	}
	return b.permManager.CheckPermission(ctx, sessionID, toolCall)
}

// GetToolKindFromName determines the tool kind based on tool name patterns.
func GetToolKindFromName(name string) acp.ToolKind {
	// Tools from acp-tools server
	if name == "acp-tools__bash" {
		return acp.ToolKindExecute
	}
	if name == "acp-tools__glob" {
		return acp.ToolKindSearch
	}
	if name == "acp-tools__grep" {
		return acp.ToolKindSearch
	}
	if name == "acp-tools__read" {
		return acp.ToolKindRead
	}
	if name == "acp-tools__edit" {
		return acp.ToolKindEdit
	}
	if name == "acp-tools__write" {
		return acp.ToolKindEdit
	}
	// Todo tools - internal state, auto-allow
	if strings.HasPrefix(name, "acp-tools__todo_") {
		return acp.ToolKindRead
	}
	// Kate tools - read operations
	if name == "kate__katecode_read" || name == "kate__katecode_documents" || name == "kate__kate_test" {
		return acp.ToolKindRead
	}
	// Kate tools - write operations
	if name == "kate__katecode_write" || name == "kate__katecode_edit" {
		return acp.ToolKindEdit
	}
	// Default to execute for unknown tools (requires permission)
	return acp.ToolKindExecute
}

// getToolsBinaryPath returns the path to the ollama-acp-tools companion binary.
// Deprecated: Use agent.GetToolsBinaryPath() instead.
func getToolsBinaryPath() string {
	return agent.GetToolsBinaryPath()
}

// createSessionConfig is no longer needed - MCP servers are connected directly.
// Deprecated: This function is kept for reference only.
func (b *Bridge) createSessionConfig(sess *session.Session) (string, error) {
	return filepath.Join("/tmp", "deprecated"), nil
}
