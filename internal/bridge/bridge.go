package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/aprilzxd/ollama-acp/internal/acp"
	"github.com/aprilzxd/ollama-acp/internal/session"
	"github.com/aprilzxd/ollama-acp/internal/transport"
	"github.com/mark3labs/mcphost/sdk"
	"github.com/spf13/viper"
)

// Bridge connects ACP client capabilities to MCPHost.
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
- Git operations MUST use bash: git status, git diff, git log, git add, git commit
- Questions about "modified files", "changes", "commits" = use git via bash
- glob/grep are ONLY for finding files by name/pattern, NOT for repository state
- edit/write are ONLY for intentionally changing files, NOT for viewing

## Tools
- bash: Shell commands. USE FOR: git, make, npm, tests, builds
- glob: Find files by name pattern (e.g., "*.ts", "src/**/*.go")
- grep: Search text inside files
- read: View file contents
- edit: Modify existing file (requires reading first)
- write: Create new file

## Workflow
1. Use bash for git/build/test commands
2. Use glob/grep to find files
3. Use read before edit
4. Use edit for changes, write for new files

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

// SetupSession creates an MCPHost instance for a session.
func (b *Bridge) SetupSession(ctx context.Context, sess *session.Session) error {
	// Create client MCP server for this session
	clientServer := NewClientMCPServer(
		b.handler,
		sess.ID,
		sess.ClientCaps,
		b.permManager,
	)

	// Create a temporary config file with supported MCP servers
	configFile, err := b.createSessionConfig(sess)
	if err != nil {
		return fmt.Errorf("create session config: %w", err)
	}

	// Set provider URL if configured (for OpenAI-compatible endpoints like LM Studio)
	if b.providerURL != "" {
		viper.Set("provider-url", b.providerURL)
		// LM Studio and similar local servers don't need an API key,
		// but MCPHost requires one for OpenAI provider - use dummy if not set
		if viper.GetString("provider-api-key") == "" {
			viper.Set("provider-api-key", "not-needed")
		}
	}

	opts := &sdk.Options{
		Model:        b.model,
		ConfigFile:   configFile,
		Streaming:    true,
		SystemPrompt: buildSystemPrompt(sess.CWD),
	}

	host, err := sdk.New(ctx, opts)
	if err != nil {
		// Clean up config file on error
		os.Remove(configFile)
		return fmt.Errorf("create MCPHost: %w", err)
	}

	sess.SetHost(host)

	// Store client server reference for tool calls
	// Note: We need to intercept tool calls from MCPHost and route
	// client capability tools through our ClientMCPServer.
	// This will be handled in the prompt flow.
	_ = clientServer

	return nil
}

// getToolsBinaryPath returns the path to the ollama-acp-tools companion binary.
// It looks for it in the same directory as the main binary.
func getToolsBinaryPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "ollama-acp-tools" // fallback to PATH
	}
	dir := filepath.Dir(exe)
	toolsPath := filepath.Join(dir, "ollama-acp-tools")
	if _, err := os.Stat(toolsPath); err == nil {
		return toolsPath
	}
	return "ollama-acp-tools" // fallback to PATH
}

// createSessionConfig creates a temporary MCPHost config file for the session,
// filtering out MCP servers with unsupported transport types.
func (b *Bridge) createSessionConfig(sess *session.Session) (string, error) {
	// Build config with only supported servers
	servers := make(map[string]any)

	// Add our companion tools server if client has terminal capability
	if sess.ClientCaps != nil && sess.ClientCaps.Terminal {
		toolsPath := getToolsBinaryPath()
		serverConfig := map[string]any{
			"transport": "stdio",
			"command":   toolsPath,
		}
		// Pass session CWD so tools know the working directory
		if sess.CWD != "" {
			serverConfig["env"] = map[string]string{
				"ACP_SESSION_CWD": sess.CWD,
			}
		}
		servers["acp-tools"] = serverConfig
	}
	for _, srv := range sess.MCPServers {
		// Determine transport type
		transport := srv.Type
		if transport == "" && len(srv.Command) > 0 {
			transport = "stdio"
		} else if transport == "" && srv.URL != "" {
			transport = "sse"
		}

		// Skip unsupported transports
		if !supportedTransports[transport] {
			continue
		}

		name := srv.Name
		if name == "" {
			name = "server"
		}

		// Convert to MCPHost config format
		serverConfig := map[string]any{}
		if transport != "" {
			serverConfig["transport"] = transport
		}
		if len(srv.Command) > 0 {
			cmd := srv.FullCommand()
			if len(cmd) > 0 {
				serverConfig["command"] = cmd[0]
				if len(cmd) > 1 {
					serverConfig["args"] = cmd[1:]
				}
			}
		}
		if srv.URL != "" {
			serverConfig["url"] = srv.URL
		}
		if len(srv.Env) > 0 {
			serverConfig["env"] = srv.Env
		}

		servers[name] = serverConfig
	}

	config := map[string]any{
		"mcpServers": servers,
	}

	// Write to temp file
	configDir := filepath.Join(os.TempDir(), "ollama-acp")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		return "", fmt.Errorf("create config dir: %w", err)
	}

	configFile := filepath.Join(configDir, fmt.Sprintf("session-%s.json", sess.ID))
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal config: %w", err)
	}

	if err := os.WriteFile(configFile, data, 0600); err != nil {
		return "", fmt.Errorf("write config: %w", err)
	}

	return configFile, nil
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

// ApproveToolCall checks if a tool call should be allowed, requesting permission if needed.
// This is called by MCPHost before executing any tool.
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
