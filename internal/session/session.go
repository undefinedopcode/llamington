// Package session manages ACP sessions.
package session

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/memory"
	"github.com/undefinedopcode/ollama-acp/internal/rag"
)

// Session represents an active ACP session.
type Session struct {
	ID                  string
	CWD                 string
	MCPServers          []acp.MCPServer
	ClientCaps          *acp.ClientCapabilities
	HiddenTools         []string                   // Tools to hide from the LLM
	AllowedTools        []string                   // If non-empty, only these tools are advertised
	MaxTurns            int                        // Maximum agent turns per prompt
	AllowedBashPrefixes []string                   // Bash command prefixes to auto-approve
	AutoMode            *acp.SessionAutoModeConfig   // LLM risk-assessment config for bash
	VisionProxy         *acp.SessionVisionProxyConfig // Image-captioning fallback config
	CreatedAt           time.Time

	// SubagentDepth is the nesting depth of this session as a subagent (0 for a
	// top-level session). It is injected into the prompt context so the session's
	// subagent tool can read and enforce MaxSubagentDepth.
	SubagentDepth int

	// ExtraToolsTag is an opaque key for looking up in-process tool closures
	// (agent.Tool with Handler funcs) that can't cross the JSON-RPC boundary.
	// The bridge's SetupSession uses it to find and append extra tools (e.g.
	// the workflow engine's submit_result validator) after the allowlist
	// filter. Empty = no extra tools. Workflow-only.
	ExtraToolsTag string

	// Skills are loaded into the session's system prompt at setup.
	Skills []string

	// Agent instance for this session
	agent      *agent.Agent
	mcpManager *agent.MCPManager

	// Per-session retrieval/memory managers, owned here (not by the bridge) so
	// their lifecycle is tied to the session. ragManager is read-only knowledge;
	// memoryManager is a persistent store that must be closed on session close.
	ragManager    *rag.Manager
	memoryManager *memory.Manager

	// Cancellation
	ctx    context.Context
	cancel context.CancelFunc

	// state closers are session-scoped resources (e.g. the session-tool bridge
	// listener) registered via TrackCloser and closed on Close(), after the
	// session context is cancelled.
	closers []io.Closer

	// State
	mu           sync.RWMutex
	activePrompt bool
	promptCancel context.CancelFunc // Cancel function for current prompt

	// queue serializes prompt delivery: at most one turn runs at a time, the
	// rest FIFO-queue. User prompts always queue; cron prompts apply their
	// collision policy. maxDepth caps the queue (0 = unlimited). Set in
	// NewSession from the caller-provided cap; 0 keeps the legacy
	// unbounded-queue behaviour.
	queue *promptQueue
}

// NewSession creates a new session.
func NewSession(id string, cwd string, mcpServers []acp.MCPServer, clientCaps *acp.ClientCapabilities, hiddenTools []string, maxTurns int, allowedBashPrefixes []string, autoMode *acp.SessionAutoModeConfig, visionProxy *acp.SessionVisionProxyConfig, subagentDepth int) *Session {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{
		ID:                  id,
		CWD:                 cwd,
		MCPServers:          mcpServers,
		ClientCaps:           clientCaps,
		HiddenTools:         hiddenTools,
		MaxTurns:            maxTurns,
		AllowedBashPrefixes: allowedBashPrefixes,
		AutoMode:            autoMode,
		VisionProxy:         visionProxy,
		SubagentDepth:       subagentDepth,
		CreatedAt:           time.Now(),
		ctx:                 ctx,
		cancel:              cancel,
	}
	s.queue = newPromptQueue(s, 0)
	return s
}

// SetMaxQueueDepth sets the per-session prompt queue depth cap (number of
// prompts that may be queued while a turn is active). 0 = unlimited. It must
// be called before the first prompt is enqueued. The engine sets this from
// the cron config when a session is created.
func (s *Session) SetMaxQueueDepth(n int) {
	s.queue.maxDepth = n
}

// SetAgent sets the Agent instance for this session.
func (s *Session) SetAgent(a *agent.Agent, mcpMgr *agent.MCPManager) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agent = a
	s.mcpManager = mcpMgr
}

// Agent returns the Agent instance.
func (s *Session) Agent() *agent.Agent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.agent
}

// SetRAGManager stores the session's RAG manager.
func (s *Session) SetRAGManager(m *rag.Manager) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ragManager = m
}

// RAGManager returns the session's RAG manager, or nil if RAG is not configured.
func (s *Session) RAGManager() *rag.Manager {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ragManager
}

// SetMemoryManager stores the session's memory manager.
func (s *Session) SetMemoryManager(m *memory.Manager) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.memoryManager = m
}

// MemoryManager returns the session's memory manager, or nil if memory is not
// configured.
func (s *Session) MemoryManager() *memory.Manager {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.memoryManager
}

// Context returns the session's context.
func (s *Session) Context() context.Context {
	return s.ctx
}

// Cancel cancels the current prompt, if any.
func (s *Session) Cancel() {
	s.mu.RLock()
	cancel := s.promptCancel
	s.mu.RUnlock()
	if cancel != nil {
		cancel()
	}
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

// TrackCloser registers a session-scoped resource to be closed by Close.
// Used by the bridge for listeners it starts after the agent is built (the
// session-tool bridge socket), whose lifetime must not exceed the session.
func (s *Session) TrackCloser(c io.Closer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closers = append(s.closers, c)
}

// Close cleans up session resources.
func (s *Session) Close() error {
	s.cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	// Close tracked session-scoped resources first (they may still be serving
	// subprocesses that would keep the session's socket files alive).
	for _, c := range s.closers {
		c.Close()
	}
	s.closers = nil
	// Close the persistent memory store (rag.Manager holds no OS resources and
	// has no Close). Previously this was the bridge's responsibility via a
	// CleanupSession path that was never wired to the close path, so memory
	// stores leaked; owning the manager here ties its close to session close.
	if s.memoryManager != nil {
		s.memoryManager.Close()
	}
	if s.mcpManager != nil {
		s.mcpManager.Close()
	}
	if s.agent != nil {
		return s.agent.Close()
	}
	return nil
}

// PromptCallbacks defines callbacks for prompt processing.
type PromptCallbacks struct {
	OnToolCall     func(name, args string)
	OnToolResult   func(name, args, result, display string, isError bool)
	OnChunk        func(chunk string)
	OnToolApproval func(toolName, toolArgs string) (approved bool, reason string, err error)
	OnCompacted    func(summary string, tokensBefore, tokensAfter int)

	// OnDone, when non-nil, is invoked once after the prompt's turn completes
	// (whether it succeeded, failed, or was cancelled), carrying the stop
	// reason and any error. It lets async prompt initiators (the cron/fire
	// path, workflow notifications, background subagents) run post-completion
	// work — most importantly sending the agent_message finalize marker to
	// the client so the UI flushes the streaming buffer into a permanent
	// message. The synchronous user-prompt path leaves this nil and sends
	// the finalize marker itself (see core/handlers.go).
	OnDone func(stopReason acp.StopReason, err error)
}

// Prompt processes a user prompt through the Agent.
func (s *Session) Prompt(ctx context.Context, text string, images []agent.ImageContent, callbacks PromptCallbacks) (string, acp.StopReason, error) {
	s.SetActivePrompt(true)
	defer s.SetActivePrompt(false)

	// Create cancellable context for this prompt
	promptCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Stamp the session's subagent nesting depth onto the prompt context so
	// the subagent tool (which runs under this ctx) can read and enforce
	// MaxSubagentDepth. Top-level sessions have depth 0 (no value set), which
	// agent.SubagentDepth treats as 0.
	promptCtx = agent.WithSubagentDepth(promptCtx, s.SubagentDepth)

	// Store cancel function so Cancel() can abort this prompt
	s.mu.Lock()
	s.promptCancel = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.promptCancel = nil
		s.mu.Unlock()
	}()

	a := s.Agent()
	if a == nil {
		return "", acp.StopReasonRefusal, errors.New("session has no agent (setup failed or provider unreachable)")
	}

	// Convert callbacks
	agentCallbacks := &agent.AgentCallbacks{}
	if callbacks.OnChunk != nil {
		agentCallbacks.OnChunk = callbacks.OnChunk
	}
	if callbacks.OnToolCall != nil {
		agentCallbacks.OnToolCall = func(call agent.ToolCall) {
			callbacks.OnToolCall(call.Name, string(call.Args))
		}
	}
	if callbacks.OnToolResult != nil {
		agentCallbacks.OnToolResult = func(call agent.ToolCall, result, display string, isError bool) {
			callbacks.OnToolResult(call.Name, string(call.Args), result, display, isError)
		}
	}
	if callbacks.OnToolApproval != nil {
		agentCallbacks.OnApproval = func(call agent.ToolCall) (bool, string, error) {
			return callbacks.OnToolApproval(call.Name, string(call.Args))
		}
	}

	// Log context truncation events
	agentCallbacks.OnContextTruncated = func(result agent.TruncateResult) {
		slog.Info("context truncated",
			"removed", result.Removed,
			"kept", result.Kept,
			"tokens_before", result.TokensBefore,
			"tokens_after", result.TokensAfter,
			"summary", result.Summary,
		)
	}

	if callbacks.OnCompacted != nil {
		agentCallbacks.OnCompacted = callbacks.OnCompacted
	}

	response, err := a.Run(promptCtx, text, images, agentCallbacks)

	if err != nil {
		if promptCtx.Err() != nil {
			return "", acp.StopReasonCancelled, nil
		}
		// Hitting the turn cap is an expected terminal state, not a failure:
		// report it with the dedicated stop reason (so the UI can say so) and
		// keep whatever partial content was produced.
		if errors.Is(err, agent.ErrMaxTurnsExceeded) {
			return response, acp.StopReasonMaxTurnRequests, nil
		}
		return "", acp.StopReasonRefusal, err
	}

	return response, acp.StopReasonEndTurn, nil
}
// RunQueuedPrompt enqueues a user-initiated prompt and blocks until it runs and
// returns the result. It serializes through the per-session prompt queue so a
// prompt that arrives while another turn is active waits its turn instead of
// clobbering the active promptCancel. This is the path the prompt RPC handler
// uses; it preserves the existing blocking RPC semantics while making the
// session safe for concurrent (user + cron) callers.
func (s *Session) RunQueuedPrompt(ctx context.Context, text string, images []agent.ImageContent, callbacks PromptCallbacks) (string, acp.StopReason, error) {
	return s.queue.enqueueUser(ctx, text, images, callbacks)
}

// EnqueueCronPrompt applies the cron collision policy and, if accepted,
// enqueues a cron-fired prompt to run as the next turn. It is non-blocking:
// the fired turn runs asynchronously and streams its result through cb (the
// same callbacks a user turn uses). Returns the policy decision: "queued",
// "skipped", or "interrupted".
func (s *Session) EnqueueCronPrompt(ctx context.Context, text, policy string, callbacks PromptCallbacks) string {
	return s.queue.enqueueCron(ctx, text, policy, callbacks)
}
