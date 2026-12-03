package mcpserver

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/undefinedopcode/ollama-acp/internal/bridge"
)

// subagentRunner adapts a SessionRegistry to bridge.SubagentRunner. It exists
// in mcpserver (not bridge) because building the registry transitively pulls in
// llamington→core→bridge, which would form an import cycle if the bridge
// imported mcpserver directly. The composition root (cmd/llamington or
// core.Engine.Bind) constructs the registry, wraps it here, and injects the
// adapter into the bridge.
type subagentRunner struct {
	registry *SessionRegistry
}

// NewSubagentRunner returns a bridge.SubagentRunner backed by the given
// SessionRegistry. Each Run creates a child in-process session, runs one prompt
// to completion, streams progress, and tears the session down — the same path
// the stdio MCP `prompt`/`prompt_stream` tools use, minus the MCP skin.
func NewSubagentRunner(registry *SessionRegistry) bridge.SubagentRunner {
	return &subagentRunner{registry: registry}
}

// Run implements bridge.SubagentRunner.
func (r *subagentRunner) Run(ctx context.Context, req bridge.SubagentRequest) (*bridge.SubagentResult, error) {
	if r.registry == nil {
		return nil, fmt.Errorf("subagent runner has no session registry")
	}

	id := req.Prompt // registry keys by the caller-supplied id; uniqueness handled below
	// Use a fresh UUID so concurrent/sequential subagent calls never collide.
	id = newSubagentID()

	// Register extra in-process tools (e.g. the workflow engine's submit_result
	// validator) under a UUID tag. The tag travels through the JSON-RPC session
	// creation path as a plain string; bridge.SetupSession looks the tools up
	// by tag and appends them after the allowlist filter. The actual agent.Tool
	// closures can't cross JSON-RPC, so they travel out-of-band via this
	// process-local registry. Clean up after the session is torn down.
	var extraToolsTag string
	if len(req.ExtraTools) > 0 {
		extraToolsTag = "extra-" + uuid.New().String()
		RegisterExtraTools(extraToolsTag, req.ExtraTools)
	}
	defer func() {
		if extraToolsTag != "" {
			UnregisterExtraTools(extraToolsTag)
		}
	}()

	createReq := CreateSessionRequest{
		CWD:            req.CWD,
		Model:          req.Model,
		AllowedTools:   req.AllowedTools,
		MaxTurns:       req.MaxTurns,
		MCPServers:     req.MCPServers,
		SubagentDepth:  req.SubagentDepth,
		ExtraToolsTag:  extraToolsTag,
		Skills:         req.Skills,
	}
	ms, err := r.registry.Create(ctx, id, createReq)
	if err != nil {
		return nil, fmt.Errorf("create subagent session: %w", err)
	}
	defer r.registry.Close(id)

	// Forward recorder events to the bridge progress sink, when provided. This
	// mirrors the prompt_stream tool's onProgress wiring.
	if req.Progress != nil {
		ms.progressMu.Lock()
		ms.onProgress = func(ev ProgressEvent) {
			req.Progress(bridge.SubagentEvent{
				Type:       ev.Type,
				Text:       ev.Text,
				ToolCallID: ev.ToolCallID,
				ToolName:   ev.ToolName,
				ToolKind:    ev.ToolKind,
				Status:     ev.Status,
			})
		}
		ms.progressMu.Unlock()
		defer func() {
			ms.progressMu.Lock()
			ms.onProgress = nil
			ms.progressMu.Unlock()
		}()
	}

	// Apply an optional system-prompt override BEFORE running the prompt so a
	// single-shot subagent actually sees it. The child engine builds a default
	// system prompt from its CWD/tools; the override replaces it wholesale when
	// provided. Empty leaves the default in place.
	if req.SystemPrompt != "" {
		if err := ms.client.SetSystemPrompt(ctx, ms.acpID, req.SystemPrompt); err != nil {
			return nil, fmt.Errorf("set subagent system prompt: %w", err)
		}
	}

	pr := ms.Prompt(ctx, req.Prompt)

	res := &bridge.SubagentResult{
		StopReason:   pr.StopReason,
		AssistantText: pr.AssistantText,
		Summary:      pr.Summary,
		Error:        pr.Error,
	}
	for _, tc := range pr.ToolCalls {
		res.ToolCalls = append(res.ToolCalls, bridge.SubagentToolCall{
			ID:      tc.ID,
			Name:    tc.Name,
			Kind:    tc.Kind,
			Title:   tc.Title,
			Args:    tc.Args,
			Result:  tc.Result,
			Summary: tc.Summary,
			IsError: tc.IsError,
			Status:  tc.Status,
		})
	}
	for _, fe := range pr.FileEdits {
		res.FileEdits = append(res.FileEdits, bridge.SubagentFileEdit{
			Tool:    fe.Tool,
			Path:    fe.Path,
			DestPath: fe.DestPath,
			Op:      fe.Op,
			IsError: fe.IsError,
		})
	}
	return res, nil
}

// newSubagentID returns a fresh registry key for a subagent session. It uses a
// UUID so concurrent invocations never collide.
func newSubagentID() string {
	return "subagent-" + uuid.New().String()
}