// Package session manages ACP sessions.
package session

import (
	"context"
	"sync"
	"time"

	"github.com/aprilzxd/ollama-acp/internal/acp"
	"github.com/mark3labs/mcphost/sdk"
)

// Session represents an active ACP session.
type Session struct {
	ID         string
	CWD        string
	MCPServers []acp.MCPServer
	ClientCaps *acp.ClientCapabilities
	CreatedAt  time.Time

	// MCPHost instance for this session
	host *sdk.MCPHost

	// Cancellation
	ctx    context.Context
	cancel context.CancelFunc

	// State
	mu           sync.RWMutex
	activePrompt bool
}

// NewSession creates a new session.
func NewSession(id string, cwd string, mcpServers []acp.MCPServer, clientCaps *acp.ClientCapabilities) *Session {
	ctx, cancel := context.WithCancel(context.Background())
	return &Session{
		ID:         id,
		CWD:        cwd,
		MCPServers: mcpServers,
		ClientCaps: clientCaps,
		CreatedAt:  time.Now(),
		ctx:        ctx,
		cancel:     cancel,
	}
}

// SetHost sets the MCPHost instance for this session.
func (s *Session) SetHost(host *sdk.MCPHost) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.host = host
}

// Host returns the MCPHost instance.
func (s *Session) Host() *sdk.MCPHost {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.host
}

// Context returns the session's context.
func (s *Session) Context() context.Context {
	return s.ctx
}

// Cancel cancels the session, aborting any active operations.
func (s *Session) Cancel() {
	s.cancel()
}

// IsActivePrompt returns true if a prompt is currently being processed.
func (s *Session) IsActivePrompt() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.activePrompt
}

// SetActivePrompt sets whether a prompt is active.
func (s *Session) SetActivePrompt(active bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activePrompt = active
}

// Close cleans up session resources.
func (s *Session) Close() error {
	s.cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.host != nil {
		return s.host.Close()
	}
	return nil
}

// PromptCallbacks defines callbacks for prompt processing.
type PromptCallbacks struct {
	OnToolCall     func(name, args string)
	OnToolResult   func(name, args, result string, isError bool)
	OnChunk        func(chunk string)
	OnToolApproval func(toolName, toolArgs string) (bool, error)
}

// Prompt processes a user prompt through MCPHost.
func (s *Session) Prompt(ctx context.Context, text string, callbacks PromptCallbacks) (string, acp.StopReason, error) {
	s.SetActivePrompt(true)
	defer s.SetActivePrompt(false)

	// Merge session context with request context
	promptCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Also cancel if session is cancelled
	go func() {
		select {
		case <-s.ctx.Done():
			cancel()
		case <-promptCtx.Done():
		}
	}()

	host := s.Host()
	if host == nil {
		return "", acp.StopReasonRefusal, nil
	}

	response, err := host.PromptWithCallbacks(
		promptCtx,
		text,
		callbacks.OnToolCall,
		callbacks.OnToolResult,
		callbacks.OnChunk,
		callbacks.OnToolApproval,
	)

	if err != nil {
		if promptCtx.Err() != nil {
			return "", acp.StopReasonCancelled, nil
		}
		return "", acp.StopReasonRefusal, err
	}

	return response, acp.StopReasonEndTurn, nil
}
