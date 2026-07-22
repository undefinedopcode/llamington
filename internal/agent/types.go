// Package agent implements a custom agent loop for LLM interactions.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
)

// marshalJSON encodes v as JSON without HTML escaping.
// Go's json.Marshal escapes <, >, and & for HTML safety, but this can cause
// issues when the model sees tool results containing these characters as
// \u003c, \u003e, \u0026 instead of the actual characters.
func marshalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	// Encode adds a trailing newline, remove it for compatibility with Marshal
	b := buf.Bytes()
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	return b, nil
}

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
	Role       Role           `json:"role"`
	Content    string         `json:"content,omitempty"`
	Images     []ImageContent `json:"images,omitempty"` // For user messages with images
	ToolCalls  []ToolCall     `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"` // For tool result messages
	Name       string         `json:"name,omitempty"`         // Tool name for tool results
}

// ImageContent represents an image attached to a user message.
type ImageContent struct {
	MediaType string `json:"media_type"` // e.g., "image/png", "image/jpeg"
	Data      string `json:"data"`       // base64-encoded image bytes
}

// ImageDescription is the textual result of captioning one image.
type ImageDescription struct {
	Index   int    // position in the original images slice
	Caption string // textual description / transcription
}

// VisionCaptioner describes images as text. It is the seam between the agent
// loop and a second provider (the "vision proxy" model). The bridge constructs
// one per session from SessionVisionProxyConfig, analogous to how it builds an
// authz.Assessor for auto mode. When installed, image attachments are captioned
// to text before the user message enters history, so a non-vision model can
// still reason about image content.
type VisionCaptioner interface {
	// Describe captions the given images. The returned descriptions are ordered
	// to match the input slice. Implementations may batch all images into one
	// provider call or caption them individually.
	Describe(ctx context.Context, images []ImageContent) ([]ImageDescription, error)
}

// ToolCall represents a tool invocation requested by the model.
type ToolCall struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"arguments"`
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
	CacheWriteTokens int `json:"cache_write_tokens,omitempty"` // Anthropic: tokens written to cache
	CacheReadTokens  int `json:"cache_read_tokens,omitempty"`  // Anthropic: tokens read from cache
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
	OnToolResult       func(call ToolCall, result, display string, isError bool)
	OnChunk            func(chunk string)
	OnApproval         func(call ToolCall) (approved bool, reason string, err error)
	OnContextTruncated func(result TruncateResult)
	OnCompacted        func(summary string, tokensBefore, tokensAfter int)
}
