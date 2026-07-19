package agent

import (
	"context"
	"encoding/json"
	"testing"
)

// mockProvider is a simple mock provider for testing.
type mockProvider struct {
	responses []ChatResponse
	idx       int
}

func (m *mockProvider) Chat(ctx context.Context, req *ChatRequest) (*ChatResponse, error) {
	if m.idx >= len(m.responses) {
		return &ChatResponse{Content: "No more responses", FinishReason: "stop"}, nil
	}
	resp := m.responses[m.idx]
	m.idx++
	return &resp, nil
}

func (m *mockProvider) ChatStream(ctx context.Context, req *ChatRequest, cb StreamCallback) (*ChatResponse, error) {
	resp, err := m.Chat(ctx, req)
	if err != nil {
		return nil, err
	}
	if cb != nil && resp.Content != "" {
		cb(StreamChunk{Content: resp.Content})
		cb(StreamChunk{Done: true})
	}
	return resp, nil
}

func TestAgentBasicPrompt(t *testing.T) {
	provider := &mockProvider{
		responses: []ChatResponse{
			{Content: "Hello! How can I help you?", FinishReason: "stop"},
		},
	}

	agent := New(provider, WithModel("test-model"))
	response, err := agent.Run(context.Background(), "Hello", nil, nil)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if response != "Hello! How can I help you?" {
		t.Errorf("expected 'Hello! How can I help you?', got '%s'", response)
	}
}

func TestAgentWithToolCall(t *testing.T) {
	toolArgs, _ := json.Marshal(map[string]any{"x": 2, "y": 3})

	provider := &mockProvider{
		responses: []ChatResponse{
			{
				ToolCalls: []ToolCall{
					{ID: "call_1", Name: "add", Args: toolArgs},
				},
				FinishReason: "tool_calls",
			},
			{Content: "The result is 5", FinishReason: "stop"},
		},
	}

	params, _ := json.Marshal(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"x": map[string]any{"type": "number"},
			"y": map[string]any{"type": "number"},
		},
	})

	tools := []Tool{
		{
			Name:        "add",
			Description: "Add two numbers",
			Parameters:  params,
			Handler: func(ctx context.Context, args map[string]any) (string, error) {
				return "5", nil
			},
		},
	}

	agent := New(provider, WithModel("test-model"), WithTools(tools))

	var toolCalled bool
	var toolResult string
	callbacks := &AgentCallbacks{
		OnToolCall: func(call ToolCall) {
			toolCalled = true
		},
		OnToolResult: func(call ToolCall, result, display string, isError bool) {
			toolResult = result
		},
	}

	response, err := agent.Run(context.Background(), "What is 2 + 3?", nil, callbacks)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !toolCalled {
		t.Error("expected tool to be called")
	}
	if toolResult != "5" {
		t.Errorf("expected tool result '5', got '%s'", toolResult)
	}
	if response != "The result is 5" {
		t.Errorf("expected 'The result is 5', got '%s'", response)
	}
}

func TestAgentMessageHistory(t *testing.T) {
	provider := &mockProvider{
		responses: []ChatResponse{
			{Content: "First response", FinishReason: "stop"},
			{Content: "Second response", FinishReason: "stop"},
		},
	}

	agent := New(provider, WithModel("test"), WithSystemPrompt("You are a helper"))

	// First prompt
	_, err := agent.Run(context.Background(), "First message", nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Second prompt
	_, err = agent.Run(context.Background(), "Second message", nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Check message history
	messages := agent.Messages()
	if len(messages) != 5 { // system + user + assistant + user + assistant
		t.Errorf("expected 5 messages, got %d", len(messages))
	}
	if messages[0].Role != RoleSystem {
		t.Errorf("expected first message to be system, got %s", messages[0].Role)
	}
}
