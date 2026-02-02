package llamington

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// Handlers manages fs and terminal request handlers.
type Handlers struct {
	terminals   map[string]*terminal
	terminalsMu sync.RWMutex
}

type terminal struct {
	id       string
	cmd      *exec.Cmd
	output   bytes.Buffer
	exitCode *int
	done     chan struct{}
	mu       sync.Mutex
}

// NewHandlers creates a new handlers instance.
func NewHandlers() *Handlers {
	return &Handlers{
		terminals: make(map[string]*terminal),
	}
}

// RegisterHandlers registers all handlers with the client.
func (h *Handlers) RegisterHandlers(c *Client) {
	c.Register("fs/read_text_file", h.handleReadTextFile)
	c.Register("fs/write_text_file", h.handleWriteTextFile)
	c.Register("terminal/create", h.handleTerminalCreate)
	c.Register("terminal/output", h.handleTerminalOutput)
	c.Register("terminal/wait_for_exit", h.handleTerminalWaitForExit)
	c.Register("terminal/kill", h.handleTerminalKill)
	c.Register("terminal/release", h.handleTerminalRelease)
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
	cmd := exec.CommandContext(ctx, req.Command, req.Args...)
	if req.CWD != "" {
		cmd.Dir = req.CWD
	}
	for k, v := range req.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}

	t := &terminal{
		id:   id,
		cmd:  cmd,
		done: make(chan struct{}),
	}

	cmd.Stdout = &t.output
	cmd.Stderr = &t.output

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	go func() {
		cmd.Wait()
		t.mu.Lock()
		code := cmd.ProcessState.ExitCode()
		t.exitCode = &code
		t.mu.Unlock()
		close(t.done)
	}()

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

	t.mu.Lock()
	output := t.output.String()
	exitCode := t.exitCode
	t.mu.Unlock()

	return &acp.TerminalOutputResponse{
		Output:   output,
		ExitCode: exitCode,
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
	case <-t.done:
	case <-time.After(timeout):
		return nil, fmt.Errorf("timeout waiting for terminal")
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	t.mu.Lock()
	output := t.output.String()
	exitCode := 0
	if t.exitCode != nil {
		exitCode = *t.exitCode
	}
	t.mu.Unlock()

	return &acp.TerminalWaitForExitResponse{
		Output:   output,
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

	if t.cmd.Process != nil {
		t.cmd.Process.Kill()
	}

	return &acp.TerminalKillResponse{}, nil
}

func (h *Handlers) handleTerminalRelease(ctx context.Context, params json.RawMessage) (any, error) {
	var req acp.TerminalReleaseRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}

	h.terminalsMu.Lock()
	delete(h.terminals, req.TerminalID)
	h.terminalsMu.Unlock()

	return &acp.TerminalReleaseResponse{}, nil
}
