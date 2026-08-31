package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/ccperm"
	"github.com/undefinedopcode/ollama-acp/internal/claudetest"
	"github.com/undefinedopcode/ollama-acp/internal/sessiontools"
)

// ClaudeCodeProvider implements Provider by wrapping the Claude Code CLI in
// stream-json mode. Unlike the HTTP providers (Ollama/Anthropic/OpenAI), which
// return a single LLM turn and let this package's agent loop execute tools,
// Claude Code runs its OWN internal agentic loop (Bash/Read/Edit/…) and emits
// a final `result` event when the turn is complete.
//
// Consequently Chat/ChatStream return a ChatResponse with Content set to the
// final result text and NO ToolCalls — claude code already executed them. To
// the agent loop this looks like a turn that finished with FinishReason "stop",
// so our own tool set is never invoked and claude's built-ins are used
// instead. The provider holds a single long-running `claude -p` process
// (with --session-id) so multi-turn conversations stay continuous.
//
// Permission handling: this provider implements ToolEventProvider. When the
// agent sets an OnApproval callback, the provider switches to
// --permission-mode default and routes claude's can_use_tool control_request
// events to that callback, translating the decision back into a
// control_response on stdin. When no OnApproval is set, it falls back to
// --permission-mode bypassPermissions so claude never blocks.
type ClaudeCodeProvider struct {
	opts    ClaudeCodeOptions
	mu      sync.Mutex
	sess    *claudetest.Session
	started bool
	// handler is set per-turn by the agent (via SetToolEventHandler) before
	// Chat/ChatStream. It carries OnToolCall/OnToolResult/OnApproval for the
	// internal tool loop. Accessed under mu.
	handler ToolEventHandler
	// permissionModeResolved records the mode the running session was started
	// with, so a handler change between turns (nil → set) can restart the
	// process with the right mode.
	permissionModeResolved string
	// permListener hosts the Unix socket the ccperm MCP server calls back to.
	// Non-nil only when an OnApproval handler is set (so permissions route).
	permListener *ccperm.Listener
	// ccpermBinary is the resolved path to the ccperm binary used for the
	// current session; recorded so a restart reuses it.
	ccpermBinary string
	// systemPrompt is the system prompt the running session was started with
	// (via --append-system-prompt), so a change between turns triggers a
	// restart (the flag is fixed at spawn time).
	systemPrompt string
	// toolSocketResolved is the SessionToolSocket the running session was
	// started with, so a change between turns (new bridge listener) triggers
	// a restart — the MCP entry bakes the socket path into claude's spawn env.
	toolSocketResolved string
}

// SetToolEventHandler implements ToolEventProvider. The agent calls this
// before each Chat/ChatStream to hand over its tool-lifecycle callbacks. A nil
// handler (or one without OnApproval) means the provider should run with
// bypassPermissions; a handler with OnApproval means route permissions.
func (p *ClaudeCodeProvider) SetToolEventHandler(h ToolEventHandler) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.handler = h
}

// ClaudeCodeOptions configures the claude code CLI subprocess.
type ClaudeCodeOptions struct {
	// Binary is the path to the claude executable. Empty = "claude".
	Binary string
	// WorkingDir is the cwd for the claude process. Empty = current dir.
	WorkingDir string
	// Model selects the claude model (passed as --model). Empty = claude's default.
	Model string
	// PermissionMode overrides the auto-selected permission mode. When empty,
	// the provider picks "default" if an OnApproval handler is set (so
	// permission prompts fire) or "bypassPermissions" otherwise. Set this to
	// force a specific mode (e.g. "acceptEdits", "plan").
	PermissionMode string
	// InitTimeout bounds the wait for the initialize control_response.
	InitTimeout time.Duration
	// TurnTimeout bounds a single Chat/ChatStream call. 0 = no bound (rely on ctx).
	TurnTimeout time.Duration
	// CcpermBinary is the path to the ccperm stdio MCP server binary
	// (cmd/ccperm). Required to route OnApproval; when empty and an OnApproval
	// handler is set, the provider resolves it via exec.LookPath("ccperm") and
	// falls back to a path next to the running binary.
	CcpermBinary string
	// PartialMessages enables --include-partial-messages so claude emits
	// stream_event entries with raw API deltas (text_delta, …). ChatStream
	// then forwards token-by-token chunks instead of one chunk per cumulative
	// assistant snapshot. Recommended when the caller wants live streaming.
	PartialMessages bool
	// ExposeACPTools, when true, adds the ollama-acp-tools stdio MCP server
	// (the companion binary exposing read/edit/bash/grep/…) to claude's
	// --mcp-config so claude can call ollama-acp's tool surface. The binary is
	// resolved via ACPToolsBinary, then GetToolsBinaryPath, then a sibling of
	// the running binary. Use this to let claude operate on the project with
	// the same tool set ollama-acp uses.
	ExposeACPTools bool
	// ACPToolsBinary overrides the ollama-acp-tools binary path. Empty = auto.
	ACPToolsBinary string
	// ExposeToolSurface, when true, exposes the FULL llamington session tool
	// surface (planner, memory, artifacts, cron, workflow, ask_user_question,
	// subagent, plus the file tools) to claude via the session-tool bridge:
	// the ollama-acp-tools binary is spawned in bridge mode, proxying to the
	// socket named by SessionToolSocket. Requires SessionToolSocket and
	// SessionID to be set by the host (the bridge does this); without them the
	// option is ignored. Mutually exclusive with ExposeACPTools — both would
	// register an "acp-tools" server; ExposeToolSurface wins.
	ExposeToolSurface bool
	// SessionToolSocket is the path to the Unix domain socket the bridge hosts
	// for this session (internal/sessiontools). Set by the bridge after it
	// starts its listener; consumed at ensureStarted time, so it participates
	// in the session-restart trigger alongside the system prompt.
	SessionToolSocket string
	// SessionID identifies the llamington session to the bridge listener.
	SessionID string
	// MCPConfig is a map of server-name -> config merged into claude's
	// --mcp-config alongside the ccperm permission server (when permission
	// routing is active). Each value follows the mcpServers shape: {"command",
	// "args", "env"}. Use this to expose additional MCP servers to claude.
	MCPConfig map[string]MCPEntry
}

// MCPEntry is one MCP server in the --mcp-config. It maps to the
// mcpServers.<name> object claude accepts.
type MCPEntry struct {
	Command string         `json:"command"`
	Args    []string       `json:"args,omitempty"`
	Env     map[string]any `json:"env,omitempty"`
}

// NewClaudeCodeProvider constructs a provider that spawns the claude CLI on
// first use. The subprocess is started lazily so constructing the provider is
// cheap and never fails; spawn errors surface from Chat/ChatStream.
func NewClaudeCodeProvider(opts ClaudeCodeOptions) (provs *ClaudeCodeProvider) {
	if opts.InitTimeout == 0 {
		opts.InitTimeout = 20 * time.Second
	}
	return &ClaudeCodeProvider{opts: opts}
}

// SetSessionToolBridge points the provider at the bridge's session-tool
// listener. Must be called before the first Chat/ChatStream (ensureStarted is
// lazy, so a SetupSession-then-set sequence is the norm). A change after the
// session started triggers a restart on the next turn via ensureStarted's
// toolSocketResolved comparison. Implies ExposeToolSurface.
func (p *ClaudeCodeProvider) SetSessionToolBridge(socketPath, sessionID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.opts.ExposeToolSurface = true
	p.opts.SessionToolSocket = socketPath
	p.opts.SessionID = sessionID
}

// resolvePermissionMode picks the --permission-mode value for this turn based
// on the configured override and whether an OnApproval handler is present.
func (p *ClaudeCodeProvider) resolvePermissionMode() string {
	if p.opts.PermissionMode != "" {
		return p.opts.PermissionMode
	}
	if p.handler.OnApproval != nil {
		return "default"
	}
	return "bypassPermissions"
}

// ensureStarted lazily spawns the claude subprocess and runs the initialize
// handshake. The same process is reused for every subsequent Chat call so
// conversation history accumulates inside claude's session. Caller must hold
// the mutex.
//
// If the resolved permission mode, the permission-routing setup, or the system
// prompt changed since the last start, the running process is torn down and a
// fresh one is started, since --permission-mode, --mcp-config, and
// --append-system-prompt are fixed at spawn time.
//
// When an OnApproval handler is set, the provider hosts a Unix domain socket
// (via ccperm.Listener) and passes the ccperm MCP server to claude via
// --mcp-config + --permission-prompt-tool, so claude's internal tool calls
// route to OnApproval. claude runs in subscription mode (no --bare): the
// provider never enables bare mode, which would require an ANTHROPIC_API_KEY;
// API-key auth is handled by the anthropic provider instead.
func (p *ClaudeCodeProvider) ensureStarted(ctx context.Context, systemPrompt string) error {
	wantMode := p.resolvePermissionMode()
	wantPerm := p.handler.OnApproval != nil
	// Restart if the mode, the permission-routing setup, or the system prompt changed.
	if p.started && (p.permissionModeResolved != wantMode || p.wantsPerm() != wantPerm || p.systemPrompt != systemPrompt || p.toolSocketResolved != p.opts.SessionToolSocket) {
		slog.Info("claude code: session config changed, restarting session",
			"mode_from", p.permissionModeResolved, "mode_to", wantMode,
			"perm_from", p.wantsPerm(), "perm_to", wantPerm,
			"system_prompt_changed", p.systemPrompt != systemPrompt,
			"tool_socket_changed", p.toolSocketResolved != p.opts.SessionToolSocket)
		p.teardown()
	}
	if p.started {
		return nil
	}

	// Start the permission socket listener first so the MCP config can
	// reference its path. The listener routes calls to OnApproval.
	var permSocket string
	if wantPerm {
		bin, err := p.resolveCcpermBinary()
		if err != nil {
			return fmt.Errorf("claude code: permission routing: %w", err)
		}
		p.ccpermBinary = bin
		ln, sock, err := ccperm.Listen(p.routePermission)
		if err != nil {
			return fmt.Errorf("claude code: permission socket: %w", err)
		}
		p.permListener = ln
		permSocket = sock
		slog.Info("claude code: permission bridge started", "socket", sock, "binary", p.ccpermBinary)
		go ln.Serve(ctx)
	}

	extra := []string{"--permission-mode", wantMode}
	if p.opts.Model != "" {
		extra = append(extra, "--model", p.opts.Model)
	}
	if systemPrompt != "" {
		extra = append(extra, "--append-system-prompt", systemPrompt)
	}
	// Build the --mcp-config: merge the ccperm permission server (when routing
	// permissions), the ollama-acp-tools server (when requested), and any
	// caller-provided MCPConfig entries. When permission routing is active we
	// must use --strict-mcp-config (so the user's ~/.claude settings don't
	// short-circuit the prompt tool) and --permission-prompt-tool.
	servers := map[string]MCPEntry{}
	if wantPerm {
		servers["ccperm"] = MCPEntry{
			Command: p.ccpermBinary,
			Env:     map[string]any{ccperm.SocketEnvVar: permSocket},
		}
	}
	// The acp-tools server comes in two flavors, both registered under the
	// "acp-tools" name so claude sees them as mcp__acp-tools__* either way:
	//   - bridge mode (ExposeToolSurface + a socket): the binary proxies the
	//     llamington session's full tool surface from the bridge.
	//   - standalone mode (ExposeACPTools): the binary's hardcoded 20 tools.
	// Bridge mode wins when both are requested.
	bridgeMode := p.opts.ExposeToolSurface && p.opts.SessionToolSocket != "" && p.opts.SessionID != ""
	if bridgeMode || p.opts.ExposeACPTools {
		toolsBin := p.opts.ACPToolsBinary
		if toolsBin == "" {
			toolsBin = p.resolveACPToolsBinary()
		}
		toolsEnv := map[string]any{}
		if p.opts.WorkingDir != "" {
			toolsEnv["ACP_SESSION_CWD"] = p.opts.WorkingDir
		}
		if bridgeMode {
			toolsEnv[sessiontools.SocketEnvVar] = p.opts.SessionToolSocket
			toolsEnv[sessiontools.SessionEnvVar] = p.opts.SessionID
		}
		servers["acp-tools"] = MCPEntry{
			Command: toolsBin,
			Env:     toolsEnv,
		}
	}
	for name, e := range p.opts.MCPConfig {
		if name == "ccperm" || name == "acp-tools" {
			continue // reserved
		}
		servers[name] = e
	}
	if wantPerm || bridgeMode || p.opts.ExposeACPTools || len(p.opts.MCPConfig) > 0 {
		mcpCfg := map[string]any{"mcpServers": servers}
		cfgBytes, _ := json.Marshal(mcpCfg)
		extra = append(extra, "--strict-mcp-config", "--mcp-config", string(cfgBytes))
		if wantPerm {
			extra = append(extra, "--permission-prompt-tool", ccperm.ToolName("ccperm"))
		}
	}
	sopts := claudetest.Options{
		Binary:                p.opts.Binary,
		WorkingDir:            p.opts.WorkingDir,
		Verbose:               true,
		IncludePartialMessages: p.opts.PartialMessages,
		ExtraArgs:             extra,
	}
	sess, err := claudetest.Start(ctx, sopts)
	if err != nil {
		p.teardown()
		return fmt.Errorf("claude code: start: %w", err)
	}
	p.sess = sess
	if _, err := sess.Initialize(ctx, p.opts.InitTimeout); err != nil {
		p.teardown()
		return fmt.Errorf("claude code: initialize: %w", err)
	}
	// When the permission bridge is active, claude spawns the ccperm MCP
	// subprocess during init. Give it a brief moment to connect before we send
	// the first user message, or claude may exit early (EOF) if the server
	// isn't ready yet.
	if wantPerm {
		time.Sleep(1500 * time.Millisecond)
	}
	p.started = true
	p.permissionModeResolved = wantMode
	p.systemPrompt = systemPrompt
	p.toolSocketResolved = p.opts.SessionToolSocket
	return nil
}

// Model returns the model name passed to claude's --model flag. Empty means
// claude's CLI default. Read under the mutex so it is safe to call
// concurrently with a running turn.
func (p *ClaudeCodeProvider) Model() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.opts.Model
}

// wantsPerm reports whether the running session was set up with the permission
// bridge (a non-nil permListener).
func (p *ClaudeCodeProvider) wantsPerm() bool { return p.permListener != nil }

// teardown closes the session and the permission listener, resetting to the
// pre-start state so ensureStarted can start fresh. Caller must hold the mutex.
func (p *ClaudeCodeProvider) teardown() {
	if p.sess != nil {
		p.sess.Close()
		p.sess = nil
	}
	if p.permListener != nil {
		p.permListener.Close()
		p.permListener = nil
	}
	p.started = false
}

// resolveCcpermBinary finds the ccperm stdio MCP server binary: the configured
// path, then PATH lookup, then a sibling of the running binary. Returns an
// absolute, cleaned path so claude's mcp-config loader can find it regardless
// of the cwd it resolves relative paths against.
func (p *ClaudeCodeProvider) resolveCcpermBinary() (string, error) {
	if p.opts.CcpermBinary != "" {
		if abs, err := filepath.Abs(p.opts.CcpermBinary); err == nil {
			if _, err := os.Stat(abs); err == nil {
				return abs, nil
			}
		}
	}
	if bin, err := exec.LookPath("ccperm"); err == nil {
		if abs, err := filepath.Abs(bin); err == nil {
			return abs, nil
		}
		return bin, nil
	}
	if exe, err := os.Executable(); err == nil {
		sibling := filepath.Join(filepath.Dir(exe), "ccperm")
		if _, err := os.Stat(sibling); err == nil {
			return sibling, nil
		}
	}
	return "", fmt.Errorf("ccperm binary not found (set CcpermBinary or put ccperm on PATH)")
}

// resolveACPToolsBinary finds the ollama-acp-tools stdio MCP server binary,
// mirroring resolveCcpermBinary: configured path, then GetToolsBinaryPath,
// then a sibling of the running binary. Returns an absolute path.
func (p *ClaudeCodeProvider) resolveACPToolsBinary() string {
	if bin := GetToolsBinaryPath(); bin != "ollama-acp-tools" {
		if abs, err := filepath.Abs(bin); err == nil {
			return abs
		}
		return bin
	}
	if bin, err := exec.LookPath("ollama-acp-tools"); err == nil {
		if abs, err := filepath.Abs(bin); err == nil {
			return abs
		}
		return bin
	}
	// Fallback to sibling of the running binary (test builds co-locate).
	if exe, err := os.Executable(); err == nil {
		sibling := filepath.Join(filepath.Dir(exe), "ollama-acp-tools")
		if _, err := os.Stat(sibling); err == nil {
			return sibling
		}
	}
	return "ollama-acp-tools"
}

// routePermission is the ccperm.Listener handler: it converts the socket
// Request into a ToolCall and calls OnApproval, returning the decision. It
// reads p.handler under the mutex (OnApproval may be set per-turn).
func (p *ClaudeCodeProvider) routePermission(req ccperm.Request) ccperm.Response {
	p.mu.Lock()
	h := p.handler
	p.mu.Unlock()
	if h.OnApproval == nil {
		// Defensive: no handler → allow (shouldn't happen; we only start the
		// listener when OnApproval is set).
		return ccperm.Response{Behavior: "allow"}
	}
	var input json.RawMessage
	if req.Input != nil {
		input, _ = json.Marshal(req.Input)
	}
	call := ToolCall{ID: req.ToolUseID, Name: req.ToolName, Args: input}
	approved, reason, err := h.OnApproval(call)
	if err != nil {
		return ccperm.Response{Behavior: "deny", Message: err.Error()}
	}
	if !approved {
		return ccperm.Response{Behavior: "deny", Message: reason}
	}
	return ccperm.Response{Behavior: "allow", UpdatedInput: req.Input}
}

// lastUserMessageReq extracts the most recent user message text and its images
// from the request. Claude code is stateful via --session-id, so only the new
// user turn is sent; prior history is already in claude's session.
func lastUserMessageReq(req *ChatRequest) (text string, images []ImageContent, err error) {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		m := req.Messages[i]
		if m.Role == RoleUser {
			if m.Content == "" && len(m.Images) == 0 {
				continue
			}
			return m.Content, m.Images, nil
		}
	}
	return "", nil, fmt.Errorf("claude code: no user message in request")
}

// systemPromptFromReq extracts the leading system message, if any. Claude code
// receives it via --append-system-prompt (added on top of claude's defaults),
// fixed at spawn time.
func systemPromptFromReq(req *ChatRequest) string {
	if len(req.Messages) == 0 {
		return ""
	}
	if req.Messages[0].Role == RoleSystem {
		return req.Messages[0].Content
	}
	return ""
}

// Chat implements Provider.Chat. It sends the latest user turn to the running
// claude process and blocks until the terminal `result` event, returning the
// final text. Tool calls are not surfaced (claude runs its own). Streaming
// chunks are not delivered — use ChatStream for incremental output.
func (p *ClaudeCodeProvider) Chat(ctx context.Context, req *ChatRequest) (*ChatResponse, error) {
	return p.run(ctx, req, nil)
}

// ChatStream implements Provider.ChatStream. It behaves like Chat but forwards
// each assistant text delta to cb as it arrives.
func (p *ClaudeCodeProvider) ChatStream(ctx context.Context, req *ChatRequest, cb StreamCallback) (*ChatResponse, error) {
	return p.run(ctx, req, cb)
}

// snapshotDelta computes the new text to stream from a cumulative `--verbose`
// assistant snapshot, given the previous snapshot (prev) and how many bytes
// have already been emitted for the current message (emitted).
//
// With --verbose, each `assistant` event is the FULL cumulative snapshot of the
// CURRENT assistant message — text grows monotonically within one message, so
// the new suffix is text[emitted:]. But a turn with tool calls produces
// MULTIPLE assistant messages (msg #1 with text+tool_use → tool_result →
// msg #2 with text → …). The snapshot of msg #2 does NOT include msg #1's text,
// so continuing to slice from the stale `emitted` offset would drop the first
// N bytes of the new message — the "assistant reply starts mid-sentence after
// a tool call" bug.
//
// snapshotDelta detects the message boundary: when `text` is not a continuation
// of `prev` (prev is non-empty and not a prefix of text), it reports isNewMsg
// so the caller resets emitted to 0 and streams the whole new message. When
// partial messages are active, the snapshot path must not re-stream text that
// was already delivered token-by-token via stream_event, so it returns "" for
// the delta (emitted still tracks the partial stream to keep the boundary
// detection consistent).
func snapshotDelta(prev, text string, emitted int, partialMessages bool) (delta string, isNewMsg bool) {
	if prev != "" && !strings.HasPrefix(text, prev) {
		// Message boundary: `text` is the snapshot of a NEW assistant message
		// (e.g. the reply after a tool call), not a continuation of `prev`.
		// The stale `emitted` offset belongs to the previous message, so the
		// new message streams from offset 0.
		isNewMsg = true
		emitted = 0
	}
	if partialMessages {
		return "", isNewMsg
	}
	if len(text) > emitted {
		return text[emitted:], isNewMsg
	}
	return "", isNewMsg
}

// run is the shared core: lazy-start, send the user turn, drain events until
// the result, streaming text deltas to cb when non-nil. It also forwards
// claude's internal tool calls/results to the handler (if set) and routes
// permission prompts (can_use_tool control_requests) through OnApproval.
func (p *ClaudeCodeProvider) run(ctx context.Context, req *ChatRequest, cb StreamCallback) (*ChatResponse, error) {
	sysPrompt := systemPromptFromReq(req)
	p.mu.Lock()
	if err := p.ensureStartedLocked(ctx, sysPrompt); err != nil {
		p.mu.Unlock()
		return nil, err
	}
	sess := p.sess
	handler := p.handler
	p.mu.Unlock()

	prompt, images, err := lastUserMessageReq(req)
	if err != nil {
		return nil, err
	}

	turnCtx := ctx
	var cancel context.CancelFunc
	if p.opts.TurnTimeout > 0 {
		turnCtx, cancel = context.WithTimeout(ctx, p.opts.TurnTimeout)
		defer cancel()
	}
	// turnCtx bounds the read loop below (NextCtx aborts on turnCtx.Done()). It
	// does NOT own the subprocess: claude is started with context.Background()
	// (see claudetest.Start) so a turn timeout or the per-turn prompt context
	// being cancelled at the end of session.Prompt does not kill the process —
	// it only bails out of the current read, leaving claude alive for the next
	// turn.

	// Send the user turn. When images are attached, claude's stream-json input
	// requires content to be an array of content blocks (text + image), per
	// the Anthropic Messages API ContentBlockParam shape — geany's old
	// cli_session.c built exactly this. A plain string is fine otherwise.
	if len(images) > 0 {
		blocks := []claudetest.ContentBlockInput{
			{Type: "text", Text: prompt},
		}
		for _, img := range images {
			media := img.MediaType
			if media == "" {
				media = "image/png"
			}
			blocks = append(blocks, claudetest.ContentBlockInput{
				Type:   "image",
				Source: &claudetest.ImageSource{Type: "base64", MediaType: media, Data: img.Data},
			})
		}
		if err := sess.SendUserBlocks(blocks); err != nil {
			return nil, fmt.Errorf("claude code: send user: %w", err)
		}
	} else {
		if err := sess.SendUser(prompt); err != nil {
			return nil, fmt.Errorf("claude code: send user: %w", err)
		}
	}

	// With --verbose each assistant event is the FULL cumulative snapshot. We
	// stream only the newly-seen trailing text by remembering how much we've
	// already emitted.
	var (
		emitted       int
		finalText     string
		// toolUseByID maps tool_use IDs to their ToolCall so we can pair the
		// tool_result user events with the originating call for OnToolResult.
		toolUseByID = make(map[string]ToolCall)
		// seenToolUse tracks tool_use IDs we've already fired OnToolCall for,
		// since --verbose snapshots repeat them across assistant events.
		seenToolUse = make(map[string]bool)
	)
	for {
		if turnCtx.Err() != nil {
			return nil, turnCtx.Err()
		}
		// NextCtx aborts the read on turnCtx cancellation WITHOUT killing the
		// subprocess: the claude process is long-lived and reused across
		// turns, but the per-turn prompt context is cancelled at the end of
		// session.Prompt. Using Next (a plain blocking read) would either
		// block forever past the turn or, with the old exec.CommandContext
		// wiring, get the process killed on cancel. NextCtx lets us bail
		// out of a cancelled turn while leaving claude running for the next.
		ev, err := sess.NextCtx(turnCtx)
		if err != nil {
			return nil, fmt.Errorf("claude code: read event: %w", err)
		}
		switch ev.Type {
		case "system":
			// system/init etc. — informational.
		case "stream_event":
			// Only emitted with --include-partial-messages. Forward text deltas
			// to the streaming callback for token-by-token output. The
			// cumulative assistant snapshot still arrives separately and is
			// used to track tool_use blocks + finalText; we DON'T stream from
			// the snapshot when partial messages are active (it would double-
			// stream the same text).
			if cb == nil {
				continue
			}
			var se claudetest.StreamEvent
			if err := json.Unmarshal(ev.Raw, &se); err != nil {
				continue
			}
			if se.Event.Type != "content_block_delta" {
				continue
			}
			var d claudetest.StreamDelta
			if err := json.Unmarshal(se.Event.Delta, &d); err != nil {
				continue
			}
			if d.Type == "text_delta" && d.Text != "" {
				cb(StreamChunk{Content: d.Text})
				// Track emitted text so the assistant-snapshot path doesn't
				// re-stream it (partial mode streams the canonical text).
				emitted += len(d.Text)
			}
		case "control_request":
			// CC is asking for permission to use a tool (can_use_tool) or, less
			// commonly, another host-callback subtype. Route can_use_tool to
			// OnApproval; ignore unknown subtypes (they'll time out on CC's side).
			p.handleControlRequest(ctx, ev, sess, handler)
		case "assistant":
			var a claudetest.AssistantEvent
			if err := json.Unmarshal(ev.Raw, &a); err != nil {
				continue
			}
			text := a.TextBlocks()
			delta, isNewMsg := snapshotDelta(finalText, text, emitted, p.opts.PartialMessages)
			if isNewMsg {
				emitted = 0
			}
			finalText = text
			// Stream the delta beyond what we've already emitted. With
			// cumulative snapshots (no partial messages), text only grows
			// within a message and the new suffix is text[emitted:]. With
			// partial messages active, text deltas were already streamed via
			// stream_event, so emitted tracks them and the delta is empty
			// (avoid double-stream).
			if cb != nil && delta != "" {
				cb(StreamChunk{Content: delta})
			}
			if len(text) > emitted {
				emitted = len(text)
			}
			// Forward any tool_use blocks to OnToolCall (once each).
			if handler.OnToolCall != nil {
				for _, b := range a.Blocks() {
					if b.Type != "tool_use" || seenToolUse[b.ID] {
						continue
					}
					seenToolUse[b.ID] = true
					tc := ToolCall{ID: b.ID, Name: b.Name, Args: json.RawMessage(b.Input)}
					toolUseByID[b.ID] = tc
					handler.OnToolCall(tc)
				}
			}
		case "user":
			// tool_result echo — claude ran a tool; pair with the originating
			// call and forward to OnToolResult if set.
			if handler.OnToolResult != nil {
				p.forwardToolResult(ev, toolUseByID, handler)
			}
		case "result":
			var r claudetest.ResultEvent
			if err := json.Unmarshal(ev.Raw, &r); err != nil {
				return nil, fmt.Errorf("claude code: parse result: %w", err)
			}
			r.Raw = ev.Raw
			if r.IsError {
				return nil, fmt.Errorf("claude code: turn failed: %s", r.UnwrapResult())
			}
			// Prefer the unwrapped result text; fall back to streamed text.
			out := r.UnwrapResult()
			if out == "" {
				out = finalText
			}
			if cb != nil {
				cb(StreamChunk{Done: true})
			}
			return &ChatResponse{
				Content:      out,
				FinishReason: "stop",
				Usage:        claudeUsageFromResult(r),
			}, nil
		}
	}
}

// handleControlRequest routes a can_use_tool control_request to the OnApproval
// handler and writes the decision back as a control_response on stdin. If no
// handler is set, it allows the call (the session should be running with
// bypassPermissions in that case, so this is a defensive default).
func (p *ClaudeCodeProvider) handleControlRequest(ctx context.Context, ev *claudetest.Event, sess *claudetest.Session, h ToolEventHandler) {
	var creq claudetest.ControlRequestEvent
	if err := json.Unmarshal(ev.Raw, &creq); err != nil {
		slog.Debug("claude code: parse control_request failed", "error", err)
		return
	}
	creq.Raw = ev.Raw
	subtype, fields := creq.Request()
	if subtype != "can_use_tool" {
		slog.Debug("claude code: ignoring non-can_use_tool control_request", "subtype", subtype)
		return
	}
	// Build the ToolCall the handler expects.
	toolName, _ := fields["tool"].(string)
	var input json.RawMessage
	if v, ok := fields["input"]; ok {
		b, err := json.Marshal(v)
		if err == nil {
			input = b
		}
	}
	toolUseID, _ := fields["toolUseID"].(string)
	if toolUseID == "" {
		toolUseID, _ = fields["tool_use_id"].(string)
	}
	call := ToolCall{ID: toolUseID, Name: toolName, Args: input}

	// Ask the host. No handler → allow (defensive; should be bypassPermissions).
	if h.OnApproval == nil {
		_ = sess.SendControlResponse(creq.RequestID, "can_use_tool", true, "", nil)
		return
	}
	approved, reason, err := h.OnApproval(call)
	if err != nil {
		// Treat an error as a deny with the error message.
		reason = err.Error()
		approved = false
	}
	_ = sess.SendControlResponse(creq.RequestID, "can_use_tool", approved, reason, nil)
}

// forwardToolResult extracts tool_result blocks from a `user` event and fires
// OnToolResult, pairing each with its originating tool_use call.
func (p *ClaudeCodeProvider) forwardToolResult(ev *claudetest.Event, toolUseByID map[string]ToolCall, h ToolEventHandler) {
	var ue struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(ev.Raw, &ue); err != nil {
		return
	}
	// content is polymorphic: string, array, or null. Only arrays carry
	// tool_result blocks.
	if len(ue.Message.Content) == 0 || ue.Message.Content[0] != '[' {
		return
	}
	var blocks []struct {
		Type      string          `json:"type"`
		ToolUseID string          `json:"tool_use_id"`
		Content   json.RawMessage `json:"content"`
		IsError   bool            `json:"is_error"`
	}
	if err := json.Unmarshal(ue.Message.Content, &blocks); err != nil {
		return
	}
	for _, b := range blocks {
		if b.Type != "tool_result" {
			continue
		}
		call, ok := toolUseByID[b.ToolUseID]
		if !ok {
			call = ToolCall{ID: b.ToolUseID}
		}
		// content may be a string or an array of text blocks; collapse to text.
		result := collapseToolResultContent(b.Content)
		h.OnToolResult(call, result, "", b.IsError)
	}
}

// collapseToolResultContent turns a polymorphic tool_result content field
// (string, array of {type:text,text}, or null) into a flat string.
func collapseToolResultContent(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		var sb strings.Builder
		for _, b := range blocks {
			sb.WriteString(b.Text)
		}
		return sb.String()
	}
	return string(raw)
}

// claudeUsageFromResult maps the result event's modelUsage into our Usage. We
// sum across models (claude may use a fast model for routing + the main model
// for the answer).
func claudeUsageFromResult(r claudetest.ResultEvent) *Usage {
	// The result event's top-level usage field (claude 2.1.x) is the richest
	// source; modelUsage is keyed by model. We sum input/output across models.
	type modelUsage struct {
		InputTokens              int `json:"inputTokens"`
		OutputTokens             int `json:"outputTokens"`
		CacheReadInputTokens     int `json:"cacheReadInputTokens"`
		CacheCreationInputTokens int `json:"cacheCreationInputTokens"`
	}
	// Re-parse the raw event for the usage field (ResultEvent doesn't expose it).
	var raw struct {
		Usage struct {
			InputTokens              int `json:"input_tokens"`
			OutputTokens             int `json:"output_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
		} `json:"usage"`
		ModelUsage map[string]modelUsage `json:"modelUsage"`
	}
	_ = json.Unmarshal(r.Raw, &raw)
	// Prefer the top-level usage; fall back to summing modelUsage.
	u := &Usage{
		PromptTokens:     raw.Usage.InputTokens,
		CompletionTokens: raw.Usage.OutputTokens,
		CacheWriteTokens: raw.Usage.CacheCreationInputTokens,
		CacheReadTokens:  raw.Usage.CacheReadInputTokens,
	}
	if u.PromptTokens == 0 && u.CompletionTokens == 0 && len(raw.ModelUsage) > 0 {
		for _, mu := range raw.ModelUsage {
			u.PromptTokens += mu.InputTokens + mu.CacheReadInputTokens
			u.CompletionTokens += mu.OutputTokens
			u.CacheWriteTokens += mu.CacheCreationInputTokens
			u.CacheReadTokens += mu.CacheReadInputTokens
		}
	}
	u.TotalTokens = u.PromptTokens + u.CompletionTokens
	if u.PromptTokens == 0 && u.CompletionTokens == 0 {
		return nil
	}
	return u
}

// Close tears down the underlying claude subprocess. Safe to call multiple
// times. It is NOT required to call this — the subprocess is killed when the
// context passed to Start is cancelled — but explicit close lets the provider
// be reused with a fresh session after a failure.
func (p *ClaudeCodeProvider) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.teardown()
	return nil
}

// ensureStartedLocked is the locked guard for ensureStarted. It keeps the
// mutex held across spawn + initialize so concurrent Chat calls don't race
// the startup. The systemPrompt is extracted from the ChatRequest by the
// caller (run) so ensureStarted can restart when it changes.
func (p *ClaudeCodeProvider) ensureStartedLocked(ctx context.Context, systemPrompt string) error {
	if p.started && p.systemPrompt == systemPrompt {
		return nil
	}
	if err := p.ensureStarted(ctx, systemPrompt); err != nil {
		slog.Warn("claude code provider failed to start", "error", err)
		return err
	}
	return nil
}

// ClaudeModelSpec strips any "claude:" / "claude-code:" prefix from a model
// spec and returns the model name to pass to --model. Empty result means "use
// claude's default".
func ClaudeModelSpec(modelSpec string) string {
	for _, p := range []string{"claude-code:", "claude:"} {
		if strings.HasPrefix(modelSpec, p) {
			return strings.TrimPrefix(modelSpec, p)
		}
	}
	return modelSpec
}