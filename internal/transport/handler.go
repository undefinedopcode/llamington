package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

// MethodHandler processes a specific JSON-RPC method.
type MethodHandler func(ctx context.Context, params json.RawMessage) (any, error)

// MessageLogger logs JSON-RPC messages.
type MessageLogger interface {
	LogIncoming(msg *jsonrpc.Message) error
	LogOutgoing(msg any) error
}

// Handler dispatches JSON-RPC messages to appropriate handlers.
type Handler struct {
	transport *StdioTransport
	logger    MessageLogger

	// Incoming method handlers
	methods   map[string]MethodHandler
	methodsMu sync.RWMutex

	// Outgoing request tracking
	pending   map[string]chan *jsonrpc.Response
	pendingMu sync.Mutex
	nextID    atomic.Int64
}

// NewHandler creates a new message handler.
func NewHandler(transport *StdioTransport, logger MessageLogger) *Handler {
	return &Handler{
		transport: transport,
		logger:    logger,
		methods:   make(map[string]MethodHandler),
		pending:   make(map[string]chan *jsonrpc.Response),
	}
}

// Register registers a handler for a method.
func (h *Handler) Register(method string, handler MethodHandler) {
	h.methodsMu.Lock()
	defer h.methodsMu.Unlock()
	h.methods[method] = handler
}

// Call makes an outgoing request to the client and waits for a response.
func (h *Handler) Call(ctx context.Context, method string, params any) (*jsonrpc.Response, error) {
	id := jsonrpc.NewNumberID(h.nextID.Add(1))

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

	// Create response channel before sending
	respCh := make(chan *jsonrpc.Response, 1)
	h.pendingMu.Lock()
	h.pending[id.String()] = respCh
	h.pendingMu.Unlock()

	// Clean up on exit
	defer func() {
		h.pendingMu.Lock()
		delete(h.pending, id.String())
		h.pendingMu.Unlock()
	}()

	// Log and send request
	if h.logger != nil {
		h.logger.LogOutgoing(req)
	}
	if err := h.transport.WriteRequest(req); err != nil {
		return nil, fmt.Errorf("write request: %w", err)
	}

	// Wait for response
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case resp := <-respCh:
		return resp, nil
	}
}

// Notify sends a notification to the client (no response expected).
func (h *Handler) Notify(ctx context.Context, method string, params any) error {
	paramsData, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("marshal params: %w", err)
	}

	req := &jsonrpc.Request{
		JSONRPC: jsonrpc.Version,
		// No ID for notifications
		Method: method,
		Params: paramsData,
	}

	if h.logger != nil {
		h.logger.LogOutgoing(req)
	}
	return h.transport.WriteRequest(req)
}

// Run starts the message processing loop. Blocks until context is cancelled or EOF.
func (h *Handler) Run(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		msg, err := h.transport.Read()
		if err != nil {
			return fmt.Errorf("read message: %w", err)
		}

		if h.logger != nil {
			h.logger.LogIncoming(msg)
		}

		if msg.IsResponse() {
			h.handleResponse(msg.AsResponse())
		} else if msg.IsRequest() {
			go h.handleRequest(ctx, msg.AsRequest())
		}
	}
}

// handleResponse routes a response to its waiting caller.
func (h *Handler) handleResponse(resp *jsonrpc.Response) {
	if resp.ID == nil {
		slog.Warn("received response with no ID")
		return
	}

	h.pendingMu.Lock()
	ch, ok := h.pending[resp.ID.String()]
	h.pendingMu.Unlock()

	if !ok {
		slog.Warn("received response for unknown request", "id", resp.ID.String())
		return
	}

	ch <- resp
}

// handleRequest processes an incoming request.
func (h *Handler) handleRequest(ctx context.Context, req *jsonrpc.Request) {
	h.methodsMu.RLock()
	handler, ok := h.methods[req.Method]
	h.methodsMu.RUnlock()

	// Notifications don't get responses
	if req.IsNotification() {
		if ok {
			_, err := handler(ctx, req.Params)
			if err != nil {
				slog.Error("notification handler error", "method", req.Method, "error", err)
			}
		} else {
			slog.Warn("unknown notification", "method", req.Method)
		}
		return
	}

	// Regular requests need responses
	var resp *jsonrpc.Response
	if !ok {
		resp = jsonrpc.NewMethodNotFoundError(req.ID, req.Method)
	} else {
		result, err := handler(ctx, req.Params)
		if err != nil {
			// Check if it's already a JSON-RPC error
			if rpcErr, ok := err.(*jsonrpc.Error); ok {
				resp = jsonrpc.NewError(req.ID, rpcErr.Code, rpcErr.Message, nil)
			} else {
				resp = jsonrpc.NewInternalError(req.ID, err.Error())
			}
		} else {
			var marshalErr error
			resp, marshalErr = jsonrpc.NewResult(*req.ID, result)
			if marshalErr != nil {
				resp = jsonrpc.NewInternalError(req.ID, marshalErr.Error())
			}
		}
	}

	if h.logger != nil {
		h.logger.LogOutgoing(resp)
	}
	if err := h.transport.WriteResponse(resp); err != nil {
		slog.Error("failed to write response", "error", err)
	}
}
