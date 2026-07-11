package llamington

import (
	"context"
	"io"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/config"
	"github.com/undefinedopcode/ollama-acp/internal/core"
	"github.com/undefinedopcode/ollama-acp/internal/transport"
)

// NewInProcessClient constructs a Client backed by an in-process core.Engine.
// It follows the ARCH-1 in-process seam recipe: two io.Pipe pairs connect a
// server-side transport.Handler (onto which the engine binds its ACP methods)
// to the client's existing JSON-RPC logic, all in one process. No external
// binary is spawned and the API key never leaves this address space.
//
// The returned Client owns the engine; Close stops both dispatch loops and
// releases the engine.
func NewInProcessClient(cfg *config.Config, teaChan chan tea.Msg) (*Client, error) {
	engine, err := core.New(cfg)
	if err != nil {
		return nil, err
	}

	// c2s: client -> server, s2c: server -> client.
	c2sReader, c2sWriter := io.Pipe()
	s2cReader, s2cWriter := io.Pipe()

	// Server side: bind the engine onto a handler over the pipe pair and run its
	// dispatch loop. The handler is transport-agnostic — here it reads the
	// client's writes and writes back to the client's reader.
	srvT := transport.NewStdioTransport(c2sReader, s2cWriter)
	srvH := transport.NewHandler(srvT, engine.Logger())
	engine.Bind(srvH)

	ctx, cancel := context.WithCancel(context.Background())
	go srvH.Run(ctx)

	// closeFn stops both loops and releases the engine. Closing the write ends of
	// both pipes makes each side's blocked Read observe EOF and return, so no
	// goroutine leaks; cancel covers the (rare) case where a loop is between
	// reads.
	closeFn := func() error {
		cancel()
		c2sWriter.Close() // server Run sees EOF
		s2cWriter.Close() // client Run sees EOF
		return engine.Close()
	}

	// Client side reuses the existing Client JSON-RPC logic over the raw pipe
	// reader/writer, preserving its notification-ordering guarantees.
	return newClient(s2cReader, c2sWriter, closeFn, teaChan), nil
}
