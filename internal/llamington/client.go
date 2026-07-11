package llamington

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

// Client manages communication with ollama-acp subprocess.
type Client struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	reader *bufio.Reader

	writeMu sync.Mutex
	nextID  atomic.Int64

	// Pending requests waiting for responses
	pending   map[string]chan *jsonrpc.Response
	pendingMu sync.Mutex

	// Method handlers for incoming requests
	handlers   map[string]MethodHandler
	handlersMu sync.RWMutex

	// Channel to send messages to bubbletea
	teaChan chan tea.Msg

	// Tracks in-flight notification goroutines so we can wait for them
	// to finish sending to teaChan before handling responses.
	notifyWG sync.WaitGroup

	// Commands advertised by the agent
	commands []acp.SlashCommand
}

// MethodHandler processes an incoming JSON-RPC request.
type MethodHandler func(ctx context.Context, params json.RawMessage) (any, error)

// ClientOptions configures the ACP client.
type ClientOptions struct {
	Model       string
	ProviderURL string
	APIKey      string
	ContextSize int
}

// NewClient creates a new ACP client by spawning ollama-acp.
func NewClient(acpPath string, opts ClientOptions, teaChan chan tea.Msg) (*Client, error) {
	args := []string{}
	if opts.Model != "" {
		args = append(args, "-model", opts.Model)
	}

	// Pass provider URL via flag - mcphost supports this for all providers including Ollama
	if opts.ProviderURL != "" {
		// Strip /v1 suffix if present (common mistake for Ollama URLs)
		providerURL := strings.TrimSuffix(opts.ProviderURL, "/v1")
		args = append(args, "-provider-url", providerURL)
	}

	if opts.ContextSize > 0 {
		args = append(args, "-context-size", fmt.Sprintf("%d", opts.ContextSize))
	}

	cmd := exec.Command(acpPath, args...)

	// Pass the API key via the child's environment rather than argv so it is
	// not exposed to other local users via ps / /proc/*/cmdline. The server
	// picks it up through config.ResolveAPIKey (OLLAMA_ACP_API_KEY).
	if opts.APIKey != "" {
		cmd.Env = append(os.Environ(), config.APIKeyEnvVar+"="+opts.APIKey)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}

	// Always redirect stderr to prevent subprocess output from corrupting the TUI.
	// Use a log file if specified, otherwise discard.
	stderrLogPath := os.Getenv("OLLAMA_ACP_STDERR_LOG")
	if stderrLogPath != "" {
		stderrLog, err := os.OpenFile(stderrLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err == nil {
			cmd.Stderr = stderrLog
		}
	}
	if cmd.Stderr == nil {
		devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err == nil {
			cmd.Stderr = devNull
		}
	}

	c := &Client{
		cmd:      cmd,
		stdin:    stdin,
		stdout:   stdout,
		reader:   bufio.NewReader(stdout),
		pending:  make(map[string]chan *jsonrpc.Response),
		handlers: make(map[string]MethodHandler),
		teaChan:  teaChan,
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start ollama-acp: %w", err)
	}

	return c, nil
}

// Register registers a handler for an incoming method.
func (c *Client) Register(method string, handler MethodHandler) {
	c.handlersMu.Lock()
	defer c.handlersMu.Unlock()
	c.handlers[method] = handler
}

// Run starts the message processing loop. Call in a goroutine.
func (c *Client) Run(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		msg, err := c.read()
		if err != nil {
			c.teaChan <- DisconnectedMsg{Err: err}
			return err
		}

		if msg.IsResponse() {
			// Wait for in-flight notification goroutines to finish sending
			// to teaChan before unblocking the Prompt() caller. This ensures
			// all chunks are queued before PromptDoneMsg can be generated.
			c.notifyWG.Wait()
			c.handleResponse(msg.AsResponse())
		} else if msg.IsRequest() {
			req := msg.AsRequest()
			if req.IsNotification() {
				c.notifyWG.Add(1)
				go func() {
					defer c.notifyWG.Done()
					c.handleRequest(ctx, req)
				}()
			} else {
				go c.handleRequest(ctx, req)
			}
		}
	}
}

// WaitForNotifications blocks until all in-flight notification goroutines
// have completed sending to teaChan.
func (c *Client) WaitForNotifications() {
	c.notifyWG.Wait()
}

// Call makes a synchronous request to ollama-acp.
func (c *Client) Call(ctx context.Context, method string, params any) (*jsonrpc.Response, error) {
	id := jsonrpc.NewNumberID(c.nextID.Add(1))

	paramsData, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("marshal params: %w", err)
	}

	req := &jsonrpc.Request{
		JSONRPC: jsonrpc.Version,
		ID:      &id,
		Method:  method,
		Params:  paramsData,
	}

	respCh := make(chan *jsonrpc.Response, 1)
	c.pendingMu.Lock()
	c.pending[id.String()] = respCh
	c.pendingMu.Unlock()

	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, id.String())
		c.pendingMu.Unlock()
	}()

	if err := c.write(req); err != nil {
		return nil, fmt.Errorf("write request: %w", err)
	}

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case resp := <-respCh:
		return resp, nil
	}
}

// Notify sends a notification (no response expected).
func (c *Client) Notify(ctx context.Context, method string, params any) error {
	paramsData, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("marshal params: %w", err)
	}

	req := &jsonrpc.Request{
		JSONRPC: jsonrpc.Version,
		Method:  method,
		Params:  paramsData,
	}

	return c.write(req)
}

// Close terminates the subprocess.
func (c *Client) Close() error {
	c.stdin.Close()
	return c.cmd.Wait()
}

// Initialize sends the initialize request.
func (c *Client) Initialize(ctx context.Context) error {
	req := &acp.InitializeRequest{
		ProtocolVersion: acp.FlexibleVersion(acp.ProtocolVersion),
		ClientCapabilities: &acp.ClientCapabilities{
			FS: &acp.FileSystemCapability{
				ReadTextFile:  true,
				WriteTextFile: true,
			},
			Terminal: true,
		},
		ClientInfo: &acp.Implementation{
			Name:    "llamington",
			Version: "0.1.1",
		},
	}

	resp, err := c.Call(ctx, "initialize", req)
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return resp.Error
	}

	// Parse response to get agent capabilities
	var initResp acp.InitializeResponse
	if err := resp.UnmarshalResult(&initResp); err == nil {
		if initResp.AgentCapabilities != nil {
			c.commands = initResp.AgentCapabilities.Commands
		}
	}

	return nil
}

// Commands returns the slash commands advertised by the agent.
func (c *Client) Commands() []acp.SlashCommand {
	return c.commands
}

// NewSession creates a new session.
func (c *Client) NewSession(ctx context.Context, cwd string, mcpServers []acp.MCPServer, hiddenTools []string, maxTurns int, ragConfig *acp.SessionRAGConfig, allowedBashPrefixes []string, autoMode *acp.SessionAutoModeConfig) (string, error) {
	req := &acp.NewSessionRequest{
		CWD:                 cwd,
		MCPServers:          mcpServers,
		HiddenTools:         hiddenTools,
		MaxTurns:            maxTurns,
		RAG:                 ragConfig,
		AllowedBashPrefixes: allowedBashPrefixes,
		AutoMode:            autoMode,
	}

	resp, err := c.Call(ctx, "session/new", req)
	if err != nil {
		return "", err
	}
	if resp.Error != nil {
		return "", resp.Error
	}

	var sessResp acp.NewSessionResponse
	if err := resp.UnmarshalResult(&sessResp); err != nil {
		return "", err
	}
	return sessResp.SessionID, nil
}

// Prompt sends a prompt to the session.
// Returns the stop reason on success.
func (c *Client) Prompt(ctx context.Context, sessionID, text string) (string, error) {
	req := &acp.PromptRequest{
		SessionID: sessionID,
		Prompt: []acp.ContentBlock{
			{Type: "text", Text: text},
		},
	}

	resp, err := c.Call(ctx, "session/prompt", req)
	if err != nil {
		return "", err
	}
	if resp.Error != nil {
		return "", resp.Error
	}

	var promptResp acp.PromptResponse
	if err := resp.UnmarshalResult(&promptResp); err != nil {
		return "", err
	}

	return string(promptResp.StopReason), nil
}

// Cancel cancels the current prompt.
func (c *Client) Cancel(ctx context.Context, sessionID string) error {
	return c.Notify(ctx, "session/cancel", map[string]string{"sessionId": sessionID})
}

// GetSystemPrompt retrieves the current system prompt.
func (c *Client) GetSystemPrompt(ctx context.Context, sessionID string) (string, error) {
	resp, err := c.Call(ctx, "session/get_system_prompt", map[string]string{"sessionId": sessionID})
	if err != nil {
		return "", err
	}
	var result struct {
		Prompt string `json:"prompt"`
	}
	if err := resp.UnmarshalResult(&result); err != nil {
		return "", err
	}
	return result.Prompt, nil
}

// SetSystemPrompt updates the system prompt.
func (c *Client) SetSystemPrompt(ctx context.Context, sessionID, prompt string) error {
	_, err := c.Call(ctx, "session/set_system_prompt", map[string]string{
		"sessionId": sessionID,
		"prompt":    prompt,
	})
	return err
}

// ListPermissions returns the cached permission rules for a session.
func (c *Client) ListPermissions(ctx context.Context, sessionID string) ([]acp.PermissionRuleInfo, error) {
	resp, err := c.Call(ctx, acp.MethodSessionListPermissions, map[string]string{"sessionId": sessionID})
	if err != nil {
		return nil, err
	}
	if resp.Error != nil {
		return nil, resp.Error
	}
	var result acp.ListPermissionsResponse
	if err := resp.UnmarshalResult(&result); err != nil {
		return nil, err
	}
	return result.Rules, nil
}

// ClearPermissions removes the cached permission rules for a session and
// returns how many were removed.
func (c *Client) ClearPermissions(ctx context.Context, sessionID string) (int, error) {
	resp, err := c.Call(ctx, acp.MethodSessionClearPermissions, map[string]string{"sessionId": sessionID})
	if err != nil {
		return 0, err
	}
	if resp.Error != nil {
		return 0, resp.Error
	}
	var result acp.ClearPermissionsResponse
	if err := resp.UnmarshalResult(&result); err != nil {
		return 0, err
	}
	return result.Cleared, nil
}

// LoadContext loads conversation history into the session's agent context.
func (c *Client) LoadContext(ctx context.Context, sessionID string, messages []acp.ContextMessage) error {
	req := acp.SessionLoadRequest{
		SessionID: sessionID,
		Messages:  messages,
	}
	_, err := c.Call(ctx, "session/load_context", req)
	return err
}

// RespondToRequest sends a response for an incoming request.
func (c *Client) RespondToRequest(id *jsonrpc.RequestID, result any) error {
	resp, err := jsonrpc.NewResult(*id, result)
	if err != nil {
		return err
	}
	return c.write(resp)
}

// RespondWithError sends an error response.
func (c *Client) RespondWithError(id *jsonrpc.RequestID, code int, message string) error {
	resp := jsonrpc.NewError(id, code, message, nil)
	return c.write(resp)
}

func (c *Client) read() (*jsonrpc.Message, error) {
	line, err := c.reader.ReadBytes('\n')
	if err != nil {
		return nil, err
	}

	var msg jsonrpc.Message
	if err := json.Unmarshal(line, &msg); err != nil {
		return nil, err
	}
	return &msg, nil
}

func (c *Client) write(msg any) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if _, err := c.stdin.Write(data); err != nil {
		return err
	}
	_, err = c.stdin.Write([]byte("\n"))
	return err
}

func (c *Client) handleResponse(resp *jsonrpc.Response) {
	if resp.ID == nil {
		return
	}

	c.pendingMu.Lock()
	ch, ok := c.pending[resp.ID.String()]
	c.pendingMu.Unlock()

	if ok {
		ch <- resp
	}
}

func (c *Client) handleRequest(ctx context.Context, req *jsonrpc.Request) {
	// Check for session/update notifications first
	if req.Method == "session/update" {
		var notification acp.SessionUpdateNotification
		if err := json.Unmarshal(req.Params, &notification); err == nil {
			c.teaChan <- SessionUpdateMsg{Update: notification.Update}
		}
		return
	}

	// Route to handlers
	c.handlersMu.RLock()
	handler, ok := c.handlers[req.Method]
	c.handlersMu.RUnlock()

	if req.IsNotification() {
		if ok {
			handler(ctx, req.Params)
		}
		return
	}

	// Send as tea.Msg for UI to handle
	switch req.Method {
	case "session/request_permission":
		var permReq acp.RequestPermissionRequest
		if err := json.Unmarshal(req.Params, &permReq); err == nil {
			c.teaChan <- PermissionRequestMsg{
				RequestID: req.ID,
				Request:   permReq,
			}
		}
		return
	case "session/ask_user_question":
		var askReq acp.AskUserQuestionRequest
		if err := json.Unmarshal(req.Params, &askReq); err == nil {
			c.teaChan <- AskUserQuestionMsg{
				RequestID: req.ID,
				Request:   askReq,
			}
		}
		return
	}

	// Try registered handler
	if ok {
		result, err := handler(ctx, req.Params)
		if err != nil {
			c.RespondWithError(req.ID, -32603, err.Error())
		} else {
			c.RespondToRequest(req.ID, result)
		}
		return
	}

	// Method not found
	c.RespondWithError(req.ID, -32601, "method not found: "+req.Method)
}
