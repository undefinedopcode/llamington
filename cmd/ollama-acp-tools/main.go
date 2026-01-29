package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const defaultTimeout = 120 * time.Second

func main() {
	s := server.NewMCPServer(
		"ollama-acp-tools",
		"1.0.0",
		server.WithToolCapabilities(true),
	)

	// Register bash tool
	s.AddTool(bashTool(), handleBash)

	// Run stdio server
	if err := server.ServeStdio(s); err != nil {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}

func bashTool() mcp.Tool {
	return mcp.Tool{
		Name:        "bash",
		Description: "Execute a shell command and return its output. The command runs in a bash shell.",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "The shell command to execute",
				},
				"cwd": map[string]any{
					"type":        "string",
					"description": "Working directory for the command (optional)",
				},
				"timeout_ms": map[string]any{
					"type":        "integer",
					"description": "Timeout in milliseconds (optional, default 120000)",
				},
			},
			Required: []string{"command"},
		},
	}
}

func handleBash(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	command, _ := args["command"].(string)
	if command == "" {
		return errorResult("command is required"), nil
	}

	// Determine timeout
	timeout := defaultTimeout
	if timeoutMS, ok := args["timeout_ms"].(float64); ok && timeoutMS > 0 {
		timeout = time.Duration(timeoutMS) * time.Millisecond
	}

	// Create command with timeout
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "bash", "-c", command)

	// Set working directory if specified
	if cwd, ok := args["cwd"].(string); ok && cwd != "" {
		cmd.Dir = cwd
	}

	// Capture output
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	// Run command
	err := cmd.Run()

	// Build output
	output := stdout.String()
	if stderr.Len() > 0 {
		if output != "" {
			output += "\n"
		}
		output += stderr.String()
	}

	// Check for errors
	if ctx.Err() == context.DeadlineExceeded {
		return errorResult(fmt.Sprintf("command timed out after %v\n%s", timeout, output)), nil
	}

	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			output += fmt.Sprintf("\n[Exit code: %d]", exitErr.ExitCode())
		} else {
			return errorResult(fmt.Sprintf("failed to execute: %v", err)), nil
		}
	}

	return textResult(output), nil
}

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
