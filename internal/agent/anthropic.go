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
	"strconv"
	"strings"
	"time"
)

// AnthropicProvider implements Provider for the Anthropic Messages API.
type AnthropicProvider struct {
	baseURL string
	apiKey  string
	client  *http.Client
}

// NewAnthropicProvider creates a new Anthropic provider.
func NewAnthropicProvider(baseURL, apiKey string) *AnthropicProvider {
	if baseURL == "" {
		baseURL = "https://api.anthropic.com"
	}
	baseURL = strings.TrimSuffix(baseURL, "/")

	return &AnthropicProvider{
		baseURL: baseURL,
		apiKey:  apiKey,
		client:  &http.Client{},
	}
}

// Anthropic API types

type anthropicRequest struct {
	Model       string                 `json:"model"`
	System      any                    `json:"system,omitempty"` // string or []anthropicContentBlock (for cache_control)
	Messages    []anthropicMessage     `json:"messages"`
	Tools       []anthropicTool        `json:"tools,omitempty"`
	Stream      bool                   `json:"stream"`
	MaxTokens   int                    `json:"max_tokens"`
	Temperature *float64               `json:"temperature,omitempty"`
}

// anthropicCacheControl marks a content block for prompt caching.
type anthropicCacheControl struct {
	Type string `json:"type"`
}

var ephemeralCache = &anthropicCacheControl{Type: "ephemeral"}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"` // string or []anthropicContentBlock
}

type anthropicContentBlock struct {
	Type         string                 `json:"type"`
	Text         string                 `json:"text,omitempty"`
	ID           string                 `json:"id,omitempty"`          // tool_use block
	Name         string                 `json:"name,omitempty"`        // tool_use block
	Input        json.RawMessage        `json:"input,omitempty"`       // tool_use block
	ToolUseID    string                 `json:"tool_use_id,omitempty"` // tool_result block
	Content      string                 `json:"content,omitempty"`     // tool_result block
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

type anthropicTool struct {
	Name         string                 `json:"name"`
	Description  string                 `json:"description"`
	InputSchema  json.RawMessage        `json:"input_schema"`
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

type anthropicResponse struct {
	ID           string                  `json:"id"`
	Type         string                  `json:"type"`
	Role         string                  `json:"role"`
	Content      []anthropicContentBlock `json:"content"`
	Model        string                  `json:"model"`
	StopReason   string                  `json:"stop_reason"`
	StopSequence *string                 `json:"stop_sequence"`
	Usage        *anthropicUsage         `json:"usage"`
}

type anthropicUsage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens,omitempty"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens,omitempty"`
}

// Streaming event types

type anthropicStreamEvent struct {
	Type  string          `json:"type"`
	Index int             `json:"index,omitempty"`
	Delta json.RawMessage `json:"delta,omitempty"`

	// content_block_start
	ContentBlock *anthropicContentBlock `json:"content_block,omitempty"`

	// message_delta
	Message *anthropicResponse `json:"message,omitempty"`

	// message_start
	Usage *anthropicUsage `json:"usage,omitempty"`
}

type anthropicDelta struct {
	Type           string `json:"type"`
	Text           string `json:"text,omitempty"`
	PartialJSON    string `json:"partial_json,omitempty"`
	StopReason     string `json:"stop_reason,omitempty"`
}

// anthropicMaxRetries is the maximum number of retries for rate-limited requests.
const anthropicMaxRetries = 3

// Chat implements Provider.Chat for Anthropic.
func (p *AnthropicProvider) Chat(ctx context.Context, req *ChatRequest) (*ChatResponse, error) {
	anthropicReq := p.buildRequest(req, false)

	body, err := marshalJSON(anthropicReq)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	slog.Debug("anthropic non-stream request", "url", p.baseURL+"/v1/messages", "model", anthropicReq.Model)

	var resp *http.Response
	for attempt := range anthropicMaxRetries {
		httpReq, err := http.NewRequestWithContext(ctx, "POST", p.baseURL+"/v1/messages", bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("create request: %w", err)
		}
		p.setHeaders(httpReq)

		resp, err = p.client.Do(httpReq)
		if err != nil {
			return nil, fmt.Errorf("do request: %w", err)
		}

		if !isRetryableStatus(resp.StatusCode) {
			break
		}

		retryAfter := parseRetryAfter(resp.Header)
		resp.Body.Close()
		slog.Warn("anthropic rate limited, retrying", "status", resp.StatusCode, "retry_after", retryAfter, "attempt", attempt+1)

		if err := sleepWithContext(ctx, retryAfter); err != nil {
			return nil, err
		}
	}
	defer resp.Body.Close()

	slog.Debug("anthropic non-stream response", "status", resp.StatusCode)

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("anthropic error (%d): %s", resp.StatusCode, string(bodyBytes))
	}

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	slog.Debug("anthropic non-stream body", "len", len(bodyBytes), "body", string(bodyBytes[:min(500, len(bodyBytes))]))

	var anthropicResp anthropicResponse
	if err := json.Unmarshal(bodyBytes, &anthropicResp); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	return p.parseResponse(&anthropicResp), nil
}

// ChatStream implements Provider.ChatStream for Anthropic.
func (p *AnthropicProvider) ChatStream(ctx context.Context, req *ChatRequest, cb StreamCallback) (*ChatResponse, error) {
	if os.Getenv("ANTHROPIC_NO_STREAM") == "1" {
		slog.Debug("anthropic streaming disabled via ANTHROPIC_NO_STREAM")
		return p.Chat(ctx, req)
	}

	anthropicReq := p.buildRequest(req, true)

	body, err := marshalJSON(anthropicReq)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	slog.Debug("anthropic request", "url", p.baseURL+"/v1/messages", "body", string(body))

	var resp *http.Response
	for attempt := range anthropicMaxRetries {
		httpReq, err := http.NewRequestWithContext(ctx, "POST", p.baseURL+"/v1/messages", bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("create request: %w", err)
		}
		p.setHeaders(httpReq)
		httpReq.Header.Set("Accept", "text/event-stream")

		resp, err = p.client.Do(httpReq)
		if err != nil {
			return nil, fmt.Errorf("do request: %w", err)
		}

		if !isRetryableStatus(resp.StatusCode) {
			break
		}

		retryAfter := parseRetryAfter(resp.Header)
		resp.Body.Close()
		slog.Warn("anthropic rate limited, retrying", "status", resp.StatusCode, "retry_after", retryAfter, "attempt", attempt+1)

		if err := sleepWithContext(ctx, retryAfter); err != nil {
			return nil, err
		}
	}
	defer resp.Body.Close()

	slog.Debug("anthropic response", "status", resp.StatusCode, "headers", resp.Header)

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("anthropic error (%d): %s", resp.StatusCode, string(bodyBytes))
	}

	var fullContent strings.Builder
	var stopReason string
	var usage *anthropicUsage

	// Track active content blocks for tool calls
	type activeToolUse struct {
		id        string
		name      string
		jsonAccum strings.Builder
	}
	activeBlocks := make(map[int]*activeToolUse)

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 1024*1024), 10*1024*1024)

	var currentEventType string

	for scanner.Scan() {
		line := scanner.Text()

		// SSE format: "event: type" followed by "data: json"
		if strings.HasPrefix(line, "event: ") {
			currentEventType = strings.TrimPrefix(line, "event: ")
			continue
		}

		if !strings.HasPrefix(line, "data: ") {
			continue
		}

		data := strings.TrimPrefix(line, "data: ")

		switch currentEventType {
		case "message_start":
			var event struct {
				Type    string           `json:"type"`
				Message anthropicResponse `json:"message"`
			}
			if err := json.Unmarshal([]byte(data), &event); err != nil {
				slog.Debug("anthropic message_start parse error", "error", err)
				continue
			}
			if event.Message.Usage != nil {
				usage = event.Message.Usage
			}

		case "content_block_start":
			var event struct {
				Type         string                `json:"type"`
				Index        int                   `json:"index"`
				ContentBlock anthropicContentBlock `json:"content_block"`
			}
			if err := json.Unmarshal([]byte(data), &event); err != nil {
				slog.Debug("anthropic content_block_start parse error", "error", err)
				continue
			}
			if event.ContentBlock.Type == "tool_use" {
				activeBlocks[event.Index] = &activeToolUse{
					id:   event.ContentBlock.ID,
					name: event.ContentBlock.Name,
				}
			}

		case "content_block_delta":
			var event struct {
				Type  string `json:"type"`
				Index int    `json:"index"`
				Delta struct {
					Type        string `json:"type"`
					Text        string `json:"text,omitempty"`
					PartialJSON string `json:"partial_json,omitempty"`
				} `json:"delta"`
			}
			if err := json.Unmarshal([]byte(data), &event); err != nil {
				slog.Debug("anthropic content_block_delta parse error", "error", err)
				continue
			}

			switch event.Delta.Type {
			case "text_delta":
				fullContent.WriteString(event.Delta.Text)
				if cb != nil {
					cb(StreamChunk{Content: event.Delta.Text})
				}
			case "input_json_delta":
				if block, ok := activeBlocks[event.Index]; ok {
					block.jsonAccum.WriteString(event.Delta.PartialJSON)
				}
			}

		case "message_delta":
			var event struct {
				Type  string `json:"type"`
				Delta struct {
					StopReason string `json:"stop_reason"`
				} `json:"delta"`
				Usage *anthropicUsage `json:"usage,omitempty"`
			}
			if err := json.Unmarshal([]byte(data), &event); err != nil {
				slog.Debug("anthropic message_delta parse error", "error", err)
				continue
			}
			if event.Delta.StopReason != "" {
				stopReason = event.Delta.StopReason
			}
			if event.Usage != nil {
				if usage == nil {
					usage = event.Usage
				} else {
					usage.OutputTokens = event.Usage.OutputTokens
				}
			}

		case "message_stop":
			if cb != nil {
				cb(StreamChunk{Done: true})
			}
		}

		currentEventType = ""
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read stream: %w", err)
	}

	slog.Debug("anthropic stream complete", "content_len", fullContent.Len(), "stop_reason", stopReason, "tool_blocks", len(activeBlocks))

	// Convert accumulated tool calls
	var toolCalls []ToolCall
	for _, block := range activeBlocks {
		args := block.jsonAccum.String()
		if args == "" {
			args = "{}"
		}
		toolCalls = append(toolCalls, ToolCall{
			ID:   block.id,
			Name: block.name,
			Args: json.RawMessage(args),
		})
	}

	result := &ChatResponse{
		Content:      fullContent.String(),
		ToolCalls:    toolCalls,
		FinishReason: mapAnthropicStopReason(stopReason),
	}

	if usage != nil {
		logAnthropicUsage(usage)
		result.Usage = &Usage{
			PromptTokens:     usage.InputTokens,
			CompletionTokens: usage.OutputTokens,
			TotalTokens:      usage.InputTokens + usage.OutputTokens,
			CacheWriteTokens: usage.CacheCreationInputTokens,
			CacheReadTokens:  usage.CacheReadInputTokens,
		}
	}

	return result, nil
}

func (p *AnthropicProvider) setHeaders(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("anthropic-beta", "prompt-caching-2024-07-31")
	if p.apiKey != "" {
		req.Header.Set("x-api-key", p.apiKey)
	}
}

func (p *AnthropicProvider) buildRequest(req *ChatRequest, stream bool) *anthropicRequest {
	model := strings.TrimPrefix(req.Model, "anthropic:")

	maxTokens := 8192
	if req.MaxTokens != nil && *req.MaxTokens > 0 {
		maxTokens = *req.MaxTokens
	}

	anthropicReq := &anthropicRequest{
		Model:       model,
		Stream:      stream,
		MaxTokens:   maxTokens,
		Temperature: req.Temperature,
	}

	// Convert messages: extract system prompt, convert roles
	var systemText string
	var msgs []anthropicMessage
	for _, msg := range req.Messages {
		switch msg.Role {
		case RoleSystem:
			systemText = msg.Content

		case RoleAssistant:
			var blocks []anthropicContentBlock
			if msg.Content != "" {
				blocks = append(blocks, anthropicContentBlock{
					Type: "text",
					Text: msg.Content,
				})
			}
			for _, tc := range msg.ToolCalls {
				blocks = append(blocks, anthropicContentBlock{
					Type:  "tool_use",
					ID:    tc.ID,
					Name:  tc.Name,
					Input: tc.Args,
				})
			}
			if len(blocks) > 0 {
				msgs = append(msgs, anthropicMessage{
					Role:    "assistant",
					Content: blocks,
				})
			}

		case RoleTool:
			// Tool results become user messages with tool_result content blocks
			content := msg.Content
			msgs = append(msgs, anthropicMessage{
				Role: "user",
				Content: []anthropicContentBlock{
					{
						Type:      "tool_result",
						ToolUseID: msg.ToolCallID,
						Content:   content,
					},
				},
			})

		case RoleUser:
			msgs = append(msgs, anthropicMessage{
				Role:    "user",
				Content: msg.Content,
			})
		}
	}

	// Merge consecutive same-role messages
	anthropicReq.Messages = mergeConsecutiveMessages(msgs)

	// Convert tools
	for _, tool := range req.Tools {
		params := normalizeToolParameters(tool.Parameters)
		anthropicReq.Tools = append(anthropicReq.Tools, anthropicTool{
			Name:        tool.Name,
			Description: tool.Description,
			InputSchema: params,
		})
	}

	// Apply prompt caching breakpoints:
	// 1. System prompt (stable across all turns)
	if systemText != "" {
		anthropicReq.System = []anthropicContentBlock{{
			Type:         "text",
			Text:         systemText,
			CacheControl: ephemeralCache,
		}}
	}

	// 2. Last tool definition (caches system + all tool schemas)
	if len(anthropicReq.Tools) > 0 {
		anthropicReq.Tools[len(anthropicReq.Tools)-1].CacheControl = ephemeralCache
	}

	// 3. Conversation prefix — cache a message near the end so the stable
	//    history prefix is cached and only the newest messages are uncached.
	//    Place the breakpoint 2 messages from the end (the "previous turn"
	//    boundary in most agentic loops).
	if len(anthropicReq.Messages) >= 3 {
		idx := len(anthropicReq.Messages) - 2
		msg := &anthropicReq.Messages[idx]
		blocks := toContentBlocks(msg.Content)
		if len(blocks) > 0 {
			blocks[len(blocks)-1].CacheControl = ephemeralCache
			msg.Content = blocks
		}
	}

	return anthropicReq
}

// mergeConsecutiveMessages merges adjacent messages with the same role.
// Anthropic requires strict user/assistant alternation.
func mergeConsecutiveMessages(msgs []anthropicMessage) []anthropicMessage {
	if len(msgs) <= 1 {
		return msgs
	}

	var merged []anthropicMessage
	for _, msg := range msgs {
		if len(merged) > 0 && merged[len(merged)-1].Role == msg.Role {
			// Merge content into the previous message
			prev := &merged[len(merged)-1]
			prevBlocks := toContentBlocks(prev.Content)
			curBlocks := toContentBlocks(msg.Content)
			prev.Content = append(prevBlocks, curBlocks...)
		} else {
			merged = append(merged, msg)
		}
	}
	return merged
}

// toContentBlocks converts a message's content (string or []anthropicContentBlock) to blocks.
func toContentBlocks(content any) []anthropicContentBlock {
	switch v := content.(type) {
	case string:
		if v == "" {
			return nil
		}
		return []anthropicContentBlock{{Type: "text", Text: v}}
	case []anthropicContentBlock:
		return v
	default:
		// Handle the case where JSON unmarshaling produces []interface{}
		if arr, ok := content.([]any); ok {
			var blocks []anthropicContentBlock
			for _, item := range arr {
				if m, ok := item.(map[string]any); ok {
					block := anthropicContentBlock{}
					if t, ok := m["type"].(string); ok {
						block.Type = t
					}
					if t, ok := m["text"].(string); ok {
						block.Text = t
					}
					blocks = append(blocks, block)
				}
			}
			return blocks
		}
		return nil
	}
}

func (p *AnthropicProvider) parseResponse(resp *anthropicResponse) *ChatResponse {
	result := &ChatResponse{
		FinishReason: mapAnthropicStopReason(resp.StopReason),
	}

	var textParts []string
	for _, block := range resp.Content {
		switch block.Type {
		case "text":
			textParts = append(textParts, block.Text)
		case "tool_use":
			args := block.Input
			if len(args) == 0 {
				args = json.RawMessage("{}")
			}
			result.ToolCalls = append(result.ToolCalls, ToolCall{
				ID:   block.ID,
				Name: block.Name,
				Args: args,
			})
		}
	}
	result.Content = strings.Join(textParts, "")

	if resp.Usage != nil {
		logAnthropicUsage(resp.Usage)
		result.Usage = &Usage{
			PromptTokens:     resp.Usage.InputTokens,
			CompletionTokens: resp.Usage.OutputTokens,
			TotalTokens:      resp.Usage.InputTokens + resp.Usage.OutputTokens,
		}
	}

	return result
}

// logAnthropicUsage logs token usage with cache hit/write details.
func logAnthropicUsage(u *anthropicUsage) {
	if u == nil {
		return
	}
	slog.Debug("anthropic usage",
		"input_tokens", u.InputTokens,
		"output_tokens", u.OutputTokens,
		"cache_read", u.CacheReadInputTokens,
		"cache_write", u.CacheCreationInputTokens,
	)
}

// mapAnthropicStopReason maps Anthropic stop reasons to the common format.
func mapAnthropicStopReason(reason string) string {
	switch reason {
	case "end_turn":
		return "stop"
	case "tool_use":
		return "tool_calls"
	case "max_tokens":
		return "length"
	case "":
		return "stop"
	default:
		return reason
	}
}

// isRetryableStatus returns true for HTTP status codes that should be retried.
func isRetryableStatus(status int) bool {
	return status == 429 || status == 529
}

// parseRetryAfter extracts the retry delay from response headers.
// Falls back to 60 seconds if the header is missing or unparseable.
func parseRetryAfter(h http.Header) time.Duration {
	val := h.Get("Retry-After")
	if val == "" {
		return 60 * time.Second
	}
	if secs, err := strconv.Atoi(val); err == nil {
		return time.Duration(secs) * time.Second
	}
	return 60 * time.Second
}

// sleepWithContext sleeps for the given duration, returning early if ctx is cancelled.
func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
