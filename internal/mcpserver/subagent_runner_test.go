package mcpserver

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/bridge"
)

// TestSubagentRunnerRun exercises the SubagentRunner adapter end to end: it
// builds a registry over a fake Ollama server, wraps it in the adapter, and
// calls Run. The child session's streamed reply must come back in the
// structured result, and the child session must be torn down afterwards (no
// leak) so the registry is empty once Run returns.
func TestSubagentRunnerRun(t *testing.T) {
	srv := fakeOllamaServer(t, "subagent reply: hello")
	defer srv.Close()
	buildToolsBinary(t)

	registry := NewSessionRegistry(testConfig(t, srv.URL))
	runner := NewSubagentRunner(registry)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	res, err := runner.Run(ctx, bridge.SubagentRequest{
		Prompt:        "say hello",
		CWD:           t.TempDir(),
		SubagentDepth: 1,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Error != "" {
		t.Fatalf("result error: %s", res.Error)
	}
	if !strings.Contains(res.AssistantText, "subagent reply: hello") {
		t.Fatalf("assistant text = %q, want it to contain the streamed reply", res.AssistantText)
	}
	if res.StopReason == "" {
		t.Fatal("expected a non-empty stop reason")
	}
	// The child session must be closed by Run, so the registry should hold no
	// sessions afterwards. (The shared default client may remain, but sessions
	// must not.)
	registry.mu.Lock()
	leaked := len(registry.sessions)
	registry.mu.Unlock()
	if leaked != 0 {
		t.Fatalf("expected 0 sessions after Run, found %d (child leaked)", leaked)
	}
}

// TestSubagentRunnerProgress asserts that progress events are forwarded to the
// caller's Progress callback as the child session streams.
func TestSubagentRunnerProgress(t *testing.T) {
	srv := fakeOllamaServer(t, "streaming chunk here")
	defer srv.Close()
	buildToolsBinary(t)

	registry := NewSessionRegistry(testConfig(t, srv.URL))
	runner := NewSubagentRunner(registry)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var gotChunk bool
	_, err := runner.Run(ctx, bridge.SubagentRequest{
		Prompt:        "stream something",
		CWD:           t.TempDir(),
		SubagentDepth: 1,
		Progress: func(ev bridge.SubagentEvent) {
			if ev.Type == "chunk" && strings.Contains(ev.Text, "streaming chunk") {
				gotChunk = true
			}
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !gotChunk {
		t.Fatal("expected a 'chunk' progress event containing the streamed text")
	}
}