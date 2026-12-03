package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// DefaultToolCallTimeout is the per-tool-call timeout applied by the agent loop
// unless overridden with WithToolCallTimeout. It is deliberately generous:
// most tool calls finish in well under a second, and the only role of the
// timeout is to keep one hung MCP tool from stalling the whole loop until the
// session is cancelled (TOOL-8).
const DefaultToolCallTimeout = 5 * time.Minute

// ToolResultError is an error a tool Handler may return to indicate that its
// wrapped Text is already the complete, model-facing error message and must be
// surfaced verbatim (with the error flag set) rather than run through the
// generic "Error: %v" formatting. This prevents the triple-prefixed
// "Error: tool error: [ERROR] ..." that MCP IsError results previously produced
// (TOOL-8).
type ToolResultError struct {
	Text string
}

func (e *ToolResultError) Error() string { return e.Text }

// defaultTimeoutExempt reports whether a tool manages its own execution timeout
// and should therefore be exempt from the agent's per-call timeout. The
// bash/terminal tools accept a timeout_ms argument and run user commands that
// may legitimately run for many minutes, so a fixed agent-side cap would kill
// legitimate long-running work.
func defaultTimeoutExempt(name string) bool {
	// bash/terminal manage their own timeout via a timeout_ms argument. The
	// subagent tool runs a full child agent session whose duration is governed by
	// the child's max_turns and prompt; subjecting it to the parent's per-call
	// deadline would starve nested subagents, whose budget is the parent's
	// remaining time. It manages its own execution time.
	return name == "bash" || strings.Contains(name, "terminal") || name == "subagent"
}

// IsToolTimeoutExempt reports whether name is exempt from the agent's per-call
// tool timeout by the default predicate. It is exported for tests asserting the
// subagent tool's exemption.
func IsToolTimeoutExempt(name string) bool { return defaultTimeoutExempt(name) }

// ErrMaxTurnsExceeded is returned (wrapped) by Run/RunStreaming when the agent
// loop hits the configured turn limit before the model finished. Callers can
// detect it with errors.Is to distinguish a turn-cap stop from a genuine
// refusal or other failure.
var ErrMaxTurnsExceeded = errors.New("max turns exceeded")

// RAGQueryFunc is a function that queries RAG for relevant context.
type RAGQueryFunc func(ctx context.Context, prompt string, topK int) string

// MemoryRecallFunc retrieves persisted memories relevant to a prompt. It
// returns formatted memory text (empty if none), mirroring RAGQueryFunc so the
// agent package stays free of a memory package dependency.
type MemoryRecallFunc func(ctx context.Context, prompt string, topK int) string

// PromptHintFunc returns text to put in front of a user prompt (empty for
// none): short hints such as which skills look relevant to it.
type PromptHintFunc func(ctx context.Context, prompt string) string

// WithPromptHints installs a hint function run on each prompt. Its output is
// baked into the stored user message like RAG context and memories.
func WithPromptHints(f PromptHintFunc) Option {
	return func(a *Agent) { a.promptHints = f }
}

// Agent orchestrates the LLM conversation loop.
type Agent struct {
	provider            Provider
	model               string
	systemPrompt        string
	promptSuffix        string         // Appended to the system prompt (active skills); see SetSystemPromptSuffix
	promptHints         PromptHintFunc // Optional per-prompt hints (relevant skills)
	tools               []Tool
	messages            []Message
	maxTurns            int               // Maximum agent turns (0 = unlimited)
	numCtx              int               // Context size for Ollama
	contextManager      *ContextManager   // Manages token counting and truncation
	maxToolResult       int               // Max tokens for tool results (0 = no limit)
	ragQuery            RAGQueryFunc      // Optional RAG query function
	ragMaxK             int               // Max fragments for RAG queries
	memoryRecall        MemoryRecallFunc  // Optional auto memory recall function
	memoryMaxK          int               // Max memories for auto recall
	memoryRecallEnabled bool              // Whether auto recall is active (toggleable at runtime)
	visionCaptioner     VisionCaptioner   // Optional image→text captioner for non-vision models
	cacheStats          CacheStats        // Cache performance metrics
	toolCallTimeout     time.Duration     // Per-tool-call timeout (0 = disabled)
	timeoutExempt       func(string) bool // Tools exempt from the per-call timeout
}

// CacheStats tracks prompt caching performance (Anthropic and Ollama).
type CacheStats struct {
	TotalRequests        int  // Total API requests made
	CacheWriteTokens     int  // Tokens written to cache (cache misses)
	CacheReadTokens      int  // Tokens read from cache (cache hits)
	LastCacheWriteTokens int  // Cache write tokens from last request
	LastCacheReadTokens  int  // Cache read tokens from last request
	ProviderSupported    bool // Whether the current provider supports caching
}

// Option configures an Agent.
type Option func(*Agent)

// WithModel sets the model name.
func WithModel(model string) Option {
	return func(a *Agent) { a.model = model }
}

// WithSystemPrompt sets the system prompt.
func WithSystemPrompt(prompt string) Option {
	return func(a *Agent) { a.systemPrompt = prompt }
}

// WithTools sets the available tools.
func WithTools(tools []Tool) Option {
	return func(a *Agent) { a.tools = tools }
}

// WithMaxTurns sets the maximum number of agent turns.
func WithMaxTurns(n int) Option {
	return func(a *Agent) { a.maxTurns = n }
}

// WithNumCtx sets the context size (Ollama-specific).
func WithNumCtx(n int) Option {
	return func(a *Agent) {
		a.numCtx = n
		a.contextManager = NewContextManager(n)
	}
}

// WithMaxToolResultTokens sets the maximum tokens for tool results.
func WithMaxToolResultTokens(n int) Option {
	return func(a *Agent) { a.maxToolResult = n }
}

// WithToolCallTimeout sets the maximum time a single tool call may run before
// the agent abandons it and returns a timeout error the model can act on. A
// value <= 0 disables the per-call timeout entirely. Tools that manage their
// own timeout (bash/terminal) are exempt by default; see
// WithToolCallTimeoutExempt. Defaults to DefaultToolCallTimeout.
func WithToolCallTimeout(d time.Duration) Option {
	return func(a *Agent) { a.toolCallTimeout = d }
}

// WithToolCallTimeoutExempt overrides the predicate deciding which tools are
// exempt from the per-call timeout (because they enforce their own). Passing nil
// applies the timeout to every tool.
func WithToolCallTimeoutExempt(exempt func(name string) bool) Option {
	return func(a *Agent) { a.timeoutExempt = exempt }
}

// WithRAG sets up RAG query function for context enrichment.
func WithRAG(queryFunc RAGQueryFunc, maxK int) Option {
	return func(a *Agent) {
		a.ragQuery = queryFunc
		a.ragMaxK = maxK
	}
}

// WithMemory enables automatic memory recall. When set, the agent runs the
// recall function before each chat call (for prompts meeting the length
// threshold) and injects the result as a <memories> block alongside RAG context.
// This is opt-in auto-recall; explicit recall still happens via the memory
// tools registered separately.
func WithMemory(recallFunc MemoryRecallFunc, maxK int) Option {
	return func(a *Agent) {
		a.memoryRecall = recallFunc
		a.memoryMaxK = maxK
		a.memoryRecallEnabled = true
	}
}

// WithVisionCaptioner installs a captioner that converts image attachments to
// text for models without native vision support. The captioner runs once per
// prompt, before the user message is appended to history, replacing image bytes
// with a textual description block so a text-only model can still use image
// context. The result is baked into the stored user message (like the RAG/memory
// prefix) so it survives truncation/compaction and stays stable across loop
// iterations.
func WithVisionCaptioner(c VisionCaptioner) Option {
	return func(a *Agent) { a.visionCaptioner = c }
}

// SetAutoRecallEnabled toggles auto memory recall on or off at runtime without
// rebuilding the agent. When disabled, RunStreaming skips the per-turn recall
// query; the memory_recall tool remains available for explicit lookups. Calling
// this when memory was never configured (WithMemory not used) is a no-op.
func (a *Agent) SetAutoRecallEnabled(enabled bool) {
	a.memoryRecallEnabled = enabled
}

// AutoRecallEnabled reports whether auto memory recall is currently active.
// Returns false when memory was never configured.
func (a *Agent) AutoRecallEnabled() bool {
	return a.memoryRecallEnabled
}

// New creates a new Agent.
func New(provider Provider, opts ...Option) *Agent {
	a := &Agent{
		provider:        provider,
		maxTurns:        50,                     // Default limit
		maxToolResult:   4096,                   // Default max tool result size
		toolCallTimeout: DefaultToolCallTimeout, // Per-tool-call timeout
		timeoutExempt:   defaultTimeoutExempt,   // bash/terminal manage their own
	}
	a.cacheStats.ProviderSupported = reportsCacheStats(provider)

	for _, opt := range opts {
		opt(a)
	}
	return a
}

// Run processes a user prompt through the agent loop.
// Returns the final response and any error.
func (a *Agent) Run(ctx context.Context, prompt string, images []ImageContent, callbacks *AgentCallbacks) (string, error) {
	return a.RunStreaming(ctx, prompt, images, callbacks)
}

// RunStreaming processes a user prompt with streaming support.
func (a *Agent) RunStreaming(ctx context.Context, prompt string, images []ImageContent, callbacks *AgentCallbacks) (string, error) {
	// Add system prompt if not already present
	if sp := a.effectiveSystemPrompt(); sp != "" && (len(a.messages) == 0 || a.messages[0].Role != RoleSystem) {
		a.messages = append([]Message{{Role: RoleSystem, Content: sp}}, a.messages...)
	}

	// Query RAG for relevant context if enabled
	// Skip RAG lookup for very short prompts (e.g., "Hi", "Thanks", etc.)
	var ragContext string
	if a.ragQuery != nil && len(prompt) >= 32 {
		ragContext = a.ragQuery(ctx, prompt, a.ragMaxK)
	}

	// Auto-recall memories if enabled (opt-in, toggleable at runtime via
	// SetAutoRecallEnabled). Uses the same length gate as RAG to avoid
	// wasting a vector query on greetings/acknowledgements.
	var memoryContext string
	if a.memoryRecall != nil && a.memoryRecallEnabled && len(prompt) >= 32 {
		memoryContext = a.memoryRecall(ctx, prompt, a.memoryMaxK)
	}

	// Build the enriched user message ONCE and store it in history so every
	// loop iteration (and every future turn) sends an identical, stable
	// message. RAG context and recalled memories are prepended as distinct
	// blocks so the model can tell static knowledge apart from accumulated
	// memories. Enriching once (rather than re-prepending the prefix to the
	// last message on every loop iteration) fixes two bugs:
	//   1. The grounding used to vanish from iteration 2 onward, because the
	//      last message was then a tool result, not the user message — exactly
	//      when a small model most needs its context.
	//   2. The user message content used to differ between iterations (prefixed
	//      on turn 1, bare afterwards), which changed the history the provider
	//      saw mid-conversation and invalidated Anthropic prompt caching.
	// The prefix is baked into a.messages, so it survives truncation like any
	// user message and is never re-applied on subsequent Run calls.
	prefix := ""
	if ragContext != "" {
		prefix += "<context>\n" + ragContext + "\n</context>\n\n"
	}
	if memoryContext != "" {
		prefix += "<memories>\n" + memoryContext + "\n</memories>\n\n"
	}
	if a.promptHints != nil {
		if hint := strings.TrimSpace(a.promptHints(ctx, prompt)); hint != "" {
			prefix += hint + "\n\n"
		}
	}

	// Vision proxy: if images are present and a captioner is configured, replace
	// the image bytes with textual descriptions so a non-vision model can still
	// use image context. This mirrors the RAG/memory prefix enrichment above: the
	// description is baked into the stored user message once, so it survives
	// truncation/compaction and stays stable across loop iterations (preserving
	// prompt caching). The original image bytes are dropped from history.
	//
	// A captioning failure is surfaced as an error to the caller rather than
	// silently falling back to passing the raw images through: the proxy is only
	// installed when the main model cannot handle images, so pass-through would
	// guarantee a downstream "model does not support image input" 400 that masks
	// the real (captioner) failure. Failing loud gives the user an actionable
	// message ("vision proxy captioning failed: ...") instead.
	var effectiveImages []ImageContent
	if len(images) > 0 && a.visionCaptioner != nil {
		descs, err := a.visionCaptioner.Describe(ctx, images)
		if err != nil {
			slog.Error("vision proxy captioning failed; aborting prompt", "error", err)
			return "", fmt.Errorf("vision proxy captioning failed: %w", err)
		}
		if len(descs) > 0 {
			var b strings.Builder
			b.WriteString("<image_descriptions>\n")
			for _, d := range descs {
				fmt.Fprintf(&b, "[image %d]\n%s\n\n", d.Index+1, d.Caption)
			}
			b.WriteString("</image_descriptions>\n\n")
			prefix = b.String() + prefix
			effectiveImages = nil // bytes replaced by text
		} else {
			effectiveImages = images // nothing captioned; pass through
		}
	} else {
		effectiveImages = images
	}

	// Add user message (enriched with any RAG/memory/vision prefix).
	a.messages = append(a.messages, Message{Role: RoleUser, Content: prefix + prompt, Images: effectiveImages})

	var finalContent string
	turns := 0

	for {
		if a.maxTurns > 0 && turns >= a.maxTurns {
			return finalContent, fmt.Errorf("%w (%d)", ErrMaxTurnsExceeded, a.maxTurns)
		}
		turns++

		// Apply context management if configured
		messagesToSend := a.messages
		if a.contextManager != nil {
			truncated, result := a.contextManager.TruncateMessages(a.messages, a.tools)
			if result.WasTruncated {
				messagesToSend = truncated
				// Notify via callback
				if callbacks != nil && callbacks.OnContextTruncated != nil {
					callbacks.OnContextTruncated(result)
				}
			}
		}

		req := &ChatRequest{
			Model:    a.model,
			Messages: messagesToSend,
			Tools:    a.tools,
		}
		if a.numCtx > 0 {
			req.NumCtx = &a.numCtx
		}

		// If this provider runs its own internal tool loop (e.g. Claude Code),
		// forward the agent's tool-lifecycle callbacks so its internal tool
		// calls/results and permission prompts surface to the host UI. The
		// provider uses OnApproval to gate its internal tool execution.
		if tep, ok := a.provider.(ToolEventProvider); ok && callbacks != nil {
			tep.SetToolEventHandler(ToolEventHandler{
				OnToolCall:   callbacks.OnToolCall,
				OnToolResult: callbacks.OnToolResult,
				OnApproval:   callbacks.OnApproval,
			})
		}

		var resp *ChatResponse
		var err error

		if callbacks != nil && callbacks.OnChunk != nil {
			resp, err = a.provider.ChatStream(ctx, req, func(chunk StreamChunk) {
				if chunk.Content != "" {
					callbacks.OnChunk(chunk.Content)
				}
			})
		} else {
			resp, err = a.provider.Chat(ctx, req)
		}

		if err != nil {
			slog.Error("agent chat error", "error", err)
			return finalContent, fmt.Errorf("chat: %w", err)
		}

		slog.Debug("agent got response", "content_len", len(resp.Content), "tool_calls", len(resp.ToolCalls))

		// Track cache usage stats if available
		if resp.Usage != nil {
			a.cacheStats.TotalRequests++
			a.cacheStats.CacheWriteTokens += resp.Usage.CacheWriteTokens
			a.cacheStats.CacheReadTokens += resp.Usage.CacheReadTokens
			a.cacheStats.LastCacheWriteTokens = resp.Usage.CacheWriteTokens
			a.cacheStats.LastCacheReadTokens = resp.Usage.CacheReadTokens
			// Mark as supported if we've seen any cache activity
			if resp.Usage.CacheWriteTokens > 0 || resp.Usage.CacheReadTokens > 0 {
				a.cacheStats.ProviderSupported = true
			}
		}

		// Build assistant message
		assistantMsg := Message{
			Role:      RoleAssistant,
			Content:   resp.Content,
			ToolCalls: resp.ToolCalls,
		}
		a.messages = append(a.messages, assistantMsg)

		// If no tool calls, we're done
		if len(resp.ToolCalls) == 0 {
			finalContent = resp.Content
			break
		}

		// Execute the batch of tool calls (concurrently when every call is a
		// read-like kind; see runToolCalls).
		if err := a.runToolCalls(ctx, resp.ToolCalls, callbacks); err != nil {
			return finalContent, err
		}

		// Auto-compact if context is getting full
		if a.shouldAutoCompact() {
			beforeInfo := a.ContextInfo()
			summary, err := a.CompactWithLLM(ctx)
			if err != nil {
				slog.Warn("auto-compact failed, will rely on TruncateMessages", "error", err)
			} else if summary != "" {
				afterInfo := a.ContextInfo()
				if callbacks != nil && callbacks.OnCompacted != nil {
					callbacks.OnCompacted(summary, beforeInfo.EstimatedTokens, afterInfo.EstimatedTokens)
				}
			}
		}

		// Continue loop to get model's response to tool results
	}

	return finalContent, nil
}

// executeTool runs a tool and returns the model-facing result, an optional
// display-only payload (empty for tools that produce none), and whether the
// call errored. The display payload is delivered to the TUI but is never
// appended to the model's message history (see the displaySink side channel).
func (a *Agent) executeTool(ctx context.Context, call ToolCall) (result string, display string, isError bool) {
	// Find the tool
	var tool *Tool
	for i := range a.tools {
		if a.tools[i].Name == call.Name {
			tool = &a.tools[i]
			break
		}
	}

	if tool == nil {
		return fmt.Sprintf("Tool not found: %s", call.Name), "", true
	}

	if tool.Handler == nil {
		return fmt.Sprintf("Tool has no handler: %s", call.Name), "", true
	}

	// Parse arguments
	var args map[string]any
	if len(call.Args) > 0 {
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return fmt.Sprintf("Invalid arguments: %v", err), "", true
		}
	}

	// Install a per-call display side channel so in-process tool handlers can
	// report display-only output for this call without it entering model
	// context.
	ctx, sink := withDisplaySink(ctx)

	// Apply a per-call timeout unless the tool manages its own (bash/terminal).
	// This keeps one hung MCP tool from stalling the whole loop until the
	// session is cancelled (TOOL-8).
	callCtx := ctx
	if a.toolCallTimeout > 0 && (a.timeoutExempt == nil || !a.timeoutExempt(call.Name)) {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, a.toolCallTimeout)
		defer cancel()
	}

	// Execute
	res, err := tool.Handler(callCtx, args)
	if err != nil {
		// Distinguish our per-call timeout from a parent cancel: a cancelled
		// parent surfaces as context.Canceled on callCtx, whereas our own
		// deadline surfaces as context.DeadlineExceeded.
		if callCtx != ctx && callCtx.Err() == context.DeadlineExceeded {
			return toolTimeoutMessage(call.Name, a.toolCallTimeout), "", true
		}
		// A tool may hand back a fully-formed, model-facing error message that
		// should be surfaced verbatim (e.g. an MCP IsError result) rather than
		// re-wrapped with the generic "Error: " prefix.
		var tre *ToolResultError
		if errors.As(err, &tre) {
			return tre.Text, sink.payload, true
		}
		return fmt.Sprintf("Error: %v", err), sink.payload, true
	}

	return res, sink.payload, false
}

// toolTimeoutMessage builds a clear, actionable message the model can respond to
// after a tool call exceeds the per-call timeout.
func toolTimeoutMessage(name string, d time.Duration) string {
	return fmt.Sprintf("[ERROR] Tool %q timed out after %s. It did not return in time and may be hung or overloaded. Try a narrower request; for long-running shell work use the bash tool's timeout_ms parameter.", name, d)
}

// Messages returns the current message history.
func (a *Agent) Messages() []Message {
	return a.messages
}

// Model returns the current model name.
func (a *Agent) Model() string {
	return a.model
}

// Provider returns the agent's underlying provider (e.g. to inspect the
// concrete type or its provider-specific configuration after a SwitchModel).
func (a *Agent) Provider() Provider {
	return a.provider
}

// SetModel changes the model (preserves conversation history).
func (a *Agent) SetModel(model string) {
	a.model = model
}

// SetProvider swaps the underlying provider, re-checking whether the new
// provider supports prompt caching (currently only Anthropic) and resetting
// the cache statistics. Conversation history and tools are preserved. Used by
// the bridge's SwitchModel to move an existing session to a different provider
// (e.g. Ollama → OpenAI) without rebuilding the agent from scratch.
func (a *Agent) SetProvider(provider Provider) {
	a.provider = provider
	a.cacheStats = CacheStats{ProviderSupported: reportsCacheStats(provider)}
}

// reportsCacheStats reports whether provider returns prompt-cache token counts
// in its usage (Anthropic's cache_*_input_tokens, Ollama's
// prompt_eval_cached_count).
func reportsCacheStats(provider Provider) bool {
	switch provider.(type) {
	case *AnthropicProvider, *OllamaProvider:
		return true
	}
	return false
}

// Tools returns the agent's tool set — the slice handed to WithTools, with any
// handler wrappers applied. Callers treat it as read-only. Used by the bridge
// to re-derive the tool surface after a SwitchModel onto a provider that
// exposes the tools out-of-process (Claude Code's session-tool bridge).
func (a *Agent) Tools() []Tool {
	return a.tools
}

// SetNumCtx updates the context window size (in tokens) and rebuilds the
// context manager. Used by the bridge's SwitchModel to apply a different
// model's context size to an existing agent.
func (a *Agent) SetNumCtx(n int) {
	a.numCtx = n
	a.contextManager = NewContextManager(n)
}

// SystemPrompt returns the current system prompt.
func (a *Agent) SystemPrompt() string {
	return a.systemPrompt
}

// SetSystemPrompt updates the system prompt.
// Also updates the system message in history if present.
func (a *Agent) SetSystemPrompt(prompt string) {
	a.systemPrompt = prompt
	a.syncSystemMessage()
}

// SetSystemPromptSuffix sets text kept after the system prompt, such as the
// instructions of the skills loaded in this session. It lives in the system
// message, so compaction and truncation never drop it, and it survives
// SetSystemPrompt replacing the base prompt.
func (a *Agent) SetSystemPromptSuffix(suffix string) {
	a.promptSuffix = suffix
	a.syncSystemMessage()
}

// effectiveSystemPrompt is the system prompt with its suffix.
func (a *Agent) effectiveSystemPrompt() string {
	switch {
	case a.promptSuffix == "":
		return a.systemPrompt
	case a.systemPrompt == "":
		return a.promptSuffix
	}
	return a.systemPrompt + "\n\n" + a.promptSuffix
}

// syncSystemMessage brings the system message in history up to date, adding
// one if there is history without it.
func (a *Agent) syncSystemMessage() {
	sp := a.effectiveSystemPrompt()
	if len(a.messages) > 0 && a.messages[0].Role == RoleSystem {
		if sp == "" {
			a.messages = a.messages[1:]
		} else {
			a.messages[0].Content = sp
		}
		return
	}
	if sp != "" && len(a.messages) > 0 {
		a.messages = append([]Message{{Role: RoleSystem, Content: sp}}, a.messages...)
	}
}

// ClearMessages clears the message history.
func (a *Agent) ClearMessages() {
	a.messages = nil
}

// AddMessage appends a message to the history.
func (a *Agent) AddMessage(msg Message) {
	a.messages = append(a.messages, msg)
}

// RestoreHistory replaces the message history with the given messages.
// Preserves the system prompt if present.
func (a *Agent) RestoreHistory(messages []Message) {
	// Keep system prompt if we have one
	if sp := a.effectiveSystemPrompt(); sp != "" {
		a.messages = []Message{{Role: RoleSystem, Content: sp}}
		a.messages = append(a.messages, messages...)
	} else {
		a.messages = messages
	}
}

// ContextInfo contains information about context usage.
type ContextInfo struct {
	EstimatedTokens int
	MaxTokens       int
	MessageCount    int
}

// ContextInfo returns information about current context usage.
func (a *Agent) ContextInfo() ContextInfo {
	info := ContextInfo{
		MessageCount: len(a.messages),
		MaxTokens:    a.numCtx,
	}

	if a.contextManager != nil {
		info.EstimatedTokens = a.contextManager.TotalTokens(a.messages, a.tools)
	} else {
		// Rough estimate: 4 chars per token
		total := 0
		for _, msg := range a.messages {
			total += len(msg.Content) / 4
		}
		info.EstimatedTokens = total
	}

	if info.MaxTokens == 0 {
		info.MaxTokens = 32768 // Default assumption
	}

	return info
}

// shouldAutoCompact returns true if context is filling up and should be compacted.
// Uses 70% threshold, below the 75% TruncateMessages threshold, so LLM compaction fires first.
func (a *Agent) shouldAutoCompact() bool {
	if a.contextManager == nil || a.numCtx == 0 {
		return false
	}
	if len(a.messages) < 10 {
		return false
	}
	tokens := a.contextManager.TotalTokens(a.messages, a.tools)
	return float64(tokens) > float64(a.numCtx)*0.70
}

// CompactWithLLM uses the model itself to summarize old messages.
// Returns the summary text, or empty string if nothing was compacted.
func (a *Agent) CompactWithLLM(ctx context.Context) (string, error) {
	if len(a.messages) < 8 {
		return "", nil
	}

	// Separate system prompt
	var systemMsg *Message
	workingMessages := a.messages
	if len(a.messages) > 0 && a.messages[0].Role == RoleSystem {
		systemMsg = &a.messages[0]
		workingMessages = a.messages[1:]
	}

	if len(workingMessages) < 6 {
		return "", nil
	}

	// Determine which messages to keep (recent) vs summarize (old)
	keepCount := a.findKeepBoundary(workingMessages)
	if keepCount >= len(workingMessages) {
		return "", nil // Nothing to summarize
	}

	toSummarize := workingMessages[:len(workingMessages)-keepCount]
	toKeep := workingMessages[len(workingMessages)-keepCount:]

	if len(toSummarize) == 0 {
		return "", nil
	}

	// Build the compaction prompt
	compactionPrompt := a.buildCompactionPrompt(toSummarize)

	// Call the LLM to summarize (no tools, no streaming)
	req := &ChatRequest{
		Model: a.model,
		Messages: []Message{
			{
				Role:    RoleUser,
				Content: compactionPrompt,
			},
		},
	}
	if a.numCtx > 0 {
		req.NumCtx = &a.numCtx
	}

	resp, err := a.provider.Chat(ctx, req)
	if err != nil {
		return "", fmt.Errorf("compaction LLM call: %w", err)
	}

	summary := strings.TrimSpace(resp.Content)
	if summary == "" {
		return "", fmt.Errorf("compaction returned empty summary")
	}

	// Build new message list: system + summary (as user) + ack (as assistant) + kept messages
	var newMessages []Message
	if systemMsg != nil {
		newMessages = append(newMessages, *systemMsg)
	}

	newMessages = append(newMessages, Message{
		Role:    RoleUser,
		Content: "[Conversation summary]\n" + summary + "\n\n[Continue from here. The above is a summary of our earlier conversation.]",
	})
	newMessages = append(newMessages, Message{
		Role:    RoleAssistant,
		Content: "Understood, I have the context from our earlier conversation. I'll continue from here.",
	})
	newMessages = append(newMessages, toKeep...)

	a.messages = newMessages
	return summary, nil
}

// findKeepBoundary determines how many messages to keep from the end.
// Walks backwards keeping complete tool call chains, at least 6 messages,
// up to ~30% of context tokens.
func (a *Agent) findKeepBoundary(messages []Message) int {
	if len(messages) <= 6 {
		return len(messages)
	}

	targetTokens := 0
	if a.contextManager != nil && a.numCtx > 0 {
		targetTokens = int(float64(a.numCtx) * 0.30)
	}

	kept := 0
	keptTokens := 0

	for i := len(messages) - 1; i >= 0; i-- {
		msg := messages[i]
		msgTokens := 0
		if a.contextManager != nil {
			msgTokens = a.contextManager.EstimateMessageTokens(msg)
		} else {
			msgTokens = len(msg.Content) / 4
		}

		// If this is a tool result, include back to the assistant that triggered it
		if msg.Role == RoleTool && i > 0 {
			chainStart := i
			for j := i - 1; j >= 0; j-- {
				if messages[j].Role == RoleAssistant && len(messages[j].ToolCalls) > 0 {
					chainStart = j
					break
				}
				if messages[j].Role == RoleUser {
					break
				}
			}
			// Count tokens for the whole chain
			chainTokens := 0
			for k := chainStart; k <= i; k++ {
				if a.contextManager != nil {
					chainTokens += a.contextManager.EstimateMessageTokens(messages[k])
				} else {
					chainTokens += len(messages[k].Content) / 4
				}
			}
			kept += (i - chainStart + 1)
			keptTokens += chainTokens
			i = chainStart // Loop will decrement to chainStart-1
		} else {
			kept++
			keptTokens += msgTokens
		}

		// Stop once we've kept enough
		if kept >= 6 && targetTokens > 0 && keptTokens >= targetTokens {
			break
		}
	}

	if kept > len(messages) {
		return len(messages)
	}
	return kept
}

// buildCompactionPrompt formats messages for the summarizer LLM.
func (a *Agent) buildCompactionPrompt(messages []Message) string {
	var sb strings.Builder
	sb.WriteString("Summarize the following conversation between a user and an AI coding assistant. ")
	sb.WriteString("Produce a structured summary with these sections:\n\n")
	sb.WriteString("1. **Topics discussed**: What subjects were covered\n")
	sb.WriteString("2. **Files modified**: List any files that were created, edited, or read\n")
	sb.WriteString("3. **Key decisions**: Important choices or conclusions reached\n")
	sb.WriteString("4. **Current state**: Where things stand at the end of this segment\n")
	sb.WriteString("5. **Unresolved items**: Anything left open or pending\n\n")
	sb.WriteString("Be concise but preserve technical details (file paths, function names, error messages).\n\n")
	sb.WriteString("---\n\n")

	for _, msg := range messages {
		switch msg.Role {
		case RoleUser:
			sb.WriteString("**User**: ")
			sb.WriteString(msg.Content)
			sb.WriteString("\n\n")
		case RoleAssistant:
			sb.WriteString("**Assistant**: ")
			if msg.Content != "" {
				sb.WriteString(msg.Content)
			}
			if len(msg.ToolCalls) > 0 {
				sb.WriteString(" [Called tools: ")
				for i, tc := range msg.ToolCalls {
					if i > 0 {
						sb.WriteString(", ")
					}
					sb.WriteString(tc.Name)
				}
				sb.WriteString("]")
			}
			sb.WriteString("\n\n")
		case RoleTool:
			content := msg.Content
			if len(content) > 500 {
				content = trimToRuneBoundary(content, 500) + "... [truncated]"
			}
			sb.WriteString(fmt.Sprintf("**Tool result** (%s): %s\n\n", msg.Name, content))
		}
	}

	return sb.String()
}

// CompactHistoryWithContext uses LLM compaction with fallback to extractive summary.
func (a *Agent) CompactHistoryWithContext(ctx context.Context) (string, error) {
	summary, err := a.CompactWithLLM(ctx)
	if err != nil {
		slog.Warn("LLM compaction failed, falling back to extractive summary", "error", err)
		fallback := a.CompactHistory()
		if fallback == "" {
			return "", fmt.Errorf("compaction failed: %w", err)
		}
		return fallback, nil
	}
	if summary == "" {
		return "", nil
	}
	return summary, nil
}

// CompactHistory summarizes old messages to reduce context size.
// Returns the summary text, or empty string if nothing was compacted.
func (a *Agent) CompactHistory() string {
	// Need at least 4 messages to compact (system + some conversation)
	if len(a.messages) < 4 {
		return ""
	}

	// Keep system prompt if present
	var systemMsg *Message
	workingMessages := a.messages
	if len(a.messages) > 0 && a.messages[0].Role == RoleSystem {
		systemMsg = &a.messages[0]
		workingMessages = a.messages[1:]
	}

	// Keep the last 2 messages (recent context)
	if len(workingMessages) <= 2 {
		return ""
	}

	keepCount := 2
	toSummarize := workingMessages[:len(workingMessages)-keepCount]
	toKeep := workingMessages[len(workingMessages)-keepCount:]

	// Generate summary
	var summary string
	if a.contextManager != nil {
		summary = a.contextManager.SummarizeMessages(toSummarize)
	} else {
		// Basic fallback summary
		var parts []string
		for _, msg := range toSummarize {
			if msg.Content != "" && (msg.Role == RoleUser || msg.Role == RoleAssistant) {
				content := msg.Content
				if len(content) > 100 {
					content = trimToRuneBoundary(content, 100) + "..."
				}
				parts = append(parts, string(msg.Role)+": "+content)
			}
		}
		if len(parts) > 3 {
			parts = parts[:3]
		}
		summary = strings.Join(parts, "; ")
	}

	if summary == "" {
		return ""
	}

	// Build new message list
	var newMessages []Message
	if systemMsg != nil {
		newMessages = append(newMessages, *systemMsg)
	}

	// Add summary as context
	newMessages = append(newMessages, Message{
		Role:    RoleUser,
		Content: "[Earlier conversation summary: " + summary + "]\n\nContinue from here.",
	})

	newMessages = append(newMessages, toKeep...)
	a.messages = newMessages

	return summary
}

// Close cleans up agent resources.

// CacheStats returns cache performance metrics.
func (a *Agent) CacheStats() CacheStats {
	return a.cacheStats
}

// Close releases agent resources, including any provider that owns OS
// resources (e.g. the ClaudeCodeProvider's long-lived claude subprocess). HTTP
// providers have no Close, so this is a no-op for them. Providers that implement
// Close() error get closed here; the Agent does not otherwise own the provider
// lifecycle. Without this, a ClaudeCodeProvider's subprocess — now started with
// context.Background() so it survives between turns — would leak when its
// session closes, since nothing else terminates it.
func (a *Agent) Close() error {
	if c, ok := a.provider.(interface{ Close() error }); ok {
		return c.Close()
	}
	return nil
}
