package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
)

// RAGQueryFunc is a function that queries RAG for relevant context.
type RAGQueryFunc func(ctx context.Context, prompt string, topK int) string

// Agent orchestrates the LLM conversation loop.
type Agent struct {
	provider       Provider
	model          string
	systemPrompt   string
	tools          []Tool
	messages       []Message
	maxTurns       int             // Maximum agent turns (0 = unlimited)
	numCtx         int             // Context size for Ollama
	contextManager *ContextManager // Manages token counting and truncation
	maxToolResult  int             // Max tokens for tool results (0 = no limit)
	ragQuery       RAGQueryFunc    // Optional RAG query function
	ragMaxK        int             // Max fragments for RAG queries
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

// WithRAG sets up RAG query function for context enrichment.
func WithRAG(queryFunc RAGQueryFunc, maxK int) Option {
	return func(a *Agent) {
		a.ragQuery = queryFunc
		a.ragMaxK = maxK
	}
}

// New creates a new Agent.
func New(provider Provider, opts ...Option) *Agent {
	a := &Agent{
		provider:      provider,
		maxTurns:      50,   // Default limit
		maxToolResult: 4096, // Default max tool result size
	}
	for _, opt := range opts {
		opt(a)
	}
	return a
}

// Run processes a user prompt through the agent loop.
// Returns the final response and any error.
func (a *Agent) Run(ctx context.Context, prompt string, callbacks *AgentCallbacks) (string, error) {
	return a.RunStreaming(ctx, prompt, callbacks)
}

// RunStreaming processes a user prompt with streaming support.
func (a *Agent) RunStreaming(ctx context.Context, prompt string, callbacks *AgentCallbacks) (string, error) {
	// Add system prompt if not already present
	if a.systemPrompt != "" && (len(a.messages) == 0 || a.messages[0].Role != RoleSystem) {
		a.messages = append([]Message{{Role: RoleSystem, Content: a.systemPrompt}}, a.messages...)
	}

	// Query RAG for relevant context if enabled
	var ragContext string
	if a.ragQuery != nil {
		ragContext = a.ragQuery(ctx, prompt, a.ragMaxK)
	}

	// Add user message
	a.messages = append(a.messages, Message{Role: RoleUser, Content: prompt})

	var finalContent string
	turns := 0

	for {
		if a.maxTurns > 0 && turns >= a.maxTurns {
			return finalContent, fmt.Errorf("max turns (%d) exceeded", a.maxTurns)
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

		// Inject RAG context as prefix to user message
		if ragContext != "" && len(messagesToSend) > 0 {
			lastIdx := len(messagesToSend) - 1
			if messagesToSend[lastIdx].Role == RoleUser {
				// Create a copy to avoid modifying stored messages
				enrichedMessages := make([]Message, len(messagesToSend))
				copy(enrichedMessages, messagesToSend)
				enrichedMessages[lastIdx] = Message{
					Role:    RoleUser,
					Content: "<context>\n" + ragContext + "\n</context>\n\n" + enrichedMessages[lastIdx].Content,
				}
				messagesToSend = enrichedMessages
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

		// Execute tool calls
		for _, call := range resp.ToolCalls {
			// Check if tool exists before requesting approval
			toolExists := false
			for i := range a.tools {
				if a.tools[i].Name == call.Name {
					toolExists = true
					break
				}
			}
			if !toolExists {
				errMsg := fmt.Sprintf("[ERROR] Unknown tool: %s. Check available tools and try again.", call.Name)
				a.messages = append(a.messages, Message{
					Role:       RoleTool,
					ToolCallID: call.ID,
					Name:       call.Name,
					Content:    errMsg,
				})
				if callbacks != nil && callbacks.OnToolResult != nil {
					callbacks.OnToolResult(call, errMsg, true)
				}
				continue
			}

			// Check approval first (sends "pending" status)
			if callbacks != nil && callbacks.OnApproval != nil {
				approved, err := callbacks.OnApproval(call)
				if err != nil {
					return finalContent, fmt.Errorf("approval: %w", err)
				}
				if !approved {
					// Add denial result
					a.messages = append(a.messages, Message{
						Role:       RoleTool,
						ToolCallID: call.ID,
						Name:       call.Name,
						Content:    "[DENIED] User denied this tool call. STOP and ask the user how to proceed. Do NOT retry.",
					})
					if callbacks.OnToolResult != nil {
						callbacks.OnToolResult(call, "[DENIED] User denied this tool call. STOP and ask the user how to proceed. Do NOT retry.", true)
					}
					continue
				}
			}

			// Tool approved - notify it's starting (sends "in_progress" status)
			if callbacks != nil && callbacks.OnToolCall != nil {
				callbacks.OnToolCall(call)
			}

			slog.Debug("agent executing tool", "name", call.Name, "id", call.ID)

			// Execute the tool
			result, isError := a.executeTool(ctx, call)

			slog.Debug("agent tool result", "name", call.Name, "is_error", isError, "result_len", len(result))

			// Compress tool result if too large
			storedResult := result
			if a.contextManager != nil && a.maxToolResult > 0 {
				storedResult = a.contextManager.CompressToolResultWithName(call.Name, result, a.maxToolResult)
			}

			if callbacks != nil && callbacks.OnToolResult != nil {
				callbacks.OnToolResult(call, result, isError) // Send full result to callback
			}

			// Add tool result message (possibly compressed)
			a.messages = append(a.messages, Message{
				Role:       RoleTool,
				ToolCallID: call.ID,
				Name:       call.Name,
				Content:    storedResult,
			})
		}

		// Continue loop to get model's response to tool results
	}

	return finalContent, nil
}

// executeTool runs a tool and returns the result.
func (a *Agent) executeTool(ctx context.Context, call ToolCall) (result string, isError bool) {
	// Find the tool
	var tool *Tool
	for i := range a.tools {
		if a.tools[i].Name == call.Name {
			tool = &a.tools[i]
			break
		}
	}

	if tool == nil {
		return fmt.Sprintf("Tool not found: %s", call.Name), true
	}

	if tool.Handler == nil {
		return fmt.Sprintf("Tool has no handler: %s", call.Name), true
	}

	// Parse arguments
	var args map[string]any
	if len(call.Args) > 0 {
		if err := json.Unmarshal(call.Args, &args); err != nil {
			return fmt.Sprintf("Invalid arguments: %v", err), true
		}
	}

	// Execute
	res, err := tool.Handler(ctx, args)
	if err != nil {
		return fmt.Sprintf("Error: %v", err), true
	}

	return res, false
}

// Messages returns the current message history.
func (a *Agent) Messages() []Message {
	return a.messages
}

// Model returns the current model name.
func (a *Agent) Model() string {
	return a.model
}

// SetModel changes the model (preserves conversation history).
func (a *Agent) SetModel(model string) {
	a.model = model
}

// SystemPrompt returns the current system prompt.
func (a *Agent) SystemPrompt() string {
	return a.systemPrompt
}

// SetSystemPrompt updates the system prompt.
// Also updates the system message in history if present.
func (a *Agent) SetSystemPrompt(prompt string) {
	a.systemPrompt = prompt
	// Update existing system message if present
	if len(a.messages) > 0 && a.messages[0].Role == RoleSystem {
		a.messages[0].Content = prompt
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
	if a.systemPrompt != "" {
		a.messages = []Message{{Role: RoleSystem, Content: a.systemPrompt}}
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
					content = content[:100] + "..."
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
func (a *Agent) Close() error {
	return nil
}
