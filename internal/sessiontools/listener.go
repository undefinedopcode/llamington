package sessiontools

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// Listener is the bridge-side half: it accepts connections on a Unix domain
// socket and dispatches to onList/onCall. Structurally identical to
// ccperm.Listener: one connection handles exactly one request.
type Listener struct {
	listener net.Listener
	onList   func(sessionID string) ([]ToolSpec, error)
	onCall   func(sessionID, name string, args map[string]any) (string, error)
}

// Listen creates a Listener on a fresh Unix domain socket in a temp dir and
// returns the socket path. The callbacks are invoked per request; either may
// return an error, which is delivered to the caller as Response.Error.
func Listen(onList func(sessionID string) ([]ToolSpec, error), onCall func(sessionID, name string, args map[string]any) (string, error)) (*Listener, string, error) {
	if onList == nil || onCall == nil {
		return nil, "", fmt.Errorf("sessiontools: onList and onCall are required")
	}
	dir, err := os.MkdirTemp("", "sessiontools-*")
	if err != nil {
		return nil, "", fmt.Errorf("create temp dir: %w", err)
	}
	sock := filepath.Join(dir, "tools.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		os.RemoveAll(dir)
		return nil, "", fmt.Errorf("listen unix: %w", err)
	}
	return &Listener{listener: ln, onList: onList, onCall: onCall}, sock, nil
}

// Path returns the socket path.
func (l *Listener) Path() string { return l.listener.Addr().String() }

// Serve accepts connections until the context is cancelled or Close is called.
// Each connection handles one request: read a Request line, dispatch, write a
// Response line, close.
func (l *Listener) Serve(ctx context.Context) {
	go func() {
		<-ctx.Done()
		l.listener.Close()
	}()
	for {
		conn, err := l.listener.Accept()
		if err != nil {
			return // closed or unrecoverable
		}
		go l.handle(conn)
	}
}

func (l *Listener) handle(conn net.Conn) {
	defer conn.Close()
	rd := bufio.NewReader(conn)
	line, err := rd.ReadBytes('\n')
	if err != nil && err != io.EOF {
		return
	}
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		writeResponse(conn, Response{Error: fmt.Sprintf("parse request: %v", err)})
		return
	}
	switch req.Type {
	case TypeList:
		if err := ValidateListRequest(req); err != nil {
			writeResponse(conn, Response{Error: err.Error()})
			return
		}
		specs, err := l.onList(req.SessionID)
		if err != nil {
			writeResponse(conn, Response{Error: err.Error()})
			return
		}
		writeResponse(conn, Response{Tools: specs})
	case TypeCall:
		if err := ValidateCallRequest(req); err != nil {
			writeResponse(conn, Response{Error: err.Error()})
			return
		}
		result, err := l.onCall(req.SessionID, req.Name, req.Args)
		if err != nil {
			writeResponse(conn, Response{Error: err.Error()})
			return
		}
		writeResponse(conn, Response{Result: result})
	default:
		writeResponse(conn, Response{Error: fmt.Sprintf("unknown request type %q", req.Type)})
	}
}

func writeResponse(conn net.Conn, resp Response) {
	b, err := json.Marshal(resp)
	if err != nil {
		b = []byte(`{"error":"marshal response"}`)
	}
	conn.Write(append(b, '\n'))
}

// Close stops accepting and removes the socket file and temp dir. In-flight
// connections finish on their own (each is self-contained).
func (l *Listener) Close() error {
	addr := l.listener.Addr().String()
	err := l.listener.Close()
	if addr != "" {
		os.Remove(addr)
		if dir := filepath.Dir(addr); strings.HasPrefix(filepath.Base(dir), "sessiontools-") {
			os.RemoveAll(dir)
		}
	}
	return err
}

// Ping dials the socket and issues a no-op list request, verifying a bridge is
// actually answering (not just that a stale socket file exists). Used by the
// MCP subprocess at startup to fail fast with a clear error.
func Ping(ctx context.Context, socketPath, sessionID string) error {
	c := &Client{SocketPath: socketPath, SessionID: sessionID}
	_, err := c.ListTools(ctx)
	return err
}

