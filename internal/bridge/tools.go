package bridge

import (
	"github.com/undefinedopcode/ollama-acp/internal/acp"
	mcp "github.com/mark3labs/mcp-go/mcp"
)

// Tool names used in MCP
const (
	ToolFSReadTextFile      = "fs_read_text_file"
	ToolFSWriteTextFile     = "fs_write_text_file"
	ToolTerminalCreate      = "terminal_create"
	ToolTerminalOutput      = "terminal_output"
	ToolTerminalWaitForExit = "terminal_wait_for_exit"
	ToolTerminalKill        = "terminal_kill"
	ToolTerminalRelease     = "terminal_release"
	ToolBash                = "bash"
	ToolTaskStart           = "task_start"
	ToolTaskList            = "task_list"
	ToolTaskStop            = "task_stop"
	ToolTaskLogs            = "task_logs"
	ToolTaskRead            = "task_read"
	ToolTaskInput           = "task_input"
	ToolTaskRelease         = "task_release"
)

// BuildTools returns MCP tool definitions based on client capabilities.
func BuildTools(caps *acp.ClientCapabilities) []mcp.Tool {
	var tools []mcp.Tool

	if caps == nil {
		return tools
	}

	// File system tools
	if caps.FS != nil {
		if caps.FS.ReadTextFile {
			tools = append(tools, fsReadTextFileTool())
		}
		if caps.FS.WriteTextFile {
			tools = append(tools, fsWriteTextFileTool())
		}
	}

	// Terminal tools
	if caps.Terminal {
		// High-level bash tool (orchestrates terminal lifecycle)
		tools = append(tools, bashTool())

		// Low-level terminal management tools
		tools = append(tools, terminalCreateTool())
		tools = append(tools, terminalOutputTool())
		tools = append(tools, terminalWaitForExitTool())
		tools = append(tools, terminalKillTool())
		tools = append(tools, terminalReleaseTool())
	}

	return tools
}

func fsReadTextFileTool() mcp.Tool {
	return mcp.Tool{
		Name:        ToolFSReadTextFile,
		Description: "Read the contents of a text file at the specified path",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Absolute path to the file to read",
				},
				"line": map[string]any{
					"type":        "integer",
					"description": "Starting line number (1-based, optional)",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum number of lines to read (optional)",
				},
			},
			Required: []string{"path"},
		},
	}
}

func fsWriteTextFileTool() mcp.Tool {
	return mcp.Tool{
		Name:        ToolFSWriteTextFile,
		Description: "Write content to a text file at the specified path",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Absolute path to the file to write",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "Content to write to the file",
				},
			},
			Required: []string{"path", "content"},
		},
	}
}

func bashTool() mcp.Tool {
	return mcp.Tool{
		Name:        ToolBash,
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

func terminalCreateTool() mcp.Tool {
	return mcp.Tool{
		Name:        ToolTerminalCreate,
		Description: "Create a new terminal and execute a command",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "The command to execute",
				},
				"args": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Arguments to pass to the command (optional)",
				},
				"cwd": map[string]any{
					"type":        "string",
					"description": "Working directory for the command (optional)",
				},
			},
			Required: []string{"command"},
		},
	}
}

func terminalOutputTool() mcp.Tool {
	return mcp.Tool{
		Name:        ToolTerminalOutput,
		Description: "Get the current output from a terminal",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"terminal_id": map[string]any{
					"type":        "string",
					"description": "ID of the terminal to get output from",
				},
			},
			Required: []string{"terminal_id"},
		},
	}
}

func terminalWaitForExitTool() mcp.Tool {
	return mcp.Tool{
		Name:        ToolTerminalWaitForExit,
		Description: "Wait for a terminal command to complete and get its output",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"terminal_id": map[string]any{
					"type":        "string",
					"description": "ID of the terminal to wait for",
				},
				"timeout_ms": map[string]any{
					"type":        "integer",
					"description": "Timeout in milliseconds (optional)",
				},
			},
			Required: []string{"terminal_id"},
		},
	}
}

func terminalKillTool() mcp.Tool {
	return mcp.Tool{
		Name:        ToolTerminalKill,
		Description: "Kill a running terminal process",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"terminal_id": map[string]any{
					"type":        "string",
					"description": "ID of the terminal to kill",
				},
			},
			Required: []string{"terminal_id"},
		},
	}
}

func terminalReleaseTool() mcp.Tool {
	return mcp.Tool{
		Name:        ToolTerminalRelease,
		Description: "Release terminal resources after completion",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"terminal_id": map[string]any{
					"type":        "string",
					"description": "ID of the terminal to release",
				},
			},
			Required: []string{"terminal_id"},
		},
	}
}

func taskStartTool() mcp.Tool {
	return mcp.Tool{
		Name:        ToolTaskStart,
		Description: "Start a long-running background task",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "The shell command to execute",
				},
				"args": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Arguments to pass to the command (optional)",
				},
				"cwd": map[string]any{
					"type":        "string",
					"description": "Working directory for the command (optional)",
				},
				"name": map[string]any{
					"type":        "string",
					"description": "Optional friendly name for the task",
				},
			},
			Required: []string{"command"},
		},
	}
}

func taskListTool() mcp.Tool {
	return mcp.Tool{
		Name:        ToolTaskList,
		Description: "List all running and completed background tasks",
		InputSchema: mcp.ToolInputSchema{
			Type:       "object",
			Properties: map[string]any{},
		},
	}
}

func taskLogsTool() mcp.Tool {
	return mcp.Tool{
		Name:        ToolTaskLogs,
		Description: "Get the current output from a background task",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"task_id": map[string]any{
					"type":        "string",
					"description": "ID of the task to get output from",
				},
			},
			Required: []string{"task_id"},
		},
	}
}

func taskStopTool() mcp.Tool {
	return mcp.Tool{
		Name:        ToolTaskStop,
		Description: "Stop a running background task",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"task_id": map[string]any{
					"type":        "string",
					"description": "ID of the task to stop",
				},
			},
			Required: []string{"task_id"},
		},
	}
}

func taskReadTool() mcp.Tool {
	return mcp.Tool{
		Name:        ToolTaskRead,
		Description: "Read new output from a background task since the last read",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"task_id": map[string]any{
					"type":        "string",
					"description": "ID of the task to read output from",
				},
			},
			Required: []string{"task_id"},
		},
	}
}

func taskInputTool() mcp.Tool {
	return mcp.Tool{
		Name:        ToolTaskInput,
		Description: "Send input to a running background task's stdin",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"task_id": map[string]any{
					"type":        "string",
					"description": "ID of the task to send input to",
				},
				"input": map[string]any{
					"type":        "string",
					"description": "The input to send (use \\n for newline, \\x03 for Ctrl+C)",
				},
			},
			Required: []string{"task_id", "input"},
		},
	}
}

func taskReleaseTool() mcp.Tool {
	return mcp.Tool{
		Name:        ToolTaskRelease,
		Description: "Release resources for a completed background task",
		InputSchema: mcp.ToolInputSchema{
			Type: "object",
			Properties: map[string]any{
				"task_id": map[string]any{
					"type":        "string",
					"description": "ID of the task to release",
				},
			},
			Required: []string{"task_id"},
		},
	}
}
