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

// Client manages communication with an ollama-acp engine over line-delimited
// JSON-RPC. The transport is abstracted behind a reader/writer pair plus a
// close callback, so the same client logic drives either a spawned ollama-acp
// subprocess (its stdout/stdin pipes) or an in-process engine (io.Pipe pairs).
// Nothing above this type needs to know which mode is in use.
type Client struct {
	reader *bufio.Reader
	writer io.Writer

	// closeFn releases the underlying transport (subprocess or in-process
	// engine). It is set by the constructor for each mode.
	closeFn func() error

	writeMu sync.Mutex
	nextID  atomic.Int64

	// closing is set by Close so the Run loop can distinguish an intentional
	// teardown (model switch / shutdown) from an unexpected disconnect and
	// suppress the DisconnectedMsg that would otherwise quit the TUI.
	closing atomic.Bool

	// Pending requests waiting for responses
	pending   map[string]chan *jsonrpc.Response
	pendingMu sync.Mutex

	// Method handlers for incoming requests
	handlers   map[string]MethodHandler
	handlersMu sync.RWMutex

	// Channel to send messages to bubbletea
	teaChan chan tea.Msg

	// tee, when set, receives a copy of every session/update notification and
	// every permission or question request before it is pushed to the UI.
	// It is how Llamington Remote mirrors the session to a phone.
	tee func(json.RawMessage)

	// Tracks in-flight notification goroutines so we can wait for them
	// to finish sending to teaChan before handling responses.
	notifyWG sync.WaitGroup

	// Commands advertised by the agent
	commands []acp.SlashCommand
	// Commands particular to the current session (its skills), from
	// session/new. Guarded by sessionCmdMu: NewSession runs off the UI
	// goroutine.
	sessionCmdMu    sync.Mutex
	sessionCommands []acp.SlashCommand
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

// newClient builds a Client over an arbitrary transport: a reader the client
// reads JSON-RPC messages from, a writer it writes to, and a closeFn that tears
// the transport down. This is the single seam that keeps the JSON-RPC logic
// (Call/Notify/Run and all the session methods) independent of how the
// transport was created.
func newClient(r io.Reader, w io.Writer, closeFn func() error, teaChan chan tea.Msg) *Client {
	return &Client{
		reader:   bufio.NewReader(r),
		writer:   w,
		closeFn:  closeFn,
		pending:  make(map[string]chan *jsonrpc.Response),
		handlers: make(map[string]MethodHandler),
		teaChan:  teaChan,
	}
}

// NewClient creates a new ACP client by spawning an external ollama-acp binary
// and speaking JSON-RPC over its stdio pipes. This is the compatibility path
// for a separately-built/updated server; the default mode is in-process (see
// NewInProcessClient), which needs no external binary and never places the API
// key on a child's argv or environment.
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

	closeFn := func() error {
		stdin.Close()
		return cmd.Wait()
	}
	c := newClient(stdout, stdin, closeFn, teaChan)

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
			// Suppress the disconnect signal when we closed the transport
			// intentionally (model switch or shutdown); otherwise it would quit.
			if !c.closing.Load() {
				c.teaChan <- DisconnectedMsg{Err: err}
			}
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

// Close tears down the underlying transport (subprocess or in-process engine)
// via the mode-specific close callback. Safe to call more than once.
func (c *Client) Close() error {
	c.closing.Store(true)
	if c.closeFn == nil {
		return nil
	}
	fn := c.closeFn
	c.closeFn = nil
	return fn()
}

// IsClosing reports whether Close has been called. Callers that run the read
// loop can use this to avoid reporting an intentional teardown as a disconnect.
func (c *Client) IsClosing() bool {
	return c.closing.Load()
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
			Version: Version,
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

// Commands returns the slash commands advertised by the agent, followed by
// the current session's own (its skills) that don't clash with them.
func (c *Client) Commands() []acp.SlashCommand {
	c.sessionCmdMu.Lock()
	extra := c.sessionCommands
	c.sessionCmdMu.Unlock()
	if len(extra) == 0 {
		return c.commands
	}
	out := append([]acp.SlashCommand(nil), c.commands...)
	seen := map[string]bool{}
	for _, cmd := range out {
		seen[cmd.Name] = true
	}
	for _, cmd := range extra {
		if !seen[cmd.Name] {
			seen[cmd.Name] = true
			out = append(out, cmd)
		}
	}
	return out
}

// NewSession creates a new session.
func (c *Client) NewSession(ctx context.Context, cwd string, mcpServers []acp.MCPServer, hiddenTools []string, allowedTools []string, maxTurns int, ragConfig *acp.SessionRAGConfig, allowedBashPrefixes []string, autoMode *acp.SessionAutoModeConfig, visionProxy *acp.SessionVisionProxyConfig, subagentDepth int, extraToolsTag string) (string, error) {
	req := &acp.NewSessionRequest{
		CWD:                 cwd,
		MCPServers:          mcpServers,
		HiddenTools:         hiddenTools,
		AllowedTools:        allowedTools,
		MaxTurns:            maxTurns,
		RAG:                 ragConfig,
		AllowedBashPrefixes: allowedBashPrefixes,
		AutoMode:            autoMode,
		VisionProxy:         visionProxy,
		SubagentDepth:       subagentDepth,
		ExtraToolsTag:       extraToolsTag,
	}
	return c.CreateSession(ctx, req)
}

// CreateSession creates a session from a full session/new request.
func (c *Client) CreateSession(ctx context.Context, req *acp.NewSessionRequest) (string, error) {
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
	c.sessionCmdMu.Lock()
	c.sessionCommands = sessResp.Commands
	c.sessionCmdMu.Unlock()
	return sessResp.SessionID, nil
}

// Prompt sends a prompt to the session.
// images may be nil if there are no images.
// Returns the stop reason on success.
func (c *Client) Prompt(ctx context.Context, sessionID, text string, images []acp.ImageSource) (string, error) {
	blocks := make([]acp.ContentBlock, 0, 1+len(images))
	blocks = append(blocks, acp.ContentBlock{Type: "text", Text: text})
	for _, img := range images {
		blocks = append(blocks, acp.ContentBlock{
			Type: "image",
			Source: &acp.ImageSource{
				Type:      img.Type,
				MediaType: img.MediaType,
				Data:      img.Data,
			},
		})
	}
	req := &acp.PromptRequest{
		SessionID: sessionID,
		Prompt:    blocks,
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

	if _, err := c.writer.Write(data); err != nil {
		return err
	}
	_, err = c.writer.Write([]byte("\n"))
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

// SetTee installs a function that receives a copy of each session/update
// notification and each human-facing request (session/request_permission,
// session/ask_user_question) as the JSON-RPC frame it arrived in. It is
// called on the read goroutine and must not block.
func (c *Client) SetTee(tee func(json.RawMessage)) {
	c.tee = tee
}

func (c *Client) teeRequest(req *jsonrpc.Request) {
	if c.tee == nil {
		return
	}
	if data, err := json.Marshal(req); err == nil {
		c.tee(data)
	}
}

func (c *Client) handleRequest(ctx context.Context, req *jsonrpc.Request) {
	// Check for session/update notifications first
	if req.Method == "session/update" {
		c.teeRequest(req)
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
		c.teeRequest(req)
		var permReq acp.RequestPermissionRequest
		if err := json.Unmarshal(req.Params, &permReq); err == nil {
			c.teaChan <- PermissionRequestMsg{
				RequestID: req.ID,
				Request:   permReq,
			}
		}
		return
	case "session/ask_user_question":
		c.teeRequest(req)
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
