package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

// connectedHandlers wires two Handlers together over a duplex io.Pipe pair and
// runs both dispatch loops. Requests written by one are read by the other, and
// responses route back. Returns the client and server handlers and a cleanup
// func that stops both loops.
func connectedHandlers(t *testing.T) (client, server *Handler, cleanup func()) {
	t.Helper()

	c2sR, c2sW := io.Pipe() // client -> server
	s2cR, s2cW := io.Pipe() // server -> client

	server = NewHandler(NewStdioTransport(c2sR, s2cW), nil)
	client = NewHandler(NewStdioTransport(s2cR, c2sW), nil)

	ctx, cancel := context.WithCancel(context.Background())
	go server.Run(ctx)
	go client.Run(ctx)

	cleanup = func() {
		cancel()
		c2sW.Close()
		s2cW.Close()
	}
	return client, server, cleanup
}

// TestHandler_RequestDispatch verifies a registered handler receives the
// request params and its return value is delivered back to the caller.
func TestHandler_RequestDispatch(t *testing.T) {
	client, server, cleanup := connectedHandlers(t)
	defer cleanup()

	server.Register("echo", func(_ context.Context, params json.RawMessage) (any, error) {
		var in struct {
			Msg string `json:"msg"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		return map[string]string{"echo": in.Msg}, nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, err := client.Call(ctx, "echo", map[string]string{"msg": "hi"})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if resp.Error != nil {
		t.Fatalf("unexpected error response: %v", resp.Error)
	}
	var out struct {
		Echo string `json:"echo"`
	}
	if err := resp.UnmarshalResult(&out); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if out.Echo != "hi" {
		t.Errorf("echo = %q, want hi", out.Echo)
	}
}

// TestHandler_UnknownMethod verifies an unregistered method yields a
// MethodNotFound error response (not a hang or a crash).
func TestHandler_UnknownMethod(t *testing.T) {
	client, _, cleanup := connectedHandlers(t)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, err := client.Call(ctx, "does/not/exist", nil)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if resp.Error == nil {
		t.Fatal("expected error response for unknown method")
	}
	if resp.Error.Code != jsonrpc.MethodNotFound {
		t.Errorf("error code = %d, want %d", resp.Error.Code, jsonrpc.MethodNotFound)
	}
}

// TestHandler_JSONRPCErrorPassthrough verifies a handler returning a
// *jsonrpc.Error preserves that error's code rather than wrapping it as an
// internal error.
func TestHandler_JSONRPCErrorPassthrough(t *testing.T) {
	client, server, cleanup := connectedHandlers(t)
	defer cleanup()

	server.Register("bad", func(_ context.Context, _ json.RawMessage) (any, error) {
		return nil, &jsonrpc.Error{Code: jsonrpc.InvalidParams, Message: "nope"}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, err := client.Call(ctx, "bad", nil)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if resp.Error == nil || resp.Error.Code != jsonrpc.InvalidParams {
		t.Fatalf("error = %v, want code %d", resp.Error, jsonrpc.InvalidParams)
	}
}

// TestHandler_PlainErrorBecomesInternal verifies a handler returning a plain
// error is reported as an internal error with the error text carried in data.
func TestHandler_PlainErrorBecomesInternal(t *testing.T) {
	client, server, cleanup := connectedHandlers(t)
	defer cleanup()

	server.Register("boom", func(_ context.Context, _ json.RawMessage) (any, error) {
		return nil, errors.New("kaboom")
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, err := client.Call(ctx, "boom", nil)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if resp.Error == nil || resp.Error.Code != jsonrpc.InternalError {
		t.Fatalf("error = %v, want internal error code", resp.Error)
	}
}

// TestHandler_Notification verifies notifications reach the handler but produce
// no response (the caller does not block waiting for one).
func TestHandler_Notification(t *testing.T) {
	client, server, cleanup := connectedHandlers(t)
	defer cleanup()

	got := make(chan string, 1)
	server.Register("note", func(_ context.Context, params json.RawMessage) (any, error) {
		var in struct {
			V string `json:"v"`
		}
		_ = json.Unmarshal(params, &in)
		got <- in.V
		return nil, nil
	})

	ctx := context.Background()
	if err := client.Notify(ctx, "note", map[string]string{"v": "ping"}); err != nil {
		t.Fatalf("Notify: %v", err)
	}

	select {
	case v := <-got:
		if v != "ping" {
			t.Errorf("notification value = %q, want ping", v)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("notification handler never invoked")
	}
}

// TestHandler_UnknownNotification verifies an unknown notification is silently
// dropped: no response is written, so it must not disturb a subsequent request
// on the same connection.
func TestHandler_UnknownNotification(t *testing.T) {
	client, server, cleanup := connectedHandlers(t)
	defer cleanup()

	server.Register("ok", func(_ context.Context, _ json.RawMessage) (any, error) {
		return "pong", nil
	})

	if err := client.Notify(context.Background(), "unknown/notify", nil); err != nil {
		t.Fatalf("Notify: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := client.Call(ctx, "ok", nil)
	if err != nil {
		t.Fatalf("Call after unknown notification: %v", err)
	}
	if resp.Error != nil {
		t.Fatalf("unexpected error: %v", resp.Error)
	}
}

// TestHandler_ConcurrentCallCorrelation fires many overlapping Calls and checks
// each receives the response matching its own request id. This exercises the
// pending-map / id correlation under concurrency.
func TestHandler_ConcurrentCallCorrelation(t *testing.T) {
	client, server, cleanup := connectedHandlers(t)
	defer cleanup()

	// Handler echoes the caller's n back after a tiny, jittered delay so
	// responses can complete out of request order.
	server.Register("square", func(_ context.Context, params json.RawMessage) (any, error) {
		var in struct {
			N int `json:"n"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, err
		}
		time.Sleep(time.Duration(in.N%5) * time.Millisecond)
		return map[string]int{"n": in.N, "sq": in.N * in.N}, nil
	})

	const workers = 50
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			resp, err := client.Call(ctx, "square", map[string]int{"n": n})
			if err != nil {
				errs <- fmt.Errorf("call %d: %w", n, err)
				return
			}
			var out struct {
				N  int `json:"n"`
				Sq int `json:"sq"`
			}
			if err := resp.UnmarshalResult(&out); err != nil {
				errs <- fmt.Errorf("unmarshal %d: %w", n, err)
				return
			}
			if out.N != n || out.Sq != n*n {
				errs <- fmt.Errorf("call %d got n=%d sq=%d (response/id mismatch)", n, out.N, out.Sq)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// TestHandler_CallContextCancel verifies a Call whose context is cancelled
// before a response arrives returns the context error rather than hanging.
func TestHandler_CallContextCancel(t *testing.T) {
	client, server, cleanup := connectedHandlers(t)
	defer cleanup()

	release := make(chan struct{})
	server.Register("slow", func(ctx context.Context, _ json.RawMessage) (any, error) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return "done", nil
	})
	defer close(release)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	_, err := client.Call(ctx, "slow", nil)
	if err == nil {
		t.Fatal("expected error from cancelled Call")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Call error = %v, want context.Canceled", err)
	}
}

// TestHandler_RunReturnsOnMalformed verifies the dispatch loop returns an error
// when the transport yields a malformed message (rather than looping forever).
func TestHandler_RunReturnsOnMalformed(t *testing.T) {
	h := NewHandler(NewStdioTransport(strings.NewReader("{bad json}\n"), io.Discard), nil)
	err := h.Run(context.Background())
	if err == nil {
		t.Fatal("expected Run to return an error on malformed input")
	}
}

// TestHandler_RunStopsOnContextCancel verifies Run returns promptly when its
// context is cancelled, even with no input pending.
func TestHandler_RunStopsOnContextCancel(t *testing.T) {
	// A pipe reader that never yields data keeps Read blocked; cancellation is
	// observed on the next loop iteration. To make the loop iterate we feed one
	// message, let it dispatch, then cancel.
	pr, pw := io.Pipe()
	defer pw.Close()
	h := NewHandler(NewStdioTransport(pr, io.Discard), nil)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- h.Run(ctx) }()

	cancel()
	// Nudge the loop so its select observes the cancelled context.
	go func() { _, _ = pw.Write([]byte("{\"jsonrpc\":\"2.0\",\"method\":\"x\"}\n")) }()

	select {
	case err := <-done:
		if err == nil {
			t.Error("expected non-nil error (context cancelled) from Run")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after context cancel")
	}
}

// TestHandler_NotifyMarshalError verifies Notify surfaces a params marshal
// failure instead of writing a broken frame.
func TestHandler_NotifyMarshalError(t *testing.T) {
	h := NewHandler(NewStdioTransport(strings.NewReader(""), io.Discard), nil)
	// A channel cannot be marshaled to JSON.
	err := h.Notify(context.Background(), "x", make(chan int))
	if err == nil {
		t.Fatal("expected marshal error from Notify")
	}
}
