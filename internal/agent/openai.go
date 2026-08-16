package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strings"
)

// OpenAIProvider implements Provider for OpenAI-compatible APIs.
type OpenAIProvider struct {
	baseURL string
	apiKey  string
	client  *http.Client
}

// NewOpenAIProvider creates a new OpenAI-compatible provider.
func NewOpenAIProvider(baseURL, apiKey string) *OpenAIProvider {
	if baseURL == "" {
		baseURL = "https://api.openai.com"
	}
	baseURL = strings.TrimSuffix(baseURL, "/")
	// Add /v1 if not present
	if !strings.HasSuffix(baseURL, "/v1") {
		baseURL = baseURL + "/v1"
	}

	return &OpenAIProvider{
		baseURL: baseURL,
		apiKey:  apiKey,
		client:  &http.Client{},
	}
}

// OpenAI API types
type openaiRequest struct {
	Model       string          `json:"model"`
	Messages    []openaiMessage `json:"messages"`
	Tools       []openaiTool    `json:"tools,omitempty"`
	Stream      bool            `json:"stream"`
	Temperature *float64        `json:"temperature,omitempty"`
	MaxTokens   *int            `json:"max_tokens,omitempty"`
}

type openaiMessage struct {
	Role       string           `json:"role"`
	Content    any              `json:"content,omitempty"` // string or []openaiContentPart
	ToolCalls  []openaiToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	Name       string           `json:"name,omitempty"`
}

// openaiContentPart is a single part in a multi-modal content array.
type openaiContentPart struct {
	Type     string            `json:"type"`               // "text" or "image_url"
	Text     string            `json:"text,omitempty"`     // for text parts
	ImageURL *openaiImageURL   `json:"image_url,omitempty"` // for image parts
}

// openaiImageURL is the image_url field in a content part.
type openaiImageURL struct {
	URL    string `json:"url"`              // data: URL or http URL
	Detail string `json:"detail,omitempty"` // "auto", "low", "high"
}

type openaiToolCall struct {
	// Index identifies which parallel tool call a streaming delta belongs to.
	// Only present on stream deltas; pointer so it is omitted from requests.
	Index    *int           `json:"index,omitempty"`
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Function openaiFunction `json:"function"`
}

type openaiFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // JSON string, not object!
}

type openaiTool struct {
	Type     string             `json:"type"`
	Function openaiToolFunction `json:"function"`
}

type openaiToolFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type openaiResponse struct {
	ID      string         `json:"id"`
	Object  string         `json:"object"`
	Created int64          `json:"created"`
	Model   string         `json:"model"`
	Choices []openaiChoice `json:"choices"`
	Usage   *openaiUsage   `json:"usage,omitempty"`
}

type openaiChoice struct {
	Index        int           `json:"index"`
	Message      openaiMessage `json:"message"`
	FinishReason string        `json:"finish_reason"`
	Delta        openaiMessage `json:"delta,omitempty"` // For streaming
}

type openaiUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// Chat implements Provider.Chat for OpenAI.
func (p *OpenAIProvider) Chat(ctx context.Context, req *ChatRequest) (*ChatResponse, error) {
	openaiReq := p.buildRequest(req, false)

	body, err := marshalJSON(openaiReq)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	slog.Debug("openai non-stream request", "url", p.baseURL+"/chat/completions", "model", openaiReq.Model)

	resp, err := doRequestWithRetry(ctx, p.client, maxHTTPRetries, func() (*http.Request, error) {
		httpReq, err := http.NewRequestWithContext(ctx, "POST", p.baseURL+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if p.apiKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
		}
		return httpReq, nil
	})
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	slog.Debug("openai non-stream response", "status", resp.StatusCode)

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("openai error (%d): %s", resp.StatusCode, string(bodyBytes))
	}

	// Read full body for debugging
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	slog.Debug("openai non-stream body", "len", len(bodyBytes), "body", string(bodyBytes[:min(500, len(bodyBytes))]))

	var openaiResp openaiResponse
	if err := json.Unmarshal(bodyBytes, &openaiResp); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	return p.parseResponse(&openaiResp), nil
}

// ChatStream implements Provider.ChatStream for OpenAI.
func (p *OpenAIProvider) ChatStream(ctx context.Context, req *ChatRequest, cb StreamCallback) (*ChatResponse, error) {
	// Allow disabling streaming for debugging
	if os.Getenv("OPENAI_NO_STREAM") == "1" {
		slog.Debug("openai streaming disabled via OPENAI_NO_STREAM")
		return p.Chat(ctx, req)
	}

	openaiReq := p.buildRequest(req, true)

	body, err := marshalJSON(openaiReq)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	slog.Debug("openai request", "url", p.baseURL+"/chat/completions", "body", string(body))

	resp, err := doRequestWithRetry(ctx, p.client, maxHTTPRetries, func() (*http.Request, error) {
		httpReq, err := http.NewRequestWithContext(ctx, "POST", p.baseURL+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Accept", "text/event-stream")
		if p.apiKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
		}
		return httpReq, nil
	})
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	slog.Debug("openai response", "status", resp.StatusCode, "headers", resp.Header)

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("openai error (%d): %s", resp.StatusCode, string(bodyBytes))
	}

	var fullContent strings.Builder
	var finishReason string
	// Map of tool call index to accumulated tool call
	toolCallMap := make(map[int]*openaiToolCall)
	lastToolCallIdx := 0

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 1024*1024), 10*1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		slog.Debug("openai stream line", "line", line)
		if line == "" {
			continue
		}

		// SSE format: "data: {...}" or "data: [DONE]"
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			if cb != nil {
				cb(StreamChunk{Done: true})
			}
			break
		}

		var chunk openaiResponse
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			slog.Debug("openai chunk parse error", "error", err, "data", data)
			continue // Skip malformed chunks
		}

		if len(chunk.Choices) == 0 {
			continue
		}

		choice := chunk.Choices[0]

		// Accumulate content
		if deltaText := openaiContentString(choice.Delta.Content); deltaText != "" {
			fullContent.WriteString(deltaText)
			if cb != nil {
				cb(StreamChunk{Content: deltaText})
			}
		}

		// Accumulate tool calls (they come in chunks). Deltas from PARALLEL
		// tool calls interleave in one stream, distinguished by each delta's
		// own tool-call index — NOT choice.Index, which is the choice number
		// (always 0 with n=1). Keying by the wrong index concatenated all
		// parallel calls' argument fragments into a single malformed call.
		for _, tc := range choice.Delta.ToolCalls {
			var idx int
			switch {
			case tc.Index != nil:
				idx = *tc.Index
			case tc.ID != "":
				// Provider omits index: a delta carrying an ID starts a new call.
				idx = len(toolCallMap)
			default:
				// Bare argument fragment: continuation of the last call.
				idx = lastToolCallIdx
			}
			lastToolCallIdx = idx
			if existing, ok := toolCallMap[idx]; ok {
				existing.Function.Arguments += tc.Function.Arguments
				// Some providers send the ID/name only on the first delta,
				// others repeat them; fill in whatever arrived late.
				if existing.ID == "" {
					existing.ID = tc.ID
				}
				if existing.Function.Name == "" {
					existing.Function.Name = tc.Function.Name
				}
			} else {
				toolCallMap[idx] = &openaiToolCall{
					ID:       tc.ID,
					Type:     tc.Type,
					Function: tc.Function,
				}
			}
		}

		if choice.FinishReason != "" {
			finishReason = choice.FinishReason
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read stream: %w", err)
	}

	slog.Debug("openai stream complete", "content_len", fullContent.Len(), "finish_reason", finishReason, "tool_calls", len(toolCallMap))

	// Convert accumulated tool calls in index order (map iteration is random,
	// and providers expect results paired with calls in emission order).
	indices := make([]int, 0, len(toolCallMap))
	for idx := range toolCallMap {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	var toolCalls []ToolCall
	for _, idx := range indices {
		toolCalls = append(toolCalls, p.convertToolCall(*toolCallMap[idx]))
	}

	return &ChatResponse{
		Content:      fullContent.String(),
		ToolCalls:    toolCalls,
		FinishReason: finishReason,
	}, nil
}

func (p *OpenAIProvider) buildRequest(req *ChatRequest, stream bool) *openaiRequest {
	// Strip provider prefix if present
	model := strings.TrimPrefix(req.Model, "openai:")
	model = strings.TrimPrefix(model, "mistral:")
	model = strings.TrimPrefix(model, "xai:")

	openaiReq := &openaiRequest{
		Model:       model,
		Stream:      stream,
		Temperature: req.Temperature,
		MaxTokens:   req.MaxTokens,
	}

		// Convert messages
		for _, msg := range req.Messages {
			openaiMsg := openaiMessage{
				Role:       string(msg.Role),
				Content:    openaiBuildContent(msg),
				ToolCallID: msg.ToolCallID,
				Name:       msg.Name,
			}

		// Convert tool calls
		for _, tc := range msg.ToolCalls {
			openaiMsg.ToolCalls = append(openaiMsg.ToolCalls, openaiToolCall{
				ID:   tc.ID,
				Type: "function",
				Function: openaiFunction{
					Name:      tc.Name,
					Arguments: string(tc.Args), // OpenAI expects JSON string
				},
			})
		}

		openaiReq.Messages = append(openaiReq.Messages, openaiMsg)
	}

	// Convert tools
	for _, tool := range req.Tools {
		// Ensure parameters has properties field (LM Studio requires it)
		params := normalizeToolParameters(tool.Parameters)
		openaiReq.Tools = append(openaiReq.Tools, openaiTool{
			Type: "function",
			Function: openaiToolFunction{
				Name:        tool.Name,
				Description: tool.Description,
				Parameters:  params,
			},
		})
	}

	return openaiReq
}

// normalizeToolParameters ensures the parameters schema has a properties field.
// Some OpenAI-compatible servers (like LM Studio) require properties to be present.
func normalizeToolParameters(params json.RawMessage) json.RawMessage {
	if len(params) == 0 {
		return json.RawMessage(`{"type":"object","properties":{}}`)
	}

	var schema map[string]any
	if err := json.Unmarshal(params, &schema); err != nil {
		return params
	}

	// Add empty properties if missing
	if _, ok := schema["properties"]; !ok {
		schema["properties"] = map[string]any{}
	}

	normalized, err := json.Marshal(schema)
	if err != nil {
		return params
	}
	return normalized
}

func (p *OpenAIProvider) parseResponse(resp *openaiResponse) *ChatResponse {
	if len(resp.Choices) == 0 {
		return &ChatResponse{FinishReason: "error"}
	}

	choice := resp.Choices[0]
	result := &ChatResponse{
		Content:      openaiContentString(choice.Message.Content),
		FinishReason: choice.FinishReason,
	}

	// Convert tool calls
	for _, tc := range choice.Message.ToolCalls {
		result.ToolCalls = append(result.ToolCalls, p.convertToolCall(tc))
	}

	// Set usage
	if resp.Usage != nil {
		result.Usage = &Usage{
			PromptTokens:     resp.Usage.PromptTokens,
			CompletionTokens: resp.Usage.CompletionTokens,
			TotalTokens:      resp.Usage.TotalTokens,
		}
	}

	return result
}

func (p *OpenAIProvider) convertToolCall(tc openaiToolCall) ToolCall {
	// OpenAI returns arguments as a JSON string, we store as RawMessage
	return ToolCall{
		ID:   tc.ID,
		Name: tc.Function.Name,
		Args: json.RawMessage(tc.Function.Arguments),
	}
}

// openaiContentString extracts a plain-text string from an openaiMessage Content
// field, which may be a string or a []openaiContentPart. For non-text content
// (images), it returns the empty string.
func openaiContentString(content any) string {
	switch c := content.(type) {
	case string:
		return c
	case []openaiContentPart:
		for _, part := range c {
			if part.Type == "text" {
				return part.Text
			}
		}
		return ""
	default:
		return ""
	}
}

// openaiBuildContent builds the Content field for an outgoing OpenAI message.
// If the agent message has no images, it returns a plain string for backward
// compatibility. If images are present, it returns a []openaiContentPart array.
func openaiBuildContent(msg Message) any {
	if len(msg.Images) == 0 {
		return msg.Content
	}
	parts := make([]openaiContentPart, 0, 1+len(msg.Images))
	if msg.Content != "" {
		parts = append(parts, openaiContentPart{
			Type: "text",
			Text: msg.Content,
		})
	}
	for _, img := range msg.Images {
		parts = append(parts, openaiContentPart{
			Type: "image_url",
			ImageURL: &openaiImageURL{
				URL:    "data:" + img.MediaType + ";base64," + img.Data,
				Detail: "auto",
			},
		})
	}
	return parts
}
