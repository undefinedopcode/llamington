// Package agent implements a custom agent loop for LLM interactions.
package agent

import (
	"context"
	"encoding/json"
)

// Role represents the role of a message participant.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message represents a conversation message.
type Message struct {
	Role       Role        `json:"role"`
	Content    string      `json:"content,omitempty"`
	ToolCalls  []ToolCall  `json:"tool_calls,omitempty"`
	ToolCallID string      `json:"tool_call_id,omitempty"` // For tool result messages
	Name       string      `json:"name,omitempty"`         // Tool name for tool results
}

// ToolCall represents a tool invocation requested by the model.
type ToolCall struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Args     json.RawMessage `json:"arguments"`
}

// Tool represents an available tool.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"` // JSON Schema
	Handler     ToolHandler     `json:"-"`
}

// ToolHandler executes a tool and returns the result.
type ToolHandler func(ctx context.Context, args map[string]any) (string, error)

// ChatRequest represents a chat completion request.
type ChatRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Tools       []Tool    `json:"tools,omitempty"`
	Temperature *float64  `json:"temperature,omitempty"`
	MaxTokens   *int      `json:"max_tokens,omitempty"`
	NumCtx      *int      `json:"num_ctx,omitempty"` // Ollama-specific context size
}

// ChatResponse represents a chat completion response.
type ChatResponse struct {
	Content      string     `json:"content"`
	ToolCalls    []ToolCall `json:"tool_calls,omitempty"`
	FinishReason string     `json:"finish_reason"`
	Usage        *Usage     `json:"usage,omitempty"`
}

// Usage contains token usage information.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// StreamCallback is called for each chunk during streaming.
type StreamCallback func(chunk StreamChunk)

// StreamChunk represents a streaming chunk.
type StreamChunk struct {
	Content   string     `json:"content,omitempty"`
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`
	Done      bool       `json:"done"`
}

// Provider abstracts LLM communication.
type Provider interface {
	// Chat sends a non-streaming chat request.
	Chat(ctx context.Context, req *ChatRequest) (*ChatResponse, error)

	// ChatStream sends a streaming chat request.
	ChatStream(ctx context.Context, req *ChatRequest, cb StreamCallback) (*ChatResponse, error)
}

// AgentCallbacks defines callbacks for agent events.
type AgentCallbacks struct {
	OnToolCall         func(call ToolCall)
	OnToolResult       func(call ToolCall, result string, isError bool)
	OnChunk            func(chunk string)
	OnApproval         func(call ToolCall) (bool, error)
	OnContextTruncated func(result TruncateResult)
}
