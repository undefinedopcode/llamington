package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/transport"
	mcp "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// ClientMCPServer implements an MCP server that delegates to the ACP client.
// This allows the LLM (via MCPHost) to use client-provided capabilities like
// filesystem and terminal access.
type ClientMCPServer struct {
	handler     *transport.Handler
	sessionID   string
	clientCaps  *acp.ClientCapabilities
	permManager *PermissionManager
	mcpServer   *server.MCPServer
}

// NewClientMCPServer creates a new client MCP server.
func NewClientMCPServer(
	handler *transport.Handler,
	sessionID string,
	clientCaps *acp.ClientCapabilities,
	permManager *PermissionManager,
) *ClientMCPServer {
	s := &ClientMCPServer{
		handler:     handler,
		sessionID:   sessionID,
		clientCaps:  clientCaps,
		permManager: permManager,
	}

	// Create MCP server
	s.mcpServer = server.NewMCPServer(
		"acp-client-bridge",
		"1.0.0",
		server.WithToolCapabilities(true),
	)

	// Register tools based on client capabilities
	s.registerTools()

	return s
}

// Server returns the underlying MCP server.
func (s *ClientMCPServer) Server() *server.MCPServer {
	return s.mcpServer
}

// registerTools registers tool handlers based on client capabilities.
func (s *ClientMCPServer) registerTools() {
	tools := BuildTools(s.clientCaps)

	for _, tool := range tools {
		toolCopy := tool // capture for closure
		s.mcpServer.AddTool(tool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args, ok := req.Params.Arguments.(map[string]any)
			if !ok {
				args = make(map[string]any)
			}
			return s.callTool(ctx, toolCopy.Name, args)
		})
	}
}

// callTool executes a tool by delegating to the ACP client.
func (s *ClientMCPServer) callTool(ctx context.Context, name string, args map[string]any) (*mcp.CallToolResult, error) {
	// Create tool call info for permission check
	argsJSON, _ := json.Marshal(args)
	toolCall := acp.ToolCallInfo{
		ToolCallID: fmt.Sprintf("%s-%d", name, ctx.Value("tool_call_id")),
		Name:       name,
		Title:      name,
		Kind:       getToolKind(name),
		RawInput:   string(argsJSON),
	}

	// Check permission
	allowed, err := s.permManager.CheckPermission(ctx, s.sessionID, toolCall)
	if err != nil {
		return nil, fmt.Errorf("permission check: %w", err)
	}
	if !allowed {
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				mcp.TextContent{
					Type: "text",
					Text: "Permission denied by user",
				},
			},
			IsError: true,
		}, nil
	}

	// Dispatch to appropriate handler
	switch name {
	case ToolFSReadTextFile:
		return s.handleFSReadTextFile(ctx, args)
	case ToolFSWriteTextFile:
		return s.handleFSWriteTextFile(ctx, args)
	case ToolBash:
		return s.handleBash(ctx, args)
	case ToolTerminalCreate:
		return s.handleTerminalCreate(ctx, args)
	case ToolTerminalOutput:
		return s.handleTerminalOutput(ctx, args)
	case ToolTerminalWaitForExit:
		return s.handleTerminalWaitForExit(ctx, args)
	case ToolTerminalKill:
		return s.handleTerminalKill(ctx, args)
	case ToolTerminalRelease:
		return s.handleTerminalRelease(ctx, args)
	case ToolTaskStart:
		return s.handleTaskStart(ctx, args)
	case ToolTaskList:
		return s.handleTaskList(ctx, args)
	case ToolTaskStop:
		return s.handleTaskStop(ctx, args)
	case ToolTaskLogs:
		return s.handleTaskLogs(ctx, args)
	case ToolTaskRead:
		return s.handleTaskRead(ctx, args)
	case ToolTaskInput:
		return s.handleTaskInput(ctx, args)
	case ToolTaskRelease:
		return s.handleTaskRelease(ctx, args)
	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}

func getToolKind(name string) acp.ToolKind {
	switch name {
	case ToolFSReadTextFile, ToolTerminalOutput, ToolTerminalWaitForExit, ToolTaskList, ToolTaskLogs, ToolTaskRead:
		return acp.ToolKindRead
	case ToolFSWriteTextFile:
		return acp.ToolKindEdit
	case ToolBash, ToolTerminalCreate, ToolTerminalKill, ToolTerminalRelease, ToolTaskStart, ToolTaskStop, ToolTaskRelease, ToolTaskInput:
		return acp.ToolKindExecute
	default:
		return acp.ToolKindOther
	}
}

// --- File System Handlers ---

func (s *ClientMCPServer) handleFSReadTextFile(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	path, _ := args["path"].(string)
	if path == "" {
		return errorResult("path is required"), nil
	}

	req := &acp.ReadTextFileRequest{
		SessionID: s.sessionID,
		Path:      path,
	}
	if line, ok := args["line"].(float64); ok {
		lineInt := int(line)
		req.Line = &lineInt
	}
	if limit, ok := args["limit"].(float64); ok {
		limitInt := int(limit)
		req.Limit = &limitInt
	}

	resp, err := s.handler.Call(ctx, acp.MethodFSReadTextFile, req)
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return errorResult(resp.Error.Message), nil
	}

	var result acp.ReadTextFileResponse
	if err := resp.UnmarshalResult(&result); err != nil {
		return nil, err
	}

	return textResult(result.Content), nil
}

func (s *ClientMCPServer) handleFSWriteTextFile(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	path, _ := args["path"].(string)
	content, _ := args["content"].(string)
	if path == "" {
		return errorResult("path is required"), nil
	}

	req := &acp.WriteTextFileRequest{
		SessionID: s.sessionID,
		Path:      path,
		Content:   content,
	}

	resp, err := s.handler.Call(ctx, acp.MethodFSWriteTextFile, req)
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return errorResult(resp.Error.Message), nil
	}

	return textResult("File written successfully"), nil
}

// --- Bash Handler (orchestrates terminal lifecycle) ---

func (s *ClientMCPServer) handleBash(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	command, _ := args["command"].(string)
	if command == "" {
		return errorResult("command is required"), nil
	}

	// Step 1: Create terminal with bash -c "command"
	createReq := &acp.TerminalCreateRequest{
		SessionID: s.sessionID,
		Command:   "bash",
		Args:      []string{"-c", command},
	}
	if cwd, ok := args["cwd"].(string); ok {
		createReq.CWD = cwd
	}

	createResp, err := s.handler.Call(ctx, acp.MethodTerminalCreate, createReq)
	if err != nil {
		return nil, err
	}
	if createResp.Error != nil {
		return errorResult(createResp.Error.Message), nil
	}

	var createResult acp.TerminalCreateResponse
	if err := createResp.UnmarshalResult(&createResult); err != nil {
		return nil, err
	}
	terminalID := createResult.TerminalID

	// Ensure terminal is released even on error
	defer func() {
		releaseReq := &acp.TerminalReleaseRequest{
			SessionID:  s.sessionID,
			TerminalID: terminalID,
		}
		s.handler.Call(ctx, acp.MethodTerminalRelease, releaseReq)
	}()

	// Step 2: Wait for command to complete
	waitReq := &acp.TerminalWaitForExitRequest{
		SessionID:  s.sessionID,
		TerminalID: terminalID,
	}
	if timeout, ok := args["timeout_ms"].(float64); ok {
		timeoutInt := int(timeout)
		waitReq.TimeoutMS = &timeoutInt
	}

	waitResp, err := s.handler.Call(ctx, acp.MethodTerminalWaitForExit, waitReq)
	if err != nil {
		return nil, err
	}
	if waitResp.Error != nil {
		return errorResult(waitResp.Error.Message), nil
	}

	var waitResult acp.TerminalWaitForExitResponse
	if err := waitResp.UnmarshalResult(&waitResult); err != nil {
		return nil, err
	}

	// Return output with exit code
	output := waitResult.Output
	if waitResult.ExitCode != 0 {
		output += fmt.Sprintf("\n[Exit code: %d]", waitResult.ExitCode)
	}

	return textResult(output), nil
}

// --- Terminal Handlers ---

func (s *ClientMCPServer) handleTerminalCreate(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	command, _ := args["command"].(string)
	if command == "" {
		return errorResult("command is required"), nil
	}

	req := &acp.TerminalCreateRequest{
		SessionID: s.sessionID,
		Command:   command,
	}
	if argsSlice, ok := args["args"].([]any); ok {
		for _, arg := range argsSlice {
			if argStr, ok := arg.(string); ok {
				req.Args = append(req.Args, argStr)
			}
		}
	}
	if cwd, ok := args["cwd"].(string); ok {
		req.CWD = cwd
	}

	resp, err := s.handler.Call(ctx, acp.MethodTerminalCreate, req)
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return errorResult(resp.Error.Message), nil
	}

	var result acp.TerminalCreateResponse
	if err := resp.UnmarshalResult(&result); err != nil {
		return nil, err
	}

	return textResult(fmt.Sprintf("Terminal created with ID: %s", result.TerminalID)), nil
}

func (s *ClientMCPServer) handleTerminalOutput(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	terminalID, _ := args["terminal_id"].(string)
	if terminalID == "" {
		return errorResult("terminal_id is required"), nil
	}

	req := &acp.TerminalOutputRequest{
		SessionID:  s.sessionID,
		TerminalID: terminalID,
	}

	resp, err := s.handler.Call(ctx, acp.MethodTerminalOutput, req)
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return errorResult(resp.Error.Message), nil
	}

	var result acp.TerminalOutputResponse
	if err := resp.UnmarshalResult(&result); err != nil {
		return nil, err
	}

	output := result.Output
	if result.ExitCode != nil {
		output += fmt.Sprintf("\n[Exit code: %d]", *result.ExitCode)
	}

	return textResult(output), nil
}

func (s *ClientMCPServer) handleTerminalWaitForExit(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	terminalID, _ := args["terminal_id"].(string)
	if terminalID == "" {
		return errorResult("terminal_id is required"), nil
	}

	req := &acp.TerminalWaitForExitRequest{
		SessionID:  s.sessionID,
		TerminalID: terminalID,
	}
	if timeout, ok := args["timeout_ms"].(float64); ok {
		timeoutInt := int(timeout)
		req.TimeoutMS = &timeoutInt
	}

	resp, err := s.handler.Call(ctx, acp.MethodTerminalWaitForExit, req)
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return errorResult(resp.Error.Message), nil
	}

	var result acp.TerminalWaitForExitResponse
	if err := resp.UnmarshalResult(&result); err != nil {
		return nil, err
	}

	return textResult(fmt.Sprintf("%s\n[Exit code: %d]", result.Output, result.ExitCode)), nil
}

func (s *ClientMCPServer) handleTerminalKill(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	terminalID, _ := args["terminal_id"].(string)
	if terminalID == "" {
		return errorResult("terminal_id is required"), nil
	}

	req := &acp.TerminalKillRequest{
		SessionID:  s.sessionID,
		TerminalID: terminalID,
	}

	resp, err := s.handler.Call(ctx, acp.MethodTerminalKill, req)
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return errorResult(resp.Error.Message), nil
	}

	return textResult("Terminal killed"), nil
}

func (s *ClientMCPServer) handleTerminalRelease(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	terminalID, _ := args["terminal_id"].(string)
	if terminalID == "" {
		return errorResult("terminal_id is required"), nil
	}

	req := &acp.TerminalReleaseRequest{
		SessionID:  s.sessionID,
		TerminalID: terminalID,
	}

	resp, err := s.handler.Call(ctx, acp.MethodTerminalRelease, req)
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return errorResult(resp.Error.Message), nil
	}

	return textResult("Terminal released"), nil
}

func (s *ClientMCPServer) handleTaskStart(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	command, _ := args["command"].(string)
	if command == "" {
		return errorResult("command is required"), nil
	}

	var cmdArgs []string
	if argsArr, ok := args["args"].([]any); ok {
		for _, a := range argsArr {
			if s, ok := a.(string); ok {
				cmdArgs = append(cmdArgs, s)
			}
		}
	}

	req := &acp.TaskStartRequest{
		SessionID: s.sessionID,
		Command:   command,
		Args:      cmdArgs,
	}
	if cwd, ok := args["cwd"].(string); ok {
		req.CWD = cwd
	}
	if name, ok := args["name"].(string); ok {
		req.Name = name
	}

	resp, err := s.handler.Call(ctx, "task/start", req)
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return errorResult(resp.Error.Message), nil
	}

	var result acp.TaskStartResponse
	if err := resp.UnmarshalResult(&result); err != nil {
		return nil, err
	}

	return textResult(fmt.Sprintf("Task started: %s", result.TaskID)), nil
}

func (s *ClientMCPServer) handleTaskList(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	resp, err := s.handler.Call(ctx, "task/list", &acp.TaskListResponse{})
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return errorResult(resp.Error.Message), nil
	}

	var result acp.TaskListResponse
	if err := resp.UnmarshalResult(&result); err != nil {
		return nil, err
	}

	if len(result.Tasks) == 0 {
		return textResult("No running tasks"), nil
	}

	var sb strings.Builder
	sb.WriteString("Tasks:\n")
	for _, task := range result.Tasks {
		status := "running"
		if !task.Running {
			if task.ExitCode != nil {
				status = fmt.Sprintf("exited (%d)", *task.ExitCode)
			} else {
				status = "completed"
			}
		}
		name := task.Name
		if name == "" {
			name = task.Command
		}
		sb.WriteString(fmt.Sprintf("  %s [%s]: %s\n", task.TaskID, status, name))
	}

	return textResult(sb.String()), nil
}

func (s *ClientMCPServer) handleTaskLogs(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	taskID, _ := args["task_id"].(string)
	if taskID == "" {
		return errorResult("task_id is required"), nil
	}

	req := &acp.TaskLogsRequest{
		SessionID: s.sessionID,
		TaskID:    taskID,
	}

	resp, err := s.handler.Call(ctx, "task/logs", req)
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return errorResult(resp.Error.Message), nil
	}

	var result acp.TaskLogsResponse
	if err := resp.UnmarshalResult(&result); err != nil {
		return nil, err
	}

	if result.Output == "" {
		if result.Running {
			return textResult("(no output yet)"), nil
		}
		return textResult("(no output)"), nil
	}

	return textResult(result.Output), nil
}

func (s *ClientMCPServer) handleTaskRead(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	taskID, _ := args["task_id"].(string)
	if taskID == "" {
		return errorResult("task_id is required"), nil
	}

	req := &acp.TaskReadRequest{
		SessionID: s.sessionID,
		TaskID:    taskID,
	}

	resp, err := s.handler.Call(ctx, "task/read", req)
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return errorResult(resp.Error.Message), nil
	}

	var result acp.TaskReadResponse
	if err := resp.UnmarshalResult(&result); err != nil {
		return nil, err
	}

	return textResult(result.Output), nil
}

func (s *ClientMCPServer) handleTaskInput(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	taskID, _ := args["task_id"].(string)
	if taskID == "" {
		return errorResult("task_id is required"), nil
	}
	input, _ := args["input"].(string)

	req := &acp.TaskInputRequest{
		SessionID: s.sessionID,
		TaskID:    taskID,
		Input:     input,
	}

	resp, err := s.handler.Call(ctx, "task/input", req)
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return errorResult(resp.Error.Message), nil
	}

	return textResult("Input sent"), nil
}

func (s *ClientMCPServer) handleTaskStop(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	taskID, _ := args["task_id"].(string)
	if taskID == "" {
		return errorResult("task_id is required"), nil
	}

	req := &acp.TaskStopRequest{
		SessionID: s.sessionID,
		TaskID:    taskID,
	}

	resp, err := s.handler.Call(ctx, "task/stop", req)
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return errorResult(resp.Error.Message), nil
	}

	return textResult(fmt.Sprintf("Task %s stopped", taskID)), nil
}

func (s *ClientMCPServer) handleTaskRelease(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
	taskID, _ := args["task_id"].(string)
	if taskID == "" {
		return errorResult("task_id is required"), nil
	}

	req := &acp.TaskReleaseRequest{
		SessionID: s.sessionID,
		TaskID:    taskID,
	}

	resp, err := s.handler.Call(ctx, "task/release", req)
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return errorResult(resp.Error.Message), nil
	}

	return textResult(fmt.Sprintf("Task %s released", taskID)), nil
}

// --- Helper Functions ---

func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.TextContent{
				Type: "text",
				Text: text,
			},
		},
	}
}

func errorResult(message string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.TextContent{
				Type: "text",
				Text: message,
			},
		},
		IsError: true,
	}
}
