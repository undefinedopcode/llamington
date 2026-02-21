# Task Manager Tool Plan

## Overview

Add a task management system that allows long-running bash commands to be spawned in persistent sessions. This leverages the existing PTY-based terminal management infrastructure.

## Why This Is Useful

- Run long-running processes (builds, tests, servers) without blocking
- Monitor progress of background tasks
- Allow tasks to run across multiple interaction cycles
- Better UX for compile/test cycles that take time

## Architecture

The task system builds on top of the existing `terminal` handlers in `internal/llamington/handlers.go`:

```
Task Manager
    │
    ├── task_start  → terminal/create + store task metadata
    ├── task_list   → enumerate all tracked tasks
    ├── task_stop   → terminal/kill + cleanup
    └── task_logs   → terminal/output + exit status
```

### Existing Components to Reuse

1. **`vterm.VTerm`** - PTY-based terminal execution (already handles process lifecycle)
2. **`terminal` struct** - wraps VTerm with ID in `handlers.go`
3. **Terminal handlers** - create, output, kill, release

### New Components

1. **Task metadata** - store alongside terminal for richer task info
2. **Task-level tool handlers** - new RPC handlers for task operations
3. **Task tool definitions** - MCP tool schemas

## Implementation Steps

### Step 1: Add Task Types (internal/acp/)

Add request/response types for task operations in the ACP package:

```go
// Task types to add:
type TaskStartRequest struct {
    Command string            `json:"command"`
    Args    []string          `json:"args,omitempty"`
    CWD     string            `json:"cwd,omitempty"`
    Env     map[string]string `json:"env,omitempty"`
    Name    string            `json:"name,omitempty"`  // optional friendly name
}

type TaskStartResponse struct {
    TaskID string `json:"task_id"`
}

type TaskListResponse struct {
    Tasks []TaskInfo `json:"tasks"`
}

type TaskInfo struct {
    TaskID     string `json:"task_id"`
    Name       string `json:"name,omitempty"`
    Command    string `json:"command"`
    StartedAt  int64  `json:"started_at"`
    Running    bool   `json:"running"`
    ExitCode   *int   `json:"exit_code,omitempty"`
}

type TaskLogsRequest struct {
    TaskID string `json:"task_id"`
}

type TaskLogsResponse struct {
    Output   string `json:"output"`
    Running  bool   `json:"running"`
    ExitCode *int   `json:"exit_code,omitempty"`
}

type TaskStopRequest struct {
    TaskID string `json:"task_id"`
}
```

### Step 2: Add Tool Definitions (internal/bridge/tools.go)

Add four new tool definitions:

```go
const (
    ToolTaskStart  = "task_start"
    ToolTaskList   = "task_list"
    ToolTaskStop   = "task_stop"
    ToolTaskLogs   = "task_logs"
)

// tool functions returning mcp.Tool
func taskStartTool() mcp.Tool
func taskListTool() mcp.Tool
func taskStopTool() mcp.Tool
func taskLogsTool() mcp.Tool
```

Tool schemas:

- **task_start**: `{ command: string, args?: string[], cwd?: string, name?: string }`
- **task_list**: `{}` (no params)
- **task_stop**: `{ task_id: string }`
- **task_logs**: `{ task_id: string }`

### Step 3: Add Task Store (internal/llamington/handlers.go)

Extend `Handlers` struct:

```go
type Handlers struct {
    terminals   map[string]*terminal
    terminalsMu sync.RWMutex
    
    // NEW: task metadata store
    tasks       map[string]*taskMeta
    tasksMu     sync.RWMutex
}

type taskMeta struct {
    TaskID    string
    Name      string
    Command   string
    StartedAt int64
    terminal  *terminal  // reference to underlying terminal
}
```

### Step 4: Implement Handlers (internal/llamington/handlers.go)

Add four new handler functions:

1. **`handleTaskStart`** - Creates terminal via vterm.New, wraps in taskMeta, stores
2. **`handleTaskList`** - Iterates tasks map, builds TaskInfo list
3. **`handleTaskStop`** - Calls vt.Kill() on the underlying terminal
4. **`handleTaskLogs`** - Gets terminal output via vt.Snapshot()

Register handlers in `RegisterHandlers`:

```go
func (h *Handlers) RegisterHandlers(c *Client) {
    // ... existing ...
    c.Register("task/start", h.handleTaskStart)
    c.Register("task/list", h.handleTaskList)
    c.Register("task/stop", h.handleTaskStop)
    c.Register("task/logs", h.handleTaskLogs)
}
```

### Step 5: Wire Tools to Bridge (internal/bridge/bridge.go or client_mcp.go)

Ensure task tools are built and exposed via MCP. Likely in `createBashTool` area or similar.

## File Changes Summary

| File | Change |
|------|--------|
| `internal/acp/types.go` | Add task request/response types |
| `internal/bridge/tools.go` | Add tool definitions |
| `internal/llamington/handlers.go` | Add task store + handlers |

## Usage Example

```json
// Start a long-running task
{ "name": "task_start", "arguments": {
    "command": "go test -v ./...",
    "name": "run all tests"
}}
// Returns: { "task_id": "task-1234567890" }

// List tasks
{ "name": "task_list", "arguments": {}}
// Returns: { "tasks": [{ "task_id": "task-123...", "name": "run all tests", "running": true, ... }] }

// Get logs
{ "name": "task_task_logs", "arguments": { "task_id": "task-1234567890" }}
// Returns: { "output": "=== RUN   Test...\nPASS\n", "running": true }

// Stop task
{ "name": "task_stop", "arguments": { "task_id": "task-1234567890" }}
// Returns: { "success": true }
```

## Considerations

1. **Cleanup**: Tasks that complete should eventually be cleaned up (auto-GC or explicit release)
2. **Naming**: Optional friendly names help identify tasks in lists
3. **Output truncation**: Very long output may need pagination or size limits
4. **Permissions**: Could leverage existing bash permission system
5. **Naming collision**: Use timestamp-based IDs to avoid conflicts

## Timeline

- Step 1: 15 min - Add types
- Step 2: 15 min - Add tool definitions  
- Step 3: 20 min - Add task store
- Step 4: 30 min - Implement handlers
- Step 5: 15 min - Wire up
- **Total**: ~1.5 hours
