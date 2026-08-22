package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// cdpClient is a thin Chrome DevTools Protocol client over a single
// browser-level WebSocket. It speaks CDP "flattened" sessions: one connection
// multiplexes per-target sessions, each addressed by a sessionId returned from
// Target.attachToTarget. Commands are JSON-RPC with incrementing integer ids;
// responses are correlated on a channel map. Events fan out to per-session
// handlers.
type cdpClient struct {
	conn *websocket.Conn
	writeMu sync.Mutex

	nextID atomic.Int64

	respMu sync.Mutex
	pending map[int64]chan *cdpResponse

	// event handlers, keyed by sessionId ("" = browser-level). Handlers are
	// invoked from the read goroutine; they must not block.
	eventMu     sync.RWMutex
	eventHandlers map[string]func(method string, params json.RawMessage)

	// targetEventSubs are method-keyed subscriptions for the browser-level
	// session (e.g. Target.targetCreated). Kept simple: a single handler per
	// method; the manager uses it for popup auto-enrollment.
	browserEventMu sync.Mutex
	browserEvents   map[string]func(json.RawMessage)

	closeOnce sync.Once
	done chan struct{}
}

// cdpRequest is a CDP JSON-RPC request.
type cdpRequest struct {
	ID     int64       `json:"id"`
	Method string      `json:"method"`
	Params any         `json:"params,omitempty"`
	SessionID string    `json:"sessionId,omitempty"`
}

// cdpResponse is the response envelope.
type cdpResponse struct {
	ID        int64           `json:"id"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *cdpError       `json:"error,omitempty"`
}

// cdpError mirrors the CDP error object.
type cdpError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *cdpError) Error() string {
	return fmt.Sprintf("cdp error %d: %s", e.Code, e.Message)
}

// cdpEvent is the event envelope.
type cdpEvent struct {
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
}

// dialCDP opens the WebSocket to the browser-level endpoint and starts the
// read loop. The owner (Manager) is passed for event dispatch wiring but is
// not used directly here; the manager registers handlers after dialing.
func dialCDP(ctx context.Context, wsURL string, owner *Manager) (*cdpClient, error) {
	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
	}
	conn, _, err := dialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("browser: dial cdp: %w", err)
	}
	c := &cdpClient{
		conn:         conn,
		pending:      make(map[int64]chan *cdpResponse),
		eventHandlers: make(map[string]func(string, json.RawMessage)),
		browserEvents: make(map[string]func(json.RawMessage)),
		done:         make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

// readLoop consumes messages from the WebSocket, dispatching responses to
// waiting callers and events to registered handlers. On read error it fails
// all pending commands and exits.
func (c *cdpClient) readLoop() {
	defer close(c.done)
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			c.failAll(err)
			return
		}
		// A message is either a response (has "id") or an event (has "method"
		// without "id"). Parse both lightly.
		var probe struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
			Error  *cdpError       `json:"error"`
			Params json.RawMessage `json:"params"`
			SessionID string       `json:"sessionId"`
		}
		if err := json.Unmarshal(data, &probe); err != nil {
			slog.Debug("browser: unparseable cdp message", "err", err)
			continue
		}
		if probe.ID != 0 {
			// Response.
			c.deliver(probe.ID, &cdpResponse{
				ID:     probe.ID,
				Result: probe.Result,
				Error:  probe.Error,
			})
			continue
		}
		// Event.
		c.dispatchEvent(probe.SessionID, probe.Method, probe.Params)
	}
}

func (c *cdpClient) deliver(id int64, resp *cdpResponse) {
	c.respMu.Lock()
	ch, ok := c.pending[id]
	delete(c.pending, id)
	c.respMu.Unlock()
	if ok {
		select {
		case ch <- resp:
		default:
		}
	}
}

func (c *cdpClient) failAll(err error) {
	c.respMu.Lock()
	for id, ch := range c.pending {
		select {
		case ch <- &cdpResponse{ID: id, Error: &cdpError{Code: -1, Message: err.Error()}}:
		default:
		}
		delete(c.pending, id)
	}
	c.respMu.Unlock()
}

// dispatchEvent routes an event to the per-session handler (if any) and to any
// browser-level method subscription matching.
func (c *cdpClient) dispatchEvent(sessionID, method string, params json.RawMessage) {
	// Per-session fan-out.
	c.eventMu.RLock()
	h, ok := c.eventHandlers[sessionID]
	c.eventMu.RUnlock()
	if ok {
		h(method, params)
	}
	// Browser-level method subscriptions (only when no session id, i.e. browser
	// events).
	if sessionID == "" {
		c.browserEventMu.Lock()
		bh, bok := c.browserEvents[method]
		c.browserEventMu.Unlock()
		if bok {
			bh(params)
		}
	}
}

// setSessionHandler registers the event handler for a flattened session id.
// Pass "" to clear. The handler is invoked from the read goroutine.
func (c *cdpClient) setSessionHandler(sessionID string, h func(method string, params json.RawMessage)) {
	c.eventMu.Lock()
	defer c.eventMu.Unlock()
	if h == nil {
		delete(c.eventHandlers, sessionID)
	} else {
		c.eventHandlers[sessionID] = h
	}
}

// onBrowserEvent subscribes to a browser-level event method. Only one handler
// per method is supported (the manager is the only subscriber).
func (c *cdpClient) onBrowserEvent(method string, h func(json.RawMessage)) {
	c.browserEventMu.Lock()
	defer c.browserEventMu.Unlock()
	if h == nil {
		delete(c.browserEvents, method)
	} else {
		c.browserEvents[method] = h
	}
}

// send issues a CDP command on the browser-level session (no sessionId) and
// waits for its response. ctx governs the wait; a cancelled ctx abandons the
// pending entry.
func (c *cdpClient) send(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.sendSession(ctx, "", method, params)
}

// sendSession issues a CDP command addressed to a flattened session.
func (c *cdpClient) sendSession(ctx context.Context, sessionID, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan *cdpResponse, 1)
	c.respMu.Lock()
	c.pending[id] = ch
	c.respMu.Unlock()
	defer func() {
		c.respMu.Lock()
		delete(c.pending, id)
		c.respMu.Unlock()
	}()

	req := cdpRequest{ID: id, Method: method, Params: params, SessionID: sessionID}
	data, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("browser: marshal cdp request: %w", err)
	}

	c.writeMu.Lock()
	err = c.conn.WriteMessage(websocket.TextMessage, data)
	c.writeMu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("browser: write cdp: %w", err)
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			return nil, resp.Error
		}
		return resp.Result, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("browser: cdp %s: %w", method, ctx.Err())
	case <-c.done:
		return nil, errors.New("browser: cdp connection closed")
	}
}

// close shuts down the WebSocket once.
func (c *cdpClient) close() error {
	var err error
	c.closeOnce.Do(func() {
		_ = c.conn.Close()
	})
	return err
}