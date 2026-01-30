package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"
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

	// Register tools
	s.AddTool(bashTool(), handleBash)
	s.AddTool(globTool(), handleGlob)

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

	// Set working directory (prefer explicit cwd, then session CWD)
	if cwd, ok := args["cwd"].(string); ok && cwd != "" {
		cmd.Dir = cwd
	} else if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
		cmd.Dir = sessionCWD
	}

	// Capture output
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	// Run command
	err := cmd.Run()

	// Check for timeout
	if ctx.Err() == context.DeadlineExceeded {
		return errorResult(fmt.Sprintf("command timed out after %v", timeout)), nil
	}

	// Determine exit code
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			return errorResult(fmt.Sprintf("failed to execute: %v", err)), nil
		}
	}

	// Return structured result as JSON
	result := map[string]any{
		"exitCode": exitCode,
		"stdout":   stdout.String(),
		"stderr":   stderr.String(),
	}
	resultJSON, _ := json.Marshal(result)
	return textResult(string(resultJSON)), nil
}

func globTool() mcp.Tool {
	return mcp.Tool{
		Name:        "glob",
		Description: "Fast file pattern matching. Use ** for recursive search (e.g., **/foo.txt finds foo.txt anywhere). Returns file paths sorted by modification time (newest first).",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"pattern": map[string]any{
					"type":        "string",
					"description": "Glob pattern. Use **/ prefix for recursive search (e.g., **/*.js, **/config.yaml, src/**/*.ts)",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "Directory to search in (defaults to current working directory)",
				},
			},
			Required: []string{"pattern"},
		},
	}
}

// fileWithTime holds a file path and its modification time for sorting.
type fileWithTime struct {
	path    string
	modTime time.Time
}

func handleGlob(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := req.Params.Arguments.(map[string]any)
	if !ok {
		return errorResult("invalid arguments"), nil
	}

	pattern, _ := args["pattern"].(string)
	if pattern == "" {
		return errorResult("pattern is required"), nil
	}

	// Auto-prepend **/ for simple filenames without path symbols
	if !strings.ContainsAny(pattern, "/*?[") {
		pattern = "**/" + pattern
	}

	// Determine base path (prefer explicit path, then session CWD, then current dir)
	basePath := "."
	if sessionCWD := os.Getenv("ACP_SESSION_CWD"); sessionCWD != "" {
		basePath = sessionCWD
	}
	if path, ok := args["path"].(string); ok && path != "" {
		basePath = path
	}

	// Ensure base path exists
	info, err := os.Stat(basePath)
	if err != nil {
		return errorResult(fmt.Sprintf("path does not exist: %s", basePath)), nil
	}
	if !info.IsDir() {
		return errorResult(fmt.Sprintf("path is not a directory: %s", basePath)), nil
	}

	// Make base path absolute for cleaner output
	absBase, err := filepath.Abs(basePath)
	if err != nil {
		return errorResult(fmt.Sprintf("failed to resolve path: %v", err)), nil
	}

	// Combine base path and pattern
	fullPattern := filepath.Join(absBase, pattern)

	// Use doublestar for ** support
	matches, err := doublestar.FilepathGlob(fullPattern)
	if err != nil {
		return errorResult(fmt.Sprintf("invalid glob pattern: %v", err)), nil
	}

	// Get file info for sorting by modification time
	var files []fileWithTime
	for _, match := range matches {
		info, err := os.Stat(match)
		if err != nil {
			continue // Skip files we can't stat
		}
		// Skip directories - only return files
		if info.IsDir() {
			continue
		}
		files = append(files, fileWithTime{
			path:    match,
			modTime: info.ModTime(),
		})
	}

	// Sort by modification time (newest first)
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.After(files[j].modTime)
	})

	// Build output
	if len(files) == 0 {
		return textResult("No files matched"), nil
	}

	var result strings.Builder
	for _, f := range files {
		result.WriteString(f.path)
		result.WriteString("\n")
	}

	return textResult(strings.TrimSuffix(result.String(), "\n")), nil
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
