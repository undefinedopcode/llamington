// Package clientops implements the ACP client-side capability methods
// (fs/read_text_file, fs/write_text_file, terminal/*, task/*) using a local
// virtual terminal (internal/vterm). It is shared by the TUI (llamington) and
// the web UI server, both of which act as the "client" that the ACP agent calls
// back into for file and terminal operations.
//
// The Handlers type holds the live terminals/tasks. Register registers each
// method on a caller-provided registrar (either *transport.Handler or
// *llamington.Client — both expose a Register(method, MethodHandler) matching
// Registrar).
package clientops

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/vterm"
)

// MethodHandler processes a JSON-RPC request. It matches the signature used by
// both transport.Handler.Register and llamington.Client.Register.
type MethodHandler func(ctx context.Context, params json.RawMessage) (any, error)

// Registrar is anything that accepts a method handler — *transport.Handler or
// *llamington.Client both satisfy it.
type Registrar interface {
	Register(method string, handler MethodHandler)
}

// Handlers manages fs and terminal request handlers backed by vterm.
type Handlers struct {
	terminals   map[string]*terminal
	terminalsMu sync.RWMutex
	tasks       map[string]*taskMeta
	tasksMu     sync.RWMutex
}

type terminal struct {
	id string
	vt *vterm.VTerm
}

type taskMeta struct {
	TaskID       string
	Name         string
	Command      string
	StartedAt    int64
	terminal     *terminal
	lastSnapshot string // Previous Snapshot() for delta reads
}

// New creates a new Handlers instance.
func New() *Handlers {
	return &Handlers{
		terminals: make(map[string]*terminal),
		tasks:     make(map[string]*taskMeta),
	}
}

// Register registers all fs/terminal/task handlers with the client.
func (h *Handlers) Register(c Registrar) {
	c.Register("fs/read_text_file", h.handleReadTextFile)
	c.Register("fs/write_text_file", h.handleWriteTextFile)
	c.Register("terminal/create", h.handleTerminalCreate)
	c.Register("terminal/output", h.handleTerminalOutput)
	c.Register("terminal/wait_for_exit", h.handleTerminalWaitForExit)
	c.Register("terminal/kill", h.handleTerminalKill)
	c.Register("terminal/release", h.handleTerminalRelease)
	c.Register("task/start", h.handleTaskStart)
	c.Register("task/list", h.handleTaskList)
	c.Register("task/stop", h.handleTaskStop)
	c.Register("task/logs", h.handleTaskLogs)
	c.Register("task/read", h.handleTaskRead)
	c.Register("task/input", h.handleTaskInput)
	c.Register("task/release", h.handleTaskRelease)
}

// IsOwned reports whether method is one of the fs/terminal/task methods this
// package handles. Hosts use it to decide whether to answer a request locally
// (Handle) or forward it to the real client.
func (h *Handlers) IsOwned(method string) bool {
	switch method {
	case "fs/read_text_file", "fs/write_text_file",
		"terminal/create", "terminal/output", "terminal/wait_for_exit",
		"terminal/kill", "terminal/release",
		"task/start", "task/list", "task/stop", "task/logs",
		"task/read", "task/input", "task/release":
		return true
	}
	return false
}

// Handle dispatches method to its handler, returning (result, err, ok). ok is
// false when method is not owned by this package. The ctx is used for
// cancellation of long-running waits (terminal/wait_for_exit, task reads).
// Hosts that intercept outgoing requests (e.g. the web UI server) use this to
// answer fs/terminal/task requests locally instead of forwarding them to a
// browser that can't execute them.
func (h *Handlers) Handle(ctx context.Context, method string, params json.RawMessage) (any, error, bool) {
	switch method {
	case "fs/read_text_file":
		out, err := h.handleReadTextFile(ctx, params)
		return out, err, true
	case "fs/write_text_file":
		out, err := h.handleWriteTextFile(ctx, params)
		return out, err, true
	case "terminal/create":
		out, err := h.handleTerminalCreate(ctx, params)
		return out, err, true
	case "terminal/output":
		out, err := h.handleTerminalOutput(ctx, params)
		return out, err, true
	case "terminal/wait_for_exit":
		out, err := h.handleTerminalWaitForExit(ctx, params)
		return out, err, true
	case "terminal/kill":
		out, err := h.handleTerminalKill(ctx, params)
		return out, err, true
	case "terminal/release":
		out, err := h.handleTerminalRelease(ctx, params)
		return out, err, true
	case "task/start":
		out, err := h.handleTaskStart(ctx, params)
		return out, err, true
	case "task/list":
		out, err := h.handleTaskList(ctx, params)
		return out, err, true
	case "task/stop":
		out, err := h.handleTaskStop(ctx, params)
		return out, err, true
	case "task/logs":
		out, err := h.handleTaskLogs(ctx, params)
		return out, err, true
	case "task/read":
		out, err := h.handleTaskRead(ctx, params)
		return out, err, true
	case "task/input":
		out, err := h.handleTaskInput(ctx, params)
		return out, err, true
	case "task/release":
		out, err := h.handleTaskRelease(ctx, params)
		return out, err, true
	}
	return nil, nil, false
}

func (h *Handlers) handleReadTextFile(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.ReadTextFileRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}

	content, err := os.ReadFile(req.Path)
	if err != nil {
		return nil, err
	}

	// Apply line/limit if specified
	result := string(content)
	if req.Line != nil || req.Limit != nil {
		lines := strings.Split(result, "\n")
		start := 0
		if req.Line != nil {
			start = *req.Line - 1
			if start < 0 {
				start = 0
			}
		}
		end := len(lines)
		if req.Limit != nil && start+*req.Limit < end {
			end = start + *req.Limit
		}
		if start < len(lines) {
			if end > len(lines) {
				end = len(lines)
			}
			result = strings.Join(lines[start:end], "\n")
		} else {
			result = ""
		}
	}

	return &acp.ReadTextFileResponse{Content: result}, nil
}

func (h *Handlers) handleWriteTextFile(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.WriteTextFileRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}

	if err := os.WriteFile(req.Path, []byte(req.Content), 0644); err != nil {
		return nil, err
	}

	return &acp.WriteTextFileResponse{}, nil
}

func (h *Handlers) handleTerminalCreate(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.TerminalCreateRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}

	id := fmt.Sprintf("term-%d", time.Now().UnixNano())

	var opts []vterm.Option
	if req.CWD != "" {
		opts = append(opts, vterm.WithCWD(req.CWD))
	}
	if len(req.Env) > 0 {
		opts = append(opts, vterm.WithEnv(req.Env))
	}

	vt, err := vterm.New(req.Command, req.Args, opts...)
	if err != nil {
		return nil, err
	}

	t := &terminal{
		id: id,
		vt: vt,
	}

	h.terminalsMu.Lock()
	h.terminals[id] = t
	h.terminalsMu.Unlock()

	return &acp.TerminalCreateResponse{TerminalID: id}, nil
}

func (h *Handlers) handleTerminalOutput(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.TerminalOutputRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}

	h.terminalsMu.RLock()
	t, ok := h.terminals[req.TerminalID]
	h.terminalsMu.RUnlock()

	if !ok {
		return nil, fmt.Errorf("terminal not found: %s", req.TerminalID)
	}

	return &acp.TerminalOutputResponse{
		Output:   t.vt.Snapshot(),
		ExitCode: t.vt.ExitCode(),
	}, nil
}

func (h *Handlers) handleTerminalWaitForExit(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.TerminalWaitForExitRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}

	h.terminalsMu.RLock()
	t, ok := h.terminals[req.TerminalID]
	h.terminalsMu.RUnlock()

	if !ok {
		return nil, fmt.Errorf("terminal not found: %s", req.TerminalID)
	}

	timeout := time.Duration(120) * time.Second
	if req.TimeoutMS != nil {
		timeout = time.Duration(*req.TimeoutMS) * time.Millisecond
	}

	select {
	case <-t.vt.Done():
	case <-time.After(timeout):
		// Don't leave a runaway command (and its process group) lingering,
		// and return whatever output was captured so the model can act on the
		// partial result rather than getting a bare error.
		_ = t.vt.Kill()
		note := fmt.Sprintf("[timed out after %dms, process killed]", timeout.Milliseconds())
		output := t.vt.Snapshot()
		if output != "" {
			output += "\n"
		}
		output += note
		return &acp.TerminalWaitForExitResponse{
			Output:   output,
			ExitCode: -1,
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	exitCode := 0
	if ec := t.vt.ExitCode(); ec != nil {
		exitCode = *ec
	}

	return &acp.TerminalWaitForExitResponse{
		Output:   t.vt.Snapshot(),
		ExitCode: exitCode,
	}, nil
}

func (h *Handlers) handleTerminalKill(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.TerminalKillRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}

	h.terminalsMu.RLock()
	t, ok := h.terminals[req.TerminalID]
	h.terminalsMu.RUnlock()

	if !ok {
		return nil, fmt.Errorf("terminal not found: %s", req.TerminalID)
	}

	return &acp.TerminalKillResponse{}, t.vt.Kill()
}

func (h *Handlers) handleTerminalRelease(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.TerminalReleaseRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}

	h.terminalsMu.Lock()
	t, ok := h.terminals[req.TerminalID]
	if ok {
		delete(h.terminals, req.TerminalID)
	}
	h.terminalsMu.Unlock()

	// Close (which kills the process and waits, up to a timeout) outside the
	// lock so a slow teardown doesn't freeze all other terminal RPCs.
	if ok {
		t.vt.Close()
	}

	return &acp.TerminalReleaseResponse{}, nil
}

func (h *Handlers) handleTaskStart(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.TaskStartRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}

	id := fmt.Sprintf("task-%d", time.Now().UnixNano())

	var opts []vterm.Option
	if req.CWD != "" {
		opts = append(opts, vterm.WithCWD(req.CWD))
	}
	if len(req.Env) > 0 {
		opts = append(opts, vterm.WithEnv(req.Env))
	}

	vt, err := vterm.New(req.Command, req.Args, opts...)
	if err != nil {
		return nil, err
	}

	t := &terminal{
		id: id,
		vt: vt,
	}

	task := &taskMeta{
		TaskID:    id,
		Name:      req.Name,
		Command:   req.Command,
		StartedAt: time.Now().UnixMilli(),
		terminal:  t,
	}

	h.terminalsMu.Lock()
	h.terminals[id] = t
	h.terminalsMu.Unlock()

	h.tasksMu.Lock()
	h.tasks[id] = task
	h.tasksMu.Unlock()

	return &acp.TaskStartResponse{TaskID: id}, nil
}

func (h *Handlers) handleTaskList(ctx context.Context, params json.RawMessage) (any, error) {
	h.tasksMu.RLock()
	defer h.tasksMu.RUnlock()

	tasks := make([]acp.TaskInfo, 0, len(h.tasks))
	for _, task := range h.tasks {
		tasks = append(tasks, acp.TaskInfo{
			TaskID:    task.TaskID,
			Name:      task.Name,
			Command:   task.Command,
			StartedAt: task.StartedAt,
			Running:   task.terminal.vt.IsRunning(),
			ExitCode:  task.terminal.vt.ExitCode(),
		})
	}

	return &acp.TaskListResponse{Tasks: tasks}, nil
}

func (h *Handlers) handleTaskLogs(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.TaskLogsRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}

	h.tasksMu.RLock()
	task, ok := h.tasks[req.TaskID]
	h.tasksMu.RUnlock()

	if !ok {
		return nil, fmt.Errorf("task not found: %s", req.TaskID)
	}

	return &acp.TaskLogsResponse{
		Output:   task.terminal.vt.Snapshot(),
		Running:  task.terminal.vt.IsRunning(),
		ExitCode: task.terminal.vt.ExitCode(),
	}, nil
}

func (h *Handlers) handleTaskStop(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.TaskStopRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}

	h.tasksMu.RLock()
	task, ok := h.tasks[req.TaskID]
	h.tasksMu.RUnlock()

	if !ok {
		return nil, fmt.Errorf("task not found: %s", req.TaskID)
	}

	return &acp.TaskStopResponse{}, task.terminal.vt.Kill()
}

// Tasks returns a snapshot of all tasks.
func (h *Handlers) Tasks() []acp.TaskInfo {
	h.tasksMu.RLock()
	defer h.tasksMu.RUnlock()

	tasks := make([]acp.TaskInfo, 0, len(h.tasks))
	for _, task := range h.tasks {
		tasks = append(tasks, acp.TaskInfo{
			TaskID:    task.TaskID,
			Name:      task.Name,
			Command:   task.Command,
			StartedAt: task.StartedAt,
			Running:   task.terminal.vt.IsRunning(),
			ExitCode:  task.terminal.vt.ExitCode(),
		})
	}
	return tasks
}

// TaskCount returns the number of currently running tasks.
func (h *Handlers) TaskCount() int {
	h.tasksMu.RLock()
	defer h.tasksMu.RUnlock()

	count := 0
	for _, task := range h.tasks {
		if task.terminal.vt.IsRunning() {
			count++
		}
	}
	return count
}

// StopTask stops a task by ID.
func (h *Handlers) StopTask(taskID string) error {
	h.tasksMu.RLock()
	task, ok := h.tasks[taskID]
	h.tasksMu.RUnlock()

	if !ok {
		return fmt.Errorf("task not found: %s", taskID)
	}
	return task.terminal.vt.Kill()
}

// ReleaseTask releases a task by ID.
func (h *Handlers) ReleaseTask(taskID string) {
	h.tasksMu.Lock()
	task, ok := h.tasks[taskID]
	if ok {
		delete(h.tasks, taskID)
	}
	h.tasksMu.Unlock()

	h.terminalsMu.Lock()
	delete(h.terminals, taskID)
	h.terminalsMu.Unlock()

	// Close outside both locks so teardown never freezes other RPCs.
	if ok {
		task.terminal.vt.Close()
	}
}

// TaskLogs returns the output for a task.
func (h *Handlers) TaskLogs(taskID string) (string, bool, *int, error) {
	h.tasksMu.RLock()
	task, ok := h.tasks[taskID]
	h.tasksMu.RUnlock()

	if !ok {
		return "", false, nil, fmt.Errorf("task not found: %s", taskID)
	}
	return task.terminal.vt.Snapshot(), task.terminal.vt.IsRunning(), task.terminal.vt.ExitCode(), nil
}

func (h *Handlers) handleTaskRead(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.TaskReadRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}

	h.tasksMu.Lock()
	task, ok := h.tasks[req.TaskID]
	if !ok {
		h.tasksMu.Unlock()
		return nil, fmt.Errorf("task not found: %s", req.TaskID)
	}

	current := task.terminal.vt.Snapshot()
	previous := task.lastSnapshot
	task.lastSnapshot = current
	h.tasksMu.Unlock()

	var delta string
	if strings.HasPrefix(current, previous) {
		delta = current[len(previous):]
		delta = strings.TrimLeft(delta, "\n")
	} else {
		delta = current
	}

	running := task.terminal.vt.IsRunning()
	if delta == "" {
		status := "running"
		if !running {
			status = "stopped"
		}
		delta = fmt.Sprintf("(no new output) [%s]", status)
	}

	return &acp.TaskReadResponse{
		Output:   delta,
		Running:  running,
		ExitCode: task.terminal.vt.ExitCode(),
	}, nil
}

func (h *Handlers) handleTaskInput(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.TaskInputRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}

	h.tasksMu.RLock()
	task, ok := h.tasks[req.TaskID]
	h.tasksMu.RUnlock()

	if !ok {
		return nil, fmt.Errorf("task not found: %s", req.TaskID)
	}

	if err := task.terminal.vt.Write([]byte(req.Input)); err != nil {
		return nil, fmt.Errorf("write to task stdin: %w", err)
	}

	return &acp.TaskInputResponse{}, nil
}

// TaskInput sends input to a running task's PTY stdin.
func (h *Handlers) TaskInput(taskID, input string) error {
	h.tasksMu.RLock()
	task, ok := h.tasks[taskID]
	h.tasksMu.RUnlock()

	if !ok {
		return fmt.Errorf("task not found: %s", taskID)
	}
	return task.terminal.vt.Write([]byte(input))
}

func (h *Handlers) handleTaskRelease(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.TaskReleaseRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}

	h.tasksMu.Lock()
	task, ok := h.tasks[req.TaskID]
	if ok {
		delete(h.tasks, req.TaskID)
	}
	h.tasksMu.Unlock()

	h.terminalsMu.Lock()
	delete(h.terminals, req.TaskID)
	h.terminalsMu.Unlock()

	// Close outside both locks so teardown never freezes other RPCs.
	if ok {
		task.terminal.vt.Close()
	}

	return &acp.TaskReleaseResponse{}, nil
}