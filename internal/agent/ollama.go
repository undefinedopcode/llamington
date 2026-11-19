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
	"strings"
)

// defaultKeepAlive is how long Ollama keeps the model loaded after a request.
// The server-side prompt (prefix/KV) cache lives only as long as the model
// stays resident: Ollama's own default is 5m, so a pause longer than that
// between turns unloads the model and forces the next turn to re-evaluate the
// entire conversation prefix. 30m keeps the cache warm across normal
// interactive gaps; SwitchModel explicitly unloads the old model, so a longer
// keep_alive does not strand VRAM across model switches.
const defaultKeepAlive = "30m"

// OllamaProvider implements Provider for Ollama's native API.
type OllamaProvider struct {
	baseURL   string
	client    *http.Client
	keepAlive string
}

// NewOllamaProvider creates a new Ollama provider.
func NewOllamaProvider(baseURL string) *OllamaProvider {
	if baseURL == "" {
		baseURL = "http://localhost:11434"
	}
	// Remove trailing /v1 if present (common mistake)
	baseURL = strings.TrimSuffix(baseURL, "/v1")
	baseURL = strings.TrimSuffix(baseURL, "/")

	return &OllamaProvider{
		baseURL:   baseURL,
		client:    &http.Client{},
		keepAlive: defaultKeepAlive,
	}
}

// SetKeepAlive overrides the keep_alive sent on chat requests. Accepts a Go
// duration string ("10m", "24h"); a negative duration ("-1m") keeps the model
// loaded indefinitely. Empty resets to the default.
func (p *OllamaProvider) SetKeepAlive(d string) {
	if d == "" {
		d = defaultKeepAlive
	}
	p.keepAlive = d
}

// ollamaRequest is the request format for Ollama's /api/chat endpoint.
type ollamaRequest struct {
	Model    string          `json:"model"`
	Messages []ollamaMessage `json:"messages"`
	Tools    []ollamaTool    `json:"tools,omitempty"`
	Stream   bool            `json:"stream"`
	Options  *ollamaOptions  `json:"options,omitempty"`
	// KeepAlive keeps the model (and its prompt prefix cache) resident between
	// turns; see defaultKeepAlive.
	KeepAlive string `json:"keep_alive,omitempty"`
}

type ollamaOptions struct {
	NumCtx      int      `json:"num_ctx,omitempty"`
	Temperature *float64 `json:"temperature,omitempty"`
}

type ollamaMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content"`
	Images     []string         `json:"images,omitempty"` // base64-encoded images
	ToolCalls  []ollamaToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

type ollamaToolCall struct {
	ID       string             `json:"id,omitempty"`
	Type     string             `json:"type"`
	Function ollamaFunctionCall `json:"function"`
}

type ollamaFunctionCall struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

type ollamaTool struct {
	Type     string         `json:"type"`
	Function ollamaFunction `json:"function"`
}

type ollamaFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// ollamaResponse is the response format from Ollama's /api/chat endpoint.
type ollamaResponse struct {
	Model      string        `json:"model"`
	CreatedAt  string        `json:"created_at"`
	Message    ollamaMessage `json:"message"`
	Done       bool          `json:"done"`
	DoneReason string        `json:"done_reason,omitempty"`

	// Token counts (only in final response). PromptEvalCount is the full
	// prompt size, including tokens served from the server's prompt prefix
	// cache; PromptEvalCachedCount is the cached portion of it. Cache hits are
	// only visible through the latter.
	PromptEvalCount       int `json:"prompt_eval_count,omitempty"`
	PromptEvalCachedCount int `json:"prompt_eval_cached_count,omitempty"`
	EvalCount             int `json:"eval_count,omitempty"`
}

// Chat implements Provider.Chat for Ollama.
func (p *OllamaProvider) Chat(ctx context.Context, req *ChatRequest) (*ChatResponse, error) {
	ollamaReq := p.buildRequest(req, false)

	body, err := marshalJSON(ollamaReq)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	resp, err := doRequestWithRetry(ctx, p.client, maxHTTPRetries, func() (*http.Request, error) {
		httpReq, err := http.NewRequestWithContext(ctx, "POST", p.baseURL+"/api/chat", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		return httpReq, nil
	})
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("ollama error (%d): %s", resp.StatusCode, string(bodyBytes))
	}

	var ollamaResp ollamaResponse
	if err := json.NewDecoder(resp.Body).Decode(&ollamaResp); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	return p.parseResponse(&ollamaResp), nil
}

// ChatStream implements Provider.ChatStream for Ollama.
func (p *OllamaProvider) ChatStream(ctx context.Context, req *ChatRequest, cb StreamCallback) (*ChatResponse, error) {
	ollamaReq := p.buildRequest(req, true)

	body, err := marshalJSON(ollamaReq)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	resp, err := doRequestWithRetry(ctx, p.client, maxHTTPRetries, func() (*http.Request, error) {
		httpReq, err := http.NewRequestWithContext(ctx, "POST", p.baseURL+"/api/chat", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		return httpReq, nil
	})
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("ollama error (%d): %s", resp.StatusCode, string(bodyBytes))
	}

	slog.Debug("ollama stream started")

	var finalResp *ollamaResponse
	var fullContent strings.Builder
	var allToolCalls []ToolCall

	scanner := bufio.NewScanner(resp.Body)
	// Increase buffer size for large responses
	scanner.Buffer(make([]byte, 1024*1024), 10*1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}

		var chunk ollamaResponse
		if err := json.Unmarshal([]byte(line), &chunk); err != nil {
			continue // Skip malformed lines
		}

		// Accumulate content
		if chunk.Message.Content != "" {
			fullContent.WriteString(chunk.Message.Content)
			if cb != nil {
				cb(StreamChunk{Content: chunk.Message.Content})
			}
		}

		// Accumulate tool calls
		for _, tc := range chunk.Message.ToolCalls {
			toolCall := p.convertToolCall(tc)
			allToolCalls = append(allToolCalls, toolCall)
		}

		if chunk.Done {
			finalResp = &chunk
			slog.Debug("ollama stream done", "reason", chunk.DoneReason, "tool_calls", len(chunk.Message.ToolCalls))
			if cb != nil {
				cb(StreamChunk{Done: true})
			}
		}
	}

	if err := scanner.Err(); err != nil {
		slog.Error("ollama stream error", "error", err)
		return nil, fmt.Errorf("read stream: %w", err)
	}

	if finalResp != nil {
		slog.Debug("ollama stream finished",
			"content_len", fullContent.Len(),
			"tool_calls", len(allToolCalls),
			"prompt_eval", finalResp.PromptEvalCount,
			"prompt_eval_cached", finalResp.PromptEvalCachedCount,
			"eval", finalResp.EvalCount)
	} else {
		slog.Debug("ollama stream finished", "content_len", fullContent.Len(), "tool_calls", len(allToolCalls))
	}

	// Build final response
	result := &ChatResponse{
		Content:      fullContent.String(),
		ToolCalls:    allToolCalls,
		FinishReason: "stop",
	}

	if finalResp != nil {
		if finalResp.DoneReason != "" {
			result.FinishReason = finalResp.DoneReason
		}
		result.Usage = finalResp.usage()
	}

	return result, nil
}

func (p *OllamaProvider) buildRequest(req *ChatRequest, stream bool) *ollamaRequest {
	// Strip "ollama:" prefix if present (mcphost naming convention)
	model := req.Model
	model = strings.TrimPrefix(model, "ollama:")

	slog.Debug("building ollama request", "model", model, "messages", len(req.Messages), "tools", len(req.Tools))

	ollamaReq := &ollamaRequest{
		Model:     model,
		Stream:    stream,
		KeepAlive: p.keepAlive,
	}

	// Convert messages
	for _, msg := range req.Messages {
		ollamaMsg := ollamaMessage{
			Role:       string(msg.Role),
			Content:    msg.Content,
			ToolCallID: msg.ToolCallID,
		}

		// Pass images for user messages (Ollama expects base64 strings).
		for _, img := range msg.Images {
			ollamaMsg.Images = append(ollamaMsg.Images, img.Data)
		}

		// Convert tool calls
		for _, tc := range msg.ToolCalls {
			var args map[string]any
			if len(tc.Args) > 0 {
				json.Unmarshal(tc.Args, &args)
			}
			ollamaMsg.ToolCalls = append(ollamaMsg.ToolCalls, ollamaToolCall{
				ID:   tc.ID,
				Type: "function",
				Function: ollamaFunctionCall{
					Name:      tc.Name,
					Arguments: args,
				},
			})
		}

		ollamaReq.Messages = append(ollamaReq.Messages, ollamaMsg)
	}

	// Convert tools
	for _, tool := range req.Tools {
		slog.Debug("adding tool to request", "name", tool.Name)
		// Ensure parameters is a valid object schema for Ollama
		// Ollama requires both "type":"object" and "properties":{} at minimum
		params := tool.Parameters
		if len(params) == 0 || string(params) == "null" || string(params) == `{"type":""}` {
			params = json.RawMessage(`{"type":"object","properties":{}}`)
		} else if string(params) == `{"type":"object"}` {
			params = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		ollamaReq.Tools = append(ollamaReq.Tools, ollamaTool{
			Type: "function",
			Function: ollamaFunction{
				Name:        tool.Name,
				Description: tool.Description,
				Parameters:  params,
			},
		})
	}

	// Set options
	if req.NumCtx != nil || req.Temperature != nil {
		ollamaReq.Options = &ollamaOptions{}
		if req.NumCtx != nil {
			ollamaReq.Options.NumCtx = *req.NumCtx
		}
		if req.Temperature != nil {
			ollamaReq.Options.Temperature = req.Temperature
		}
	}

	return ollamaReq
}

func (p *OllamaProvider) parseResponse(resp *ollamaResponse) *ChatResponse {
	result := &ChatResponse{
		Content:      resp.Message.Content,
		FinishReason: "stop",
	}

	if resp.DoneReason != "" {
		result.FinishReason = resp.DoneReason
	}

	// Convert tool calls
	for _, tc := range resp.Message.ToolCalls {
		result.ToolCalls = append(result.ToolCalls, p.convertToolCall(tc))
	}

	// Set usage
	if resp.PromptEvalCount > 0 || resp.EvalCount > 0 {
		result.Usage = resp.usage()
	}

	return result
}

// usage converts Ollama's token counts to Usage. Ollama has no explicit cache
// write count: the uncached part of the prompt is evaluated and lands in the
// prefix cache, so it is reported as CacheWriteTokens (a cache miss).
func (r *ollamaResponse) usage() *Usage {
	cached := min(r.PromptEvalCachedCount, r.PromptEvalCount)
	return &Usage{
		PromptTokens:     r.PromptEvalCount,
		CompletionTokens: r.EvalCount,
		TotalTokens:      r.PromptEvalCount + r.EvalCount,
		CacheWriteTokens: r.PromptEvalCount - cached,
		CacheReadTokens:  cached,
	}
}

// cloudDefaultContext is the default context size for cloud-hosted models
// whose model_info doesn't include context_length.
const cloudDefaultContext = 131072

// GetModelContextSize queries Ollama's /api/show to get the model's context window size.
// Returns 0 if the information is unavailable.
func (p *OllamaProvider) GetModelContextSize(model string) int {
	model = strings.TrimPrefix(model, "ollama:")

	reqBody, _ := json.Marshal(map[string]string{"model": model})
	resp, err := p.client.Post(p.baseURL+"/api/show", "application/json", bytes.NewReader(reqBody))
	if err != nil {
		return 0
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0
	}

	var result struct {
		ModelInfo   map[string]json.RawMessage `json:"model_info"`
		RemoteModel string                     `json:"remote_model"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return 0
	}

	// Context length is stored as "<architecture>.context_length"
	for key, val := range result.ModelInfo {
		if strings.HasSuffix(key, ".context_length") {
			var n int
			if json.Unmarshal(val, &n) == nil && n > 0 {
				return n
			}
		}
	}

	// Cloud-hosted models may not populate model_info; use a sensible default
	if result.RemoteModel != "" {
		slog.Debug("cloud model missing context_length, using default", "model", model, "default", cloudDefaultContext)
		return cloudDefaultContext
	}

	return 0
}

func (p *OllamaProvider) convertToolCall(tc ollamaToolCall) ToolCall {
	args, _ := json.Marshal(tc.Function.Arguments)
	id := tc.ID
	if id == "" {
		// Generate an ID if not provided
		id = fmt.Sprintf("call_%s", tc.Function.Name)
	}
	return ToolCall{
		ID:   id,
		Name: tc.Function.Name,
		Args: args,
	}
}
