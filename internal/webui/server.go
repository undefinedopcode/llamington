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
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/core"
	"github.com/undefinedopcode/ollama-acp/internal/transport"
	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

//go:embed dist/*
var embeddedFrontend embed.FS

// Server serves the web UI over HTTP.
type Server struct {
	cfg       *config.Config
	devDir    string // non-empty = serve from disk (dev mode)
	addr      string
	listener  net.Listener
	httpSrv   *http.Server
	upgrader  websocket.Upgrader
	mu        sync.Mutex
	closed    bool
}

// New creates a new web UI server. If devDir is non-empty, static files are
// served from that directory (with CORS headers for Vite dev server). Otherwise
// they are served from the embedded dist/ filesystem.
func New(cfg *config.Config, addr, devDir string) *Server {
	return &Server{
		cfg:    cfg,
		devDir: devDir,
		addr:   addr,
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool { return true },
		},
	}
}

// Listen starts the HTTP server on the configured address. If addr is empty,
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

	// Create an in-process engine for this connection.
	engine, err := core.New(s.cfg)
	if err != nil {
		slog.Error("create engine failed", "error", err)
		sendWS(conn, jsonrpc.NewError(nil, -32603, "engine creation failed: "+err.Error(), nil))
		return
	}
	defer engine.Close()

	// Set up the transport: two io.Pipe pairs connecting the engine to our
	// WebSocket bridge. The engine writes to s2cWriter (which we read and
	// forward to the WebSocket), and reads from c2sReader (which we write
	// from the WebSocket).
	c2sReader, c2sWriter := io.Pipe()
	s2cReader, s2cWriter := io.Pipe()

	srvT := transport.NewStdioTransport(c2sReader, s2cWriter)
	srvH := transport.NewHandler(srvT, engine.Logger())
	engine.Bind(srvH)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Start the engine's dispatch loop.
	go srvH.Run(ctx)

	// Read from the engine (s2cReader) and forward to the WebSocket.
	// The engine sends JSON-RPC notifications (session/update) and responses.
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
			if err := conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				slog.Debug("websocket write failed", "error", err)
				cancel()
				return
			}
		}
	}()

	// Read from the WebSocket and forward to the engine (c2sWriter).
	// The browser sends JSON-RPC requests and notifications.
	for {
		_, message, err := conn.ReadMessage()
		if err != nil {
			if ctx.Err() == nil {
				slog.Debug("websocket read ended", "error", err)
			}
			return
		}

		// Write the raw JSON-RPC message to the engine.
		if _, err := c2sWriter.Write(append(message, '\n')); err != nil {
			slog.Debug("engine write failed", "error", err)
			return
		}
	}
}

// sendWS sends a JSON-RPC message over a WebSocket connection.
func sendWS(conn *websocket.Conn, msg any) {
	data, err := json.Marshal(msg)
	if err != nil {
		return
	}
	conn.WriteMessage(websocket.TextMessage, data)
}
