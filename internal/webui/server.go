// Package webui provides an HTTP server with WebSocket-based JSON-RPC transport
// for the Llamington web UI. It embeds the React frontend (when built) and
// supports a dev mode that serves from disk for live-reload workflows.
package webui

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/undefinedopcode/ollama-acp/internal/artifacts"
	"github.com/undefinedopcode/ollama-acp/internal/bridge"
	"github.com/undefinedopcode/ollama-acp/internal/clientops"
	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/core"
	"github.com/undefinedopcode/ollama-acp/internal/mcpserver"
	"github.com/undefinedopcode/ollama-acp/internal/memory"
	"github.com/undefinedopcode/ollama-acp/internal/transport"
	"github.com/undefinedopcode/ollama-acp/internal/workflows"
	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

//go:embed dist/*
var embeddedFrontend embed.FS

// DistFS returns the built web app rooted at its index.html, for other
// servers that embed the same app (the remote hub serves it at /remote).
func DistFS() fs.FS {
	sub, err := fs.Sub(embeddedFrontend, "dist")
	if err != nil {
		return embeddedFrontend
	}
	return sub
}

// Server serves the web UI over HTTP.
type Server struct {
	cfg           *config.Config
	devDir        string // non-empty = serve from disk (dev mode)
	addr          string
	listener      net.Listener
	httpSrv       *http.Server
	upgrader      websocket.Upgrader
	artifactStore *artifacts.Manager   // shared; serves /artifact/<uuid>
	workflowStore bridge.WorkflowStore // shared; backs workflow.* tools
	browserStore  bridge.BrowserStore  // shared; backs browser.* tools (dedicated Chrome)
	memoryStore   *memory.Manager      // shared; serves memory_list to the browser
	mu            sync.Mutex
	closed        bool
}

// New creates a new web UI server. If devDir is non-empty, static files are
// served from that directory (with CORS headers for Vite dev server). Otherwise
// they are served from the embedded dist/ filesystem.
func New(cfg *config.Config, addr, devDir string) *Server {
	s := &Server{
		cfg:    cfg,
		devDir: devDir,
		addr:   addr,
	}
	s.upgrader = websocket.Upgrader{
		CheckOrigin: s.checkOrigin,
	}
	return s
}

// checkOrigin validates WebSocket upgrade requests. It accepts connections from
// localhost origins (the server binds to 127.0.0.1 by default) and, in dev mode,
// from the Vite dev server origin (localhost:5173). All other origins are
// rejected to prevent cross-site WebSocket hijacking when the server is
// accidentally exposed on a non-localhost interface.
func (s *Server) checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		// Same-origin requests (no Origin header) are always allowed.
		return true
	}

	// Parse the origin URL to extract the host.
	u, err := parseOrigin(origin)
	if err != nil {
		return false
	}

	// Allow localhost origins (IPv4, IPv6, and the "localhost" hostname).
	if isLocalhostHost(u.Host) {
		return true
	}

	// In dev mode, also allow the Vite dev server origin.
	if s.devDir != "" && isLocalhostHost(u.Host) {
		return true
	}

	return false
}

// parseOrigin parses an Origin header value and returns the URL, or an error if
// the origin is malformed.
func parseOrigin(origin string) (*url.URL, error) {
	u, err := url.Parse(origin)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("invalid origin: %q", origin)
	}
	return u, nil
}

// isLocalhostHost returns true if the host (with optional port) resolves to a
// loopback address or is the "localhost" hostname.
func isLocalhostHost(host string) bool {
	// Strip the port if present.
	hostname, _, err := net.SplitHostPort(host)
	if err != nil {
		hostname = host
	}

	// Allow the "localhost" hostname.
	if strings.EqualFold(hostname, "localhost") {
		return true
	}

	// Parse as an IP and check if it's a loopback address.
	ip := net.ParseIP(hostname)
	if ip != nil && ip.IsLoopback() {
		return true
	}

	return false
}

// SetArtifactStore injects the shared artifact store. When set, the server
// serves artifact documents at /artifact/<uuid>. Must be called before
// Listen. The same instance must be injected into each engine via
// engine.SetArtifactStore so artifacts are visible process-wide.
func (s *Server) SetArtifactStore(store *artifacts.Manager) {
	s.artifactStore = store
}

// SetWorkflowStore injects the shared workflow engine. When set, each
// per-connection engine gets the workflow.* tools. Must be called before
// Listen. The same instance is injected into each engine via
// engine.SetWorkflowStore so workflows are visible process-wide.
func (s *Server) SetWorkflowStore(store bridge.WorkflowStore) {
	s.workflowStore = store
}

// SetBrowserStore injects the shared browser-control manager. When set, each
// per-connection engine gets the browser.* tools driving a dedicated Chrome
// instance over CDP. Must be called before Listen. The same instance is
// injected into each engine via engine.SetBrowserStore so all tabs share one
// Chrome process. The server closes the store on Close to kill Chrome.
// SetMemoryStore injects the shared memory manager for the server's project
// directory so the browser can list memories directly (memory_list) without a
// prompt in flight. It must be the same OpenShared instance the per-connection
// engines use, which holds when both resolve the same directory and config.
func (s *Server) SetMemoryStore(store *memory.Manager) {
	s.memoryStore = store
}

func (s *Server) SetBrowserStore(store bridge.BrowserStore) {
	s.browserStore = store
}

// it binds to a random available port on localhost. Returns the actual address
// the server is listening on.
func (s *Server) Listen() (string, error) {
	addr := s.addr
	if addr == "" {
		addr = "127.0.0.1:0"
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", fmt.Errorf("listen: %w", err)
	}
	s.listener = ln

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", s.handleWebSocket)
	if s.artifactStore != nil {
		mux.HandleFunc("/artifact/", s.handleArtifact)
	}
	mux.HandleFunc("/", s.handleStatic)

	s.httpSrv = &http.Server{
		Handler:      mux,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 0, // WebSocket connections are long-lived
		IdleTimeout:  120 * time.Second,
	}

	go s.httpSrv.Serve(ln)

	actualAddr := ln.Addr().String()
	slog.Info("webui server listening", "addr", actualAddr, "dev", s.devDir != "")
	return actualAddr, nil
}

// Close shuts down the HTTP server.
func (s *Server) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	// Kill the dedicated Chrome instance and remove its ephemeral profile dir.
	if s.browserStore != nil {
		_ = s.browserStore.Close()
	}
	if s.httpSrv != nil {
		return s.httpSrv.Close()
	}
	return nil
}

// Addr returns the address the server is listening on.
func (s *Server) Addr() string {
	if s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

// handleStatic serves the React frontend. In dev mode it serves from disk with
// CORS headers; in production it serves from the embedded filesystem.
func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if s.devDir != "" {
		s.serveDev(w, r)
		return
	}
	s.serveEmbedded(w, r)
}

func (s *Server) serveDev(w http.ResponseWriter, r *http.Request) {
	// In dev mode, proxy to the Vite dev server for HMR, or serve from disk.
	// The frontend dev server typically runs on port 5173.
	// For simplicity, serve from disk with CORS headers.
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")

	if r.Method == "OPTIONS" {
		w.WriteHeader(http.StatusOK)
		return
	}

	path := filepath.Join(s.devDir, r.URL.Path)
	if r.URL.Path == "/" || r.URL.Path == "" {
		path = filepath.Join(s.devDir, "index.html")
	}

	// Check if file exists; if not, serve index.html for SPA routing.
	if _, err := os.Stat(path); os.IsNotExist(err) {
		path = filepath.Join(s.devDir, "index.html")
	}

	http.ServeFile(w, r, path)
}

func (s *Server) serveEmbedded(w http.ResponseWriter, r *http.Request) {
	// Strip the leading slash for the embedded filesystem.
	path := r.URL.Path
	if path == "/" || path == "" {
		path = "/index.html"
	}

	// Try to serve the exact file.
	f, err := embeddedFrontend.Open("dist" + path)
	if err == nil {
		defer f.Close()
		if fi, err := f.Stat(); err == nil && !fi.IsDir() {
			// Set content type based on extension.
			ext := filepath.Ext(path)
			switch ext {
			case ".js":
				w.Header().Set("Content-Type", "application/javascript")
			case ".css":
				w.Header().Set("Content-Type", "text/css")
			case ".html":
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
			case ".svg":
				w.Header().Set("Content-Type", "image/svg+xml")
			case ".json":
				w.Header().Set("Content-Type", "application/json")
			}
			http.ServeContent(w, r, path, fi.ModTime(), f.(io.ReadSeeker))
			return
		}
	}

	// SPA fallback: serve index.html for any unknown path.
	f, err = embeddedFrontend.Open("dist/index.html")
	if err != nil {
		http.Error(w, "frontend not built (run 'npm run build' in the webui directory)", http.StatusNotFound)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if fi, err := f.Stat(); err == nil {
		http.ServeContent(w, r, "index.html", fi.ModTime(), f.(io.ReadSeeker))
	}
}

// handleArtifact serves a self-contained HTML artifact by UUID at
// /artifact/<uuid>. The UUID is the filename stem of the artifact's HTML
// file; the store resolves it to an absolute path. No SPA fallback: a missing
// or malformed UUID yields a 404. The response is always text/html with a
// short cache (artifacts are immutable per UUID; updates rewrite the file but
// the content is self-contained so a stale short cache is harmless).
func (s *Server) handleArtifact(w http.ResponseWriter, r *http.Request) {
	if s.artifactStore == nil || !s.artifactStore.Enabled() {
		http.NotFound(w, r)
		return
	}
	// Path is "/artifact/<uuid>"; strip the prefix and any trailing slash/query.
	rest := strings.TrimPrefix(r.URL.Path, "/artifact/")
	rest = strings.TrimSuffix(rest, "/")
	if rest == "" {
		http.NotFound(w, r)
		return
	}
	uuid := rest
	filePath, ok := s.artifactStore.Resolve(uuid)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=10")
	http.ServeFile(w, r, filePath)
}

// handleWebSocket upgrades an HTTP connection to a WebSocket and bridges it to
// an in-process ACP engine. Each WebSocket connection gets its own engine
// instance, so multiple browser tabs are independent sessions.
func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Error("websocket upgrade failed", "error", err)
		return
	}
	defer conn.Close()

	// gorilla/websocket does not support concurrent writes to a single
	// connection. Three separate goroutines can write to this conn: the
	// engine→browser forwarding pump, the artifact-browser intercept, and the
	// sendWS error path below. A per-connection mutex serializes every
	// WriteMessage so frames never interleave or corrupt under load.
	writeMu := &sync.Mutex{}
	wsWrite := func(messageType int, data []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.WriteMessage(messageType, data)
	}

	// Create an in-process engine for this connection.
	engine, err := core.New(s.cfg)
	if err != nil {
		slog.Error("create engine failed", "error", err)
		sendWSLocked(wsWrite, jsonrpc.NewError(nil, -32603, "engine creation failed: "+err.Error(), nil))
		return
	}
	defer engine.Close()

	// Enable the built-in subagent tool for this connection's engine, unless
	// disabled by config. Each connection gets its own registry so subagent
	// sessions are scoped to the tab; self-injection lets them nest up to the
	// configured depth. The extra-tool provider is always wired so any child
	// sessions created by this tab's runner can look up injected tools.
	if s.cfg.MaxSubagentDepth > 0 {
		registry := mcpserver.NewSessionRegistry(s.cfg)
		runner := mcpserver.NewSubagentRunner(registry)
		registry.SetSubagentRunner(runner)
		// Inject the shared browser manager so subagents spawned by this tab
		// share the same dedicated Chrome instance as the parent.
		if s.browserStore != nil {
			registry.SetBrowserStore(s.browserStore)
		}
		engine.SetSubagentRunner(runner)
	}
	engine.SetExtraToolProvider(mcpserver.LookupExtraTools)

	// Inject the shared artifact store so this connection's agent gets the
	// artifact.* tools. The store is shared across all connections (and with
	// the /artifact/<uuid> HTTP route), so artifacts created in one tab are
	// visible to the others.
	if s.artifactStore != nil {
		engine.SetArtifactStore(s.artifactStore)
	}

	// Inject the shared workflow store so this connection's agent gets the
	// workflow.* tools. The store is shared across all connections.
	if s.workflowStore != nil {
		engine.SetWorkflowStore(s.workflowStore)
	}

	// Inject the shared browser-control manager so this connection's agent gets
	// the browser.* tools. The store is shared across all connections (one
	// dedicated Chrome instance per process); Chrome is launched LAZILY on the
	// first browser_* tool invocation (EnsureOpen), not here per connection.
	if s.browserStore != nil {
		engine.SetBrowserStore(s.browserStore)
	}

	// Set up the transport: two io.Pipe pairs connecting the engine to our
	// WebSocket bridge. The engine writes to s2cWriter (which we read and
	// forward to the WebSocket), and reads from c2sReader (which we write
	// from the WebSocket).
	c2sReader, c2sWriter := io.Pipe()
	s2cReader, s2cWriter := io.Pipe()

	// c2sWriterMu serializes writes to c2sWriter: the browser→engine loop and
	// the server-side client-op responder both write JSON-RPC lines to the
	// engine's input pipe. io.Pipe does not guarantee atomic interleaving-free
	// writes under concurrency, so a mutex keeps each message's bytes together.
	c2sWriterMu := &sync.Mutex{}
	writeToEngine := func(data []byte) error {
		c2sWriterMu.Lock()
		defer c2sWriterMu.Unlock()
		_, err := c2sWriter.Write(append(data, '\n'))
		return err
	}

	srvT := transport.NewStdioTransport(c2sReader, s2cWriter)
	srvH := transport.NewHandler(srvT, engine.Logger())
	engine.Bind(srvH)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Start the engine's dispatch loop.
	go srvH.Run(ctx)

	// Local fs/terminal/task handler. The agent calls these back on the
	// "client" (the browser), but the browser only implements the permission
	// and ask-user-question dialogs — it cannot spawn terminals or touch the
	// filesystem. Answering them server-side keeps tool calls from hanging
	// until the 2-minute session/prompt timeout. One instance per connection so
	// terminals/tasks are scoped to the tab.
	ops := clientops.New()

	// Read from the engine (s2cReader) and forward to the WebSocket.
	// The engine sends JSON-RPC notifications (session/update) and responses,
	// plus server-side requests (fs/*, terminal/*, task/*) that we intercept
	// and answer locally rather than round-tripping to a browser that can't
	// execute them.
	go func() {
		decoder := json.NewDecoder(s2cReader)
		for {
			var msg json.RawMessage
			if err := decoder.Decode(&msg); err != nil {
				if ctx.Err() == nil {
					slog.Debug("engine read ended", "error", err)
				}
				return
			}

			// Inspect the message: if it's a request (has id + method) for a
			// method we own, dispatch it locally and write the response back
			// to the engine's input pipe. Otherwise forward to the browser.
			if handled, err := s.interceptClientOp(ctx, ops, writeToEngine, msg); err != nil {
				slog.Debug("engine read ended", "error", err)
				return
			} else if handled {
				continue
			}

			if err := wsWrite(websocket.TextMessage, msg); err != nil {
				slog.Debug("websocket write failed", "error", err)
				cancel()
				return
			}
		}
	}()

	// Read from the WebSocket and forward to the engine (c2sWriter).
	// The browser sends JSON-RPC requests and notifications.
	//
	// Artifact browser requests (artifact_list / artifact_read) are intercepted
	// here and answered directly to the WebSocket from the shared artifact
	// store, rather than round-tripped through the engine. The engine exposes
	// these as agent tools but doesn't register them as ACP RPC methods; the
	// browser's artifacts browser calls them directly against the store. This
	// keeps the UI's artifact browsing independent of any active session/prompt.

	// Liveness: a pong handler resets the read deadline whenever a pong is
	// received, proving the peer is still alive. The ping ticker below writes
	// pings on the same mutex-protected writer. If no pong arrives within
	// pingPongTimeout, the read deadline fires and ReadMessage returns an
	// error — closing a half-open TCP that would otherwise hang forever.
	conn.SetPongHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(pingPongTimeout))
		return nil
	})
	if err := conn.SetReadDeadline(time.Now().Add(pingPongTimeout)); err != nil {
		slog.Debug("set read deadline failed", "error", err)
		return
	}

	// Ping ticker. Pings are application-level keepalives; the browser's WS
	// client answers them automatically. Writing under the same mutex as the
	// data frames keeps writes serial. On write failure the context is
	// cancelled, unblocking the engine→browser pump and the read loop.
	pingCtx, pingCancel := context.WithCancel(ctx)
	defer pingCancel()
	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-pingCtx.Done():
				return
			case <-ticker.C:
				if err := wsWrite(websocket.PingMessage, nil); err != nil {
					slog.Debug("websocket ping write failed", "error", err)
					pingCancel()
					return
				}
			}
		}
	}()

	for {
		_, message, err := conn.ReadMessage()
		if err != nil {
			if ctx.Err() == nil {
				slog.Debug("websocket read ended", "error", err)
			}
			return
		}
		// A successful read proves the peer is alive; refresh the deadline so
		// an active connection isn't killed by the ping/pong timeout.
		conn.SetReadDeadline(time.Now().Add(pingPongTimeout))

		if handled, err := s.interceptArtifactBrowser(ctx, wsWrite, message); err != nil {
			slog.Debug("websocket read ended", "error", err)
			return
		} else if handled {
			continue
		}

		if handled, err := s.interceptMemoryBrowser(wsWrite, message); err != nil {
			slog.Debug("memory browser intercept failed", "error", err)
		} else if handled {
			continue
		}
		if handled, err := s.interceptWorkflowBrowser(ctx, wsWrite, message); err != nil {
			slog.Debug("websocket read ended", "error", err)
			return
		} else if handled {
			continue
		}

		// Write the raw JSON-RPC message to the engine.
		if err := writeToEngine(message); err != nil {
			slog.Debug("engine write failed", "error", err)
			return
		}
	}
}

// pingInterval is how often the server sends WebSocket pings to keep the
// connection alive and probe for liveness.
const pingInterval = 30 * time.Second

// pingPongTimeout is the maximum interval between peer activity (a pong or an
// inbound message) before the read side is considered dead. It is comfortably
// larger than pingInterval so normal latency doesn't trip it.
const pingPongTimeout = 90 * time.Second

// sendWS sends a JSON-RPC message over a WebSocket connection. It marshals the
// message and writes it via the provided mutex-protected writer.
func sendWSLocked(wsWrite func(int, []byte) error, msg any) {
	data, err := json.Marshal(msg)
	if err != nil {
		return
	}
	wsWrite(websocket.TextMessage, data)
}

// interceptClientOp inspects an outgoing JSON-RPC message from the engine. If
// it is a request (has id + method) for one of the fs/terminal/task methods
// owned by clientops, it dispatches the call locally and writes the response
// back to the engine's input pipe (c2sWriter), returning (true, nil). All other
// messages (notifications, responses, and browser-bound requests such as
// session/request_permission and session/ask_user_question) return (false, nil)
// so the caller forwards them to the browser. Returns an error only when the
// pipe write fails (the connection is dying).
//
// interceptClientOp must not hold c2sWriter writes while dispatching a handler
// that may itself block (e.g. terminal/wait_for_exit), because the engine
// reads from c2sReader on its dispatch goroutine — but the engine issues these
// client callbacks from within session/prompt, so it is already blocked
// waiting on the response and not reading. Dispatching in this goroutine is
// therefore safe.
func (s *Server) interceptClientOp(ctx context.Context, ops *clientops.Handlers, writeToEngine func([]byte) error, raw json.RawMessage) (bool, error) {
	var msg struct {
		ID     *jsonrpc.RequestID `json:"id"`
		Method string             `json:"method,omitempty"`
		Params json.RawMessage    `json:"params,omitempty"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		// Not valid JSON-RPC; let the caller forward as-is.
		return false, nil
	}
	// Only intercept requests (id present) with a method we own. Notifications
	// (no id) and responses (no method) pass through.
	if msg.ID == nil || msg.ID.IsNil() || msg.Method == "" {
		return false, nil
	}
	if !ops.IsOwned(msg.Method) {
		return false, nil
	}

	result, err, ok := ops.Handle(ctx, msg.Method, msg.Params)
	if !ok {
		return false, nil
	}

	// Write the response on a separate goroutine so a blocking handler (e.g.
	// terminal/wait_for_exit) doesn't stall forwarding of other engine→browser
	// messages. c2sWriter is safe for concurrent writes (io.PipeWriter wraps a
	// single write path).
	go func() {
		var resp *jsonrpc.Response
		if err != nil {
			resp = jsonrpc.NewError(msg.ID, -32603, err.Error(), nil)
		} else {
			var marshalErr error
			resp, marshalErr = jsonrpc.NewResult(*msg.ID, result)
			if marshalErr != nil {
				resp = jsonrpc.NewError(msg.ID, -32603, marshalErr.Error(), nil)
			}
		}
		data, marshalErr := json.Marshal(resp)
		if marshalErr != nil {
			return
		}
		if werr := writeToEngine(data); werr != nil {
			slog.Debug("engine write (client op) failed", "error", werr)
		}
	}()
	return true, nil
}

// interceptArtifactBrowser inspects an inbound JSON-RPC message from the
// browser. If it is a request for artifact_list or artifact_read and the shared
// artifact store is available, it dispatches the call directly to the store and
// writes the response back to the WebSocket, returning (true, nil) so the caller
// does not forward the request to the engine. All other messages pass through.
// This lets the artifacts browser list and read artifacts without a session
// prompt in flight; the engine exposes these only as agent tools, not as RPC
// methods the browser can call directly.
func (s *Server) interceptArtifactBrowser(ctx context.Context, wsWrite func(int, []byte) error, raw []byte) (bool, error) {
	if s.artifactStore == nil || !s.artifactStore.Enabled() {
		return false, nil
	}
	var msg struct {
		ID     *jsonrpc.RequestID `json:"id"`
		Method string             `json:"method,omitempty"`
		Params json.RawMessage    `json:"params,omitempty"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return false, nil
	}
	// Only handle requests with an id and a recognized artifact method.
	if msg.ID == nil || msg.ID.IsNil() || msg.Method == "" {
		return false, nil
	}
	if msg.Method != artifacts.ToolList && msg.Method != artifacts.ToolRead {
		return false, nil
	}

	var result any
	switch msg.Method {
	case artifacts.ToolList:
		var args struct {
			Tag     string `json:"tag"`
			Project string `json:"project"`
		}
		if len(msg.Params) > 0 {
			_ = json.Unmarshal(msg.Params, &args)
		}
		arts, err := s.artifactStore.List(ctx, artifacts.ListArgs{Tag: args.Tag, Project: args.Project})
		if err != nil {
			s.sendArtifactResponse(wsWrite, msg.ID, nil, err)
			return true, nil
		}
		result = struct {
			Artifacts []*artifacts.Artifact `json:"artifacts"`
		}{Artifacts: arts}
	case artifacts.ToolRead:
		var args struct {
			UUID string `json:"uuid"`
		}
		if len(msg.Params) > 0 {
			_ = json.Unmarshal(msg.Params, &args)
		}
		html, err := s.artifactStore.Read(ctx, args.UUID)
		if err != nil {
			s.sendArtifactResponse(wsWrite, msg.ID, nil, err)
			return true, nil
		}
		result = struct {
			HTML string `json:"html"`
		}{HTML: html}
	}

	s.sendArtifactResponse(wsWrite, msg.ID, result, nil)
	return true, nil
}

// sendArtifactResponse marshals a JSON-RPC result or error for an artifact
// browser request and writes it via the mutex-protected WebSocket writer.
func (s *Server) sendArtifactResponse(wsWrite func(int, []byte) error, id *jsonrpc.RequestID, result any, err error) {
	var resp *jsonrpc.Response
	if err != nil {
		resp = jsonrpc.NewError(id, -32603, err.Error(), nil)
	} else {
		resp, _ = jsonrpc.NewResult(*id, result)
	}
	data, marshalErr := json.Marshal(resp)
	if marshalErr != nil {
		return
	}
	if werr := wsWrite(websocket.TextMessage, data); werr != nil {
		slog.Debug("artifact browser response write failed", "error", werr)
	}
}

// interceptWorkflowBrowser inspects an inbound JSON-RPC message from the
// browser. If it is a request for workflow_list or workflow_status and the
// shared workflow store is available, it dispatches the call directly to the
// store and writes the response back to the WebSocket, returning (true, nil) so
// the caller does not forward the request to the engine. All other messages
// pass through. This mirrors interceptArtifactBrowser: the engine exposes
// workflow_list/workflow_status only as agent tools, not as RPC methods the
// browser can call directly, so the UI's workflow view needs this intercept to
// read workflow state without a session/prompt in flight.
func (s *Server) interceptWorkflowBrowser(ctx context.Context, wsWrite func(int, []byte) error, raw []byte) (bool, error) {
	if s.workflowStore == nil || !s.workflowStore.Enabled() {
		return false, nil
	}
	var msg struct {
		ID     *jsonrpc.RequestID `json:"id"`
		Method string             `json:"method,omitempty"`
		Params json.RawMessage    `json:"params,omitempty"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return false, nil
	}
	// Only handle requests with an id and a recognized workflow method.
	if msg.ID == nil || msg.ID.IsNil() || msg.Method == "" {
		return false, nil
	}
	if msg.Method != workflows.ToolList && msg.Method != workflows.ToolStatus {
		return false, nil
	}

	var result any
	switch msg.Method {
	case workflows.ToolList:
		summaries, err := s.workflowStore.List(ctx)
		if err != nil {
			s.sendWorkflowResponse(wsWrite, msg.ID, nil, err)
			return true, nil
		}
		result = struct {
			Instances []workflows.Summary `json:"instances"`
		}{Instances: summaries}
	case workflows.ToolStatus:
		var args struct {
			ID string `json:"id"`
		}
		if len(msg.Params) > 0 {
			_ = json.Unmarshal(msg.Params, &args)
		}
		inst, err := s.workflowStore.Status(ctx, args.ID)
		if err != nil {
			s.sendWorkflowResponse(wsWrite, msg.ID, nil, err)
			return true, nil
		}
		result = struct {
			Instance *workflows.Instance `json:"instance"`
		}{Instance: inst}
	}

	s.sendWorkflowResponse(wsWrite, msg.ID, result, nil)
	return true, nil
}

// interceptMemoryBrowser answers memory_list requests from the browser
// straight from the shared memory store. Params mirror the agent tool: an
// optional kind, tags and limit. Entries come back newest first. When memory
// is not configured or not yet open, the request falls through to the engine,
// which rejects the unknown method, so the client can tell the two apart.
func (s *Server) interceptMemoryBrowser(wsWrite func(int, []byte) error, raw []byte) (bool, error) {
	if s.memoryStore == nil || !s.memoryStore.Enabled() {
		return false, nil
	}
	var msg struct {
		ID     *jsonrpc.RequestID `json:"id"`
		Method string             `json:"method,omitempty"`
		Params json.RawMessage    `json:"params,omitempty"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return false, nil
	}
	if msg.ID == nil || msg.ID.IsNil() || msg.Method != memory.ToolList {
		return false, nil
	}
	var args struct {
		Kind  string   `json:"kind"`
		Tags  []string `json:"tags"`
		Limit int      `json:"limit"`
	}
	if len(msg.Params) > 0 {
		_ = json.Unmarshal(msg.Params, &args)
	}
	entries := s.memoryStore.ListFiltered(memory.Filter{Kind: memory.Kind(args.Kind), Tags: args.Tags}, args.Limit)
	if entries == nil {
		entries = []*memory.Entry{}
	}
	s.sendWorkflowResponse(wsWrite, msg.ID, struct {
		Entries []*memory.Entry `json:"entries"`
	}{Entries: entries}, nil)
	return true, nil
}

// sendWorkflowResponse marshals a JSON-RPC result or error for a workflow
// browser request and writes it via the mutex-protected WebSocket writer.
func (s *Server) sendWorkflowResponse(wsWrite func(int, []byte) error, id *jsonrpc.RequestID, result any, err error) {
	var resp *jsonrpc.Response
	if err != nil {
		resp = jsonrpc.NewError(id, -32603, err.Error(), nil)
	} else {
		resp, _ = jsonrpc.NewResult(*id, result)
	}
	data, marshalErr := json.Marshal(resp)
	if marshalErr != nil {
		return
	}
	if werr := wsWrite(websocket.TextMessage, data); werr != nil {
		slog.Debug("workflow browser response write failed", "error", werr)
	}
}
