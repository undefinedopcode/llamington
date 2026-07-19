package llamington

import (
	"context"
	"encoding/json"

	"github.com/undefinedopcode/ollama-acp/internal/clientops"
)

// Handlers is the shared fs/terminal/task handler implementation. The TUI
// constructs one via NewHandlers and registers it on its *Client; the same
// implementation is reused by the web UI server (internal/webui) to answer the
// agent's fs/terminal/task callbacks locally.
type Handlers = clientops.Handlers

// NewHandlers creates a new Handlers instance.
func NewHandlers() *Handlers {
	return clientops.New()
}

// RegisterHandlers registers all fs/terminal/task handlers with the TUI client.
// It bridges the shared clientops.Registrar interface to *Client.Register.
func RegisterHandlers(h *Handlers, c *Client) {
	h.Register(clientRegistrar{c})
}

// clientRegistrar adapts *Client to clientops.Registrar.
type clientRegistrar struct{ c *Client }

func (r clientRegistrar) Register(method string, handler clientops.MethodHandler) {
	// Both *Client.Register and clientops.MethodHandler share the identical
	// func(ctx, json.RawMessage) (any, error) signature, so this is a direct
	// assignment.
	r.c.Register(method, func(ctx context.Context, params json.RawMessage) (any, error) {
		return handler(ctx, params)
	})
}