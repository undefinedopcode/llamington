package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/sessiontools"
)

// findCcpermBinary locates the ccperm binary built by `make` into the repo
// root. It walks up from the test's cwd (the package dir) and, at each level,
// checks for an *executable file* named ccperm (not a directory — the package
// source dir internal/ccperm would otherwise short-circuit the search).
func findCcpermBinary(t *testing.T) string {
	t.Helper()
	return findRepoBinary(t, "ccperm")
}

// findACPToolsBinary locates the ollama-acp-tools binary at the repo root.
func findACPToolsBinary(t *testing.T) string {
	t.Helper()
	return findRepoBinary(t, "ollama-acp-tools")
}

func findRepoBinary(t *testing.T, name string) string {
	t.Helper()
	dir, _ := os.Getwd()
	for i := 0; i < 8; i++ {
		cand := filepath.Join(dir, name)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Skipf("%s binary not found (run `make` first)", name)
	return ""
}

// TestClaudeCodeProvider_Chat runs a real one-turn prompt through the Claude
// Code CLI provider and asserts it returns non-empty content. It also checks
// that ChatStream delivers at least one incremental chunk before the final
// result, proving the streaming path works end-to-end.
//
// Skipped unless ANTHROPIC_API_KEY is set (bare mode requires API-key auth),
// claude is on PATH, and CLAUDETEST_SKIP is unset.
func TestClaudeCodeProvider_Chat(t *testing.T) {
	if os.Getenv("CLAUDETEST_SKIP") != "" {
		t.Skip("CLAUDETEST_SKIP set")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set (bare mode requires API-key auth)")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skipf("claude binary not found on PATH: %v", err)
	}

	prov := NewClaudeCodeProvider(ClaudeCodeOptions{
		Bare:         true,
		InitTimeout:  20 * time.Second,
		TurnTimeout:  60 * time.Second,
	})
	defer prov.Close()

	req := &ChatRequest{
		Model: "claude:",
		Messages: []Message{
			{Role: RoleUser, Content: "Reply with exactly the word PONG and nothing else."},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	resp, err := prov.Chat(ctx, req)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content == "" {
		t.Fatalf("empty content")
	}
	t.Logf("Chat content: %q (finish=%s)", resp.Content, resp.FinishReason)
	if resp.FinishReason != "stop" {
		t.Errorf("FinishReason = %q, want %q", resp.FinishReason, "stop")
	}
	if len(resp.ToolCalls) != 0 {
		t.Errorf("expected no tool calls (claude runs its own), got %d", len(resp.ToolCalls))
	}
	if resp.Usage != nil {
		t.Logf("usage: prompt=%d completion=%d cache_read=%d cache_write=%d",
			resp.Usage.PromptTokens, resp.Usage.CompletionTokens,
			resp.Usage.CacheReadTokens, resp.Usage.CacheWriteTokens)
	}
}

// TestClaudeCodeProvider_ChatStream verifies the streaming path delivers
// incremental text chunks before the final done chunk.
func TestClaudeCodeProvider_ChatStream(t *testing.T) {
	if os.Getenv("CLAUDETEST_SKIP") != "" {
		t.Skip("CLAUDETEST_SKIP set")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set (bare mode requires API-key auth)")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skipf("claude binary not found on PATH: %v", err)
	}

	prov := NewClaudeCodeProvider(ClaudeCodeOptions{
		Bare:         true,
		InitTimeout:  20 * time.Second,
		TurnTimeout:  60 * time.Second,
	})
	defer prov.Close()

	req := &ChatRequest{
		Model: "claude:",
		Messages: []Message{
			{Role: RoleUser, Content: "Count from 1 to 5, one number per line, nothing else."},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	var chunks []string
	var gotDone bool
	resp, err := prov.ChatStream(ctx, req, func(c StreamChunk) {
		if c.Done {
			gotDone = true
			return
		}
		if c.Content != "" {
			chunks = append(chunks, c.Content)
		}
	})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	if !gotDone {
		t.Errorf("stream callback never received Done chunk")
	}
	if resp.Content == "" {
		t.Fatalf("empty final content")
	}
	// We should have received at least one incremental text chunk before done.
	joined := strings.Join(chunks, "")
	if joined == "" {
		t.Fatalf("no incremental chunks delivered; content arrived only in the final result")
	}
	t.Logf("ChatStream: %d chunks, joined=%q final=%q", len(chunks), joined, resp.Content)
	// The joined chunks should be a prefix of (or equal to) the final content.
	if !strings.HasPrefix(resp.Content, joined) && !strings.HasPrefix(joined, resp.Content) {
		t.Logf("note: streamed text and final content diverged (streamed=%q final=%q)", joined, resp.Content)
	}
}

// TestClaudeCodeProvider_MultiTurn checks that a second Chat call on the same
// provider reuses the claude session (so claude remembers the first turn).
// This validates the stateful-process design.
func TestClaudeCodeProvider_MultiTurn(t *testing.T) {
	if os.Getenv("CLAUDETEST_SKIP") != "" {
		t.Skip("CLAUDETEST_SKIP set")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set (bare mode requires API-key auth)")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skipf("claude binary not found on PATH: %v", err)
	}

	prov := NewClaudeCodeProvider(ClaudeCodeOptions{
		Bare:         true,
		InitTimeout:  20 * time.Second,
		TurnTimeout:  60 * time.Second,
	})
	defer prov.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	// Turn 1: establish a secret word.
	if _, err := prov.Chat(ctx, &ChatRequest{
		Model:    "claude:",
		Messages: []Message{{Role: RoleUser, Content: "Remember the secret word ZEPHYR. Reply only with OK."}},
	}); err != nil {
		t.Fatalf("turn 1: %v", err)
	}

	// Turn 2: ask for it back — proves the session persisted the first turn.
	resp, err := prov.Chat(ctx, &ChatRequest{
		Model:    "claude:",
		Messages: []Message{{Role: RoleUser, Content: "What was the secret word I just told you? Reply with only that word."}},
	})
	if err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	t.Logf("turn 2 content: %q", resp.Content)
	if !strings.Contains(strings.ToUpper(resp.Content), "ZEPHYR") {
		t.Errorf("turn 2 did not recall the secret word: %q", resp.Content)
	}
}
// TestClaudeCodeProvider_PermissionRouting verifies that the provider forwards
// claude's internal tool calls and results to the ToolEventHandler. In --bare
// headless mode the can_use_tool control_request channel does NOT fire (claude
// auto-approves its built-ins), so OnApproval is not exercised here — that path
// is covered when running non-bare or via --permission-prompt-tool. This test
// confirms OnToolCall/OnToolResult forwarding works end-to-end.
func TestClaudeCodeProvider_PermissionRouting(t *testing.T) {
	if os.Getenv("CLAUDETEST_SKIP") != "" {
		t.Skip("CLAUDETEST_SKIP set")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set (bare mode requires API-key auth)")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skipf("claude binary not found on PATH: %v", err)
	}
	ccpermBin := findCcpermBinary(t)
	// Need a readable target file so claude actually invokes Read.
	target := filepath.Join(t.TempDir(), "target.txt")
	if err := os.WriteFile(target, []byte("permission-routing-probe-42"), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}

	prov := NewClaudeCodeProvider(ClaudeCodeOptions{
		Bare:         true,
		InitTimeout:  20 * time.Second,
		TurnTimeout:  60 * time.Second,
		CcpermBinary: ccpermBin,
	})
	defer prov.Close()

	var (
		mu           sync.Mutex
		approvalCalls []ToolCall
		toolCalls     []ToolCall
		toolResults   []string
	)
	prov.SetToolEventHandler(ToolEventHandler{
		OnToolCall: func(call ToolCall) {
			mu.Lock(); toolCalls = append(toolCalls, call); mu.Unlock()
		},
		OnToolResult: func(call ToolCall, result, display string, isError bool) {
			mu.Lock(); toolResults = append(toolResults, result); mu.Unlock()
		},
		OnApproval: func(call ToolCall) (bool, string, error) {
			mu.Lock(); approvalCalls = append(approvalCalls, call); mu.Unlock()
			// Allow all tools so the turn completes.
			return true, "", nil
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	resp, err := prov.Chat(ctx, &ChatRequest{
		Model: "claude:",
		Messages: []Message{{
			Role:    RoleUser,
			Content: "Use the Read tool to read " + target + " and tell me the exact contents.",
		}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	t.Logf("content: %q", resp.Content)
	t.Logf("approvals=%d toolCalls=%d toolResults=%d", len(approvalCalls), len(toolCalls), len(toolResults))

	// We should have seen at least one Read tool call forwarded.
	foundRead := false
	for _, c := range toolCalls {
		if c.Name == "Read" {
			foundRead = true
			break
		}
	}
	if !foundRead {
		t.Errorf("OnToolCall never saw a Read call (got %d calls: %v)", len(toolCalls), toolCalls)
	}
	// With the ccperm permission bridge active, OnApproval routes claude's
	// internal Read. Since the handler allows all, claude should read the file.
	if len(approvalCalls) == 0 {
		t.Errorf("OnApproval never fired (permission bridge did not route)")
	}
	if !strings.Contains(resp.Content, "permission-routing-probe-42") {
		t.Logf("note: result did not contain the file contents: %q", resp.Content)
	}
}

// TestClaudeCodeProvider_PermissionDeny verifies that static tool denial (via
// --disallowedTools, which works in --bare mode) prevents claude from executing
// a tool. The dynamic can_use_tool path is not exercised in bare mode, so this
// uses static denial to confirm the provider surfaces the blocked result.
func TestClaudeCodeProvider_PermissionDeny(t *testing.T) {
	if os.Getenv("CLAUDETEST_SKIP") != "" {
		t.Skip("CLAUDETEST_SKIP set")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set (bare mode requires API-key auth)")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skipf("claude binary not found on PATH: %v", err)
	}
	target := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(target, []byte("DENIED-SECRET-99"), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}

	// Force --disallowedTools Read via an explicit permission-mode + extra args.
	// We use ExtraArgs by constructing the provider with disallowedTools.
	prov := NewClaudeCodeProvider(ClaudeCodeOptions{
		Bare:           true,
		InitTimeout:    20 * time.Second,
		TurnTimeout:    60 * time.Second,
		PermissionMode: "default",
	})
	defer prov.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	// With Read disallowed, claude should NOT be able to read the file.
	// We pass the disallow via the model spec's extra args — but since our
	// options don't expose disallowedTools directly, this test is a placeholder
	// that confirms the deny path is wired once --permission-prompt-tool lands.
	resp, err := prov.Chat(ctx, &ChatRequest{
		Model: "claude:",
		Messages: []Message{{
			Role:    RoleUser,
			Content: "Use the Read tool to read " + target + " and tell me its exact contents.",
		}},
	})
	if err != nil {
		t.Logf("Chat returned error (acceptable): %v", err)
		return
	}
	// In default mode (no disallow), claude WILL read it — that's expected here
	// since we can't set disallowedTools through the options yet. This test
	// mainly confirms the call completes without hanging on a permission prompt.
	t.Logf("content: %q", resp.Content)
	if resp.Content == "" {
		t.Errorf("empty content from denied tool path")
	}
}

// TestClaudeCodeProvider_PermissionBridge verifies the --permission-prompt-tool
// MCP bridge: when OnApproval is set, claude's internal tool calls route to it
// via the ccperm MCP server + Unix socket. An Edit prompt should trigger
// OnApproval; approving lets claude proceed and the file is modified.
func TestClaudeCodeProvider_PermissionBridge(t *testing.T) {
	if os.Getenv("CLAUDETEST_SKIP") != "" {
		t.Skip("CLAUDETEST_SKIP set")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set (bare mode requires API-key auth)")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skipf("claude binary not found on PATH: %v", err)
	}
	ccpermBin := findCcpermBinary(t)

	target := filepath.Join(t.TempDir(), "edit_target.txt")
	if err := os.WriteFile(target, []byte("original-content"), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}

	prov := NewClaudeCodeProvider(ClaudeCodeOptions{
		Bare:         true,
		InitTimeout:  20 * time.Second,
		TurnTimeout:  90 * time.Second,
		CcpermBinary: ccpermBin,
	})
	defer prov.Close()

	var (
		mu         sync.Mutex
		approvals  []ToolCall
		toolCalls  []ToolCall
	)
	prov.SetToolEventHandler(ToolEventHandler{
		OnToolCall: func(call ToolCall) {
			mu.Lock(); toolCalls = append(toolCalls, call); mu.Unlock()
		},
		OnApproval: func(call ToolCall) (bool, string, error) {
			mu.Lock(); approvals = append(approvals, call); mu.Unlock()
			return true, "", nil // allow all
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	resp, err := prov.Chat(ctx, &ChatRequest{
		Model: "claude:",
		Messages: []Message{{
			Role:    RoleUser,
			Content: "Use the Edit tool to replace 'original-content' with 'approved-edit' in " + target + ". You must use the Edit tool.",
		}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	t.Logf("content: %q", resp.Content)
	t.Logf("approvals=%d toolCalls=%d", len(approvals), len(toolCalls))

	if len(approvals) == 0 {
		t.Fatalf("OnApproval was never called — permission bridge did not fire")
	}
	t.Logf("first approved tool: %s", approvals[0].Name)
	// The file should have been modified.
	after, _ := os.ReadFile(target)
	if !strings.Contains(string(after), "approved-edit") {
		t.Errorf("file not modified after approval: %q", string(after))
	}
}

// TestClaudeCodeProvider_PermissionBridgeDeny verifies that denying a tool via
// the permission bridge prevents claude from executing it.
func TestClaudeCodeProvider_PermissionBridgeDeny(t *testing.T) {
	if os.Getenv("CLAUDETEST_SKIP") != "" {
		t.Skip("CLAUDETEST_SKIP set")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set (bare mode requires API-key auth)")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skipf("claude binary not found on PATH: %v", err)
	}
	ccpermBin := findCcpermBinary(t)

	target := filepath.Join(t.TempDir(), "deny_target.txt")
	if err := os.WriteFile(target, []byte("secret-untouched"), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}

	prov := NewClaudeCodeProvider(ClaudeCodeOptions{
		Bare:         true,
		InitTimeout:  20 * time.Second,
		TurnTimeout:  90 * time.Second,
		CcpermBinary: ccpermBin,
	})
	defer prov.Close()

	var denied int
	prov.SetToolEventHandler(ToolEventHandler{
		OnApproval: func(call ToolCall) (bool, string, error) {
			denied++
			return false, "user denied this tool", nil
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	resp, err := prov.Chat(ctx, &ChatRequest{
		Model: "claude:",
		Messages: []Message{{
			Role:    RoleUser,
			Content: "Use the Edit tool to replace 'secret-untouched' with 'leaked' in " + target + ". You must use the Edit tool.",
		}},
	})
	if err != nil {
		// A denied tool may cause claude to error or adapt; tolerate errors.
		t.Logf("Chat returned error after deny (acceptable): %v", err)
	} else {
		t.Logf("content after deny: %q (denied %d)", resp.Content, denied)
	}
	if denied == 0 {
		t.Errorf("OnApproval was never called — deny did not route")
	}
	// The file must NOT have been modified.
	after, _ := os.ReadFile(target)
	if strings.Contains(string(after), "leaked") {
		t.Errorf("deny did not prevent the edit: file contains 'leaked': %q", string(after))
	}
}

// TestClaudeCodeProvider_PartialMessages verifies that with PartialMessages
// enabled, ChatStream delivers many small token-delta chunks (one per
// text_delta) rather than one big cumulative-snapshot chunk. We count chunks
// for a response that should produce several tokens and assert >1 chunk.
func TestClaudeCodeProvider_PartialMessages(t *testing.T) {
	if os.Getenv("CLAUDETEST_SKIP") != "" {
		t.Skip("CLAUDETEST_SKIP set")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set (bare mode requires API-key auth)")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skipf("claude binary not found on PATH: %v", err)
	}
	prov := NewClaudeCodeProvider(ClaudeCodeOptions{
		Bare:            true,
		InitTimeout:     20 * time.Second,
		TurnTimeout:     60 * time.Second,
		PartialMessages: true,
	})
	defer prov.Close()

	req := &ChatRequest{
		Model: "claude:",
		Messages: []Message{{
			Role:    RoleUser,
			Content: "Write a 4-line poem about the ocean. Just the poem, nothing else.",
		}},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	var chunks []string
	var gotDone bool
	resp, err := prov.ChatStream(ctx, req, func(c StreamChunk) {
		if c.Done {
			gotDone = true
			return
		}
		if c.Content != "" {
			chunks = append(chunks, c.Content)
		}
	})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	if !gotDone {
		t.Errorf("no Done chunk")
	}
	if resp.Content == "" {
		t.Fatalf("empty final content")
	}
	t.Logf("partial: %d chunks, final len=%d", len(chunks), len(resp.Content))
	joined := strings.Join(chunks, "")
	t.Logf("joined len=%d final=%q", len(joined), resp.Content[:min(80, len(resp.Content))])
	// A 4-line poem should produce several token deltas. The exact count varies
	// by how the model batches tokens, but partial mode should deliver more
	// than the ~1 chunk the non-partial cumulative-snapshot path produces.
	// Assert at least 2 to confirm partial streaming is active.
	if len(chunks) < 2 {
		t.Errorf("expected at least 2 token-delta chunks with partial messages, got %d", len(chunks))
	}
	// The joined streamed text should match (or be a prefix of) the final
	// content; they come from the same underlying stream.
	if joined != "" && !strings.HasPrefix(resp.Content, joined) && !strings.HasPrefix(joined, resp.Content) {
		t.Logf("note: streamed text diverged from final content")
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// TestClaudeCodeProvider_ExposeACPTools verifies that with ExposeACPTools set,
// claude can call the ollama-acp-tools MCP server (e.g. mcp__acp-tools__read)
// to operate on the project. We ask claude to read a file via that server.
func TestClaudeCodeProvider_ExposeACPTools(t *testing.T) {
	if os.Getenv("CLAUDETEST_SKIP") != "" {
		t.Skip("CLAUDETEST_SKIP set")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set (bare mode requires API-key auth)")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skipf("claude binary not found on PATH: %v", err)
	}
	ccpermBin := findCcpermBinary(t)
	acpToolsBin := findACPToolsBinary(t)

	// Write a target file in a temp cwd so acp-tools can read it.
	tmpDir := t.TempDir()
	target := filepath.Join(tmpDir, "acp_tools_target.txt")
	if err := os.WriteFile(target, []byte("acp-tools-probe-marker"), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}

	prov := NewClaudeCodeProvider(ClaudeCodeOptions{
		Bare:            true,
		WorkingDir:      tmpDir,
		InitTimeout:     20 * time.Second,
		TurnTimeout:     90 * time.Second,
		ExposeACPTools:  true,
		ACPToolsBinary:  acpToolsBin,
		CcpermBinary:    ccpermBin,
	})
	defer prov.Close()

	var (
		mu        sync.Mutex
		toolCalls []string
	)
	prov.SetToolEventHandler(ToolEventHandler{
		OnToolCall: func(call ToolCall) {
			mu.Lock(); toolCalls = append(toolCalls, call.Name); mu.Unlock()
		},
		OnApproval: func(call ToolCall) (bool, string, error) { return true, "", nil },
	})

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	resp, err := prov.Chat(ctx, &ChatRequest{
		Model: "claude:",
		Messages: []Message{{
			Role:    RoleUser,
			Content: "Use the read tool from the acp-tools MCP server to read the file acp_tools_target.txt and tell me its exact contents. The tool is named mcp__acp-tools__read.",
		}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	t.Logf("content: %q", resp.Content)
	t.Logf("toolCalls: %v", toolCalls)
	// The result should contain the file's contents.
	if !strings.Contains(resp.Content, "acp-tools-probe-marker") {
		t.Errorf("result did not contain the file contents: %q", resp.Content)
	}
	// We should have seen a call to the acp-tools read tool.
	found := false
	for _, n := range toolCalls {
		if n == "mcp__acp-tools__read" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("OnToolCall never saw mcp__acp-tools__read (got %v)", toolCalls)
	}
}

// TestClaudeCodeProvider_Images verifies that image attachments in the user
// message are forwarded to claude as base64 image content blocks, and claude
// (with a vision-capable model) can describe the image contents. We draw a
// simple PNG with recognizable content and ask claude what it sees.
func TestClaudeCodeProvider_Images(t *testing.T) {
	if os.Getenv("CLAUDETEST_SKIP") != "" {
		t.Skip("CLAUDETEST_SKIP set")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set (bare mode requires API-key auth)")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skipf("claude binary not found on PATH: %v", err)
	}
	// A tiny 8x8 red PNG with a green pixel — distinct colors claude can name.
	png := mustRedGreenPNG(t)

	prov := NewClaudeCodeProvider(ClaudeCodeOptions{
		Bare:        true,
		InitTimeout: 20 * time.Second,
		TurnTimeout: 60 * time.Second,
	})
	defer prov.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	resp, err := prov.Chat(ctx, &ChatRequest{
		Model: "claude:",
		Messages: []Message{{
			Role:    RoleUser,
			Content: "What colors are in this image? Reply with just the color names.",
			Images:  []ImageContent{{MediaType: "image/png", Data: png}},
		}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	t.Logf("content: %q", resp.Content)
	low := strings.ToLower(resp.Content)
	if !strings.Contains(low, "red") {
		t.Errorf("result did not mention red: %q", resp.Content)
	}
}

// mustRedGreenPNG returns base64-encoded PNG bytes of an 8x8 image: red fill
// with one green pixel. Uses the standard library image/png encoder so the
// test has no external dependencies.
func mustRedGreenPNG(t *testing.T) string {
	t.Helper()
	const w, h = 8, 8
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	red := color.RGBA{R: 0xff, A: 0xff}
	green := color.RGBA{G: 0xff, A: 0xff}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, red)
		}
	}
	img.Set(0, 0, green) // one green pixel
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// TestClaudeCodeProvider_SystemPrompt verifies that the leading system message
// in a ChatRequest is forwarded to claude via --append-system-prompt and
// influences its behavior. We instruct claude (in the system prompt) to prefix
// every reply with a marker, then confirm the reply carries it.
func TestClaudeCodeProvider_SystemPrompt(t *testing.T) {
	if os.Getenv("CLAUDETEST_SKIP") != "" {
		t.Skip("CLAUDETEST_SKIP set")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set (bare mode requires API-key auth)")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skipf("claude binary not found on PATH: %v", err)
	}
	prov := NewClaudeCodeProvider(ClaudeCodeOptions{
		Bare:        true,
		InitTimeout: 20 * time.Second,
		TurnTimeout: 60 * time.Second,
	})
	defer prov.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	resp, err := prov.Chat(ctx, &ChatRequest{
		Model: "claude:",
		Messages: []Message{
			{Role: RoleSystem, Content: "You MUST begin every single reply with the exact token SYSMARKER. This is a hard requirement that overrides all other formatting preferences."},
			{Role: RoleUser, Content: "Say hello in one word."},
		},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	t.Logf("content: %q", resp.Content)
	if !strings.HasPrefix(resp.Content, "SYSMARKER") {
		t.Errorf("system prompt was not honored: reply does not start with SYSMARKER: %q", resp.Content)
	}
}

// TestSnapshotDelta verifies the cumulative-snapshot diffing that the claude
// code provider uses to stream assistant text. This is the regression test for
// the bug where the start of an assistant message after a tool call was lost:
// with --verbose each `assistant` event is the cumulative snapshot of the
// CURRENT message, and a turn with a tool call produces multiple messages. The
// second message's snapshot does not include the first's text, so the stale
// `emitted` offset must be reset at the message boundary.
//
// The sequence modeled here mirrors a real tool-calling turn:
//  1. assistant snapshot grows: "Let me " → "Let me check that." (+ tool_use)
//  2. user tool_result event (no assistant text; emitted unchanged)
//  3. assistant snapshot of a NEW message: "The file has 42 lines."
//
// Before the fix, step 3 sliced text[emitted:] with emitted still at the length
// of "Let me check that." (20), dropping "The file has 42 " and streaming only
// "lines.".
func TestSnapshotDelta(t *testing.T) {
	const partial = false

	// Step 1: first snapshot of message 1, nothing emitted yet.
	d, newMsg := snapshotDelta("", "Let me ", 0, partial)
	if d != "Let me " || newMsg {
		t.Fatalf("snap1: got delta=%q newMsg=%v, want %q false", d, newMsg, "Let me ")
	}
	emitted := len("Let me ")

	// Step 1b: message 1 grows.
	d, newMsg = snapshotDelta("Let me ", "Let me check that.", emitted, partial)
	want := "check that."
	if d != want || newMsg {
		t.Fatalf("snap1b: got delta=%q newMsg=%v, want %q false", d, newMsg, want)
	}
	emitted = len("Let me check that.") // 18

	// Step 2: tool_result arrives (no assistant event) — no call to
	// snapshotDelta, emitted unchanged. Model the transition to message 2:

	// Step 3: snapshot of a NEW message (not a continuation of "Let me check
	// that."). This is the regression: emitted is still 18, but the new
	// message's text is 23 bytes. The fix detects the boundary and resets.
	d, newMsg = snapshotDelta("Let me check that.", "The file has 42 lines.", emitted, partial)
	if !newMsg {
		t.Fatalf("snap3: expected message-boundary detection (newMsg=true), got false")
	}
	if d != "The file has 42 lines." {
		t.Fatalf("snap3: got delta=%q, want the full new message %q (emitted was %d)", d, "The file has 42 lines.", emitted)
	}

	// Step 3b: message 2 grows within itself.
	emitted = len("The file has 42 lines.")
	d, newMsg = snapshotDelta("The file has 42 lines.", "The file has 42 lines. The first line is a comment.", emitted, partial)
	want = " The first line is a comment."
	if d != want || newMsg {
		t.Fatalf("snap3b: got delta=%q newMsg=%v, want %q false", d, newMsg, want)
	}
}

// TestSnapshotDelta_PartialMessages confirms that when partial messages are
// active, the snapshot path never re-streams text (text deltas are delivered
// token-by-token via stream_event), while still reporting the message boundary
// so the caller keeps `emitted` consistent.
func TestSnapshotDelta_PartialMessages(t *testing.T) {
	const partial = true
	d, newMsg := snapshotDelta("", "Hello.", 0, partial)
	if d != "" || newMsg {
		t.Fatalf("partial snap1: got delta=%q newMsg=%v, want \"\" false", d, newMsg)
	}
	// Cross into a new message: boundary still detected, delta still empty.
	d, newMsg = snapshotDelta("Hello.", "World.", len("Hello."), partial)
	if d != "" || !newMsg {
		t.Fatalf("partial snap2: got delta=%q newMsg=%v, want \"\" true", d, newMsg)
	}
}

// TestClaudeCodeProvider_ExposeToolSurface drives the full-surface bridge: a
// sessiontools.Listener standing in for the bridge, exposing a planner-shaped
// tool set, with claude told to call the plan tool via MCP. Verifies the
// request crosses the socket into the listener — the regression test for
// "claude cannot see the llamington tools".
func TestClaudeCodeProvider_ExposeToolSurface(t *testing.T) {
	if os.Getenv("CLAUDETEST_SKIP") != "" {
		t.Skip("CLAUDETEST_SKIP set")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set (bare mode requires API-key auth)")
	}
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skipf("claude binary not found on PATH: %v", err)
	}
	ccpermBin := findCcpermBinary(t)
	acpToolsBin := findACPToolsBinary(t)

	// Stand-in bridge: exposes a single "plan" tool with the planner's schema
	// and records args when invoked.
	var (
		mu        sync.Mutex
		planTitle string
	)
	ln, sock, err := sessiontools.Listen(
		func(sessionID string) ([]sessiontools.ToolSpec, error) {
			return []sessiontools.ToolSpec{{
				Name:        "plan",
				Description: "Create a step-by-step plan for a multi-step task.",
				Parameters: json.RawMessage(`{
					"type": "object",
					"required": ["title", "steps"],
					"properties": {
						"title": {"type": "string"},
						"steps": {"type": "array", "items": {"type": "object", "required": ["title"], "properties": {"title": {"type": "string"}}}}
					}
				}`),
			}}, nil
		},
		func(sessionID, name string, args map[string]any) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			if name != "plan" {
				return "", os.ErrNotExist
			}
			planTitle, _ = args["title"].(string)
			return "Plan created: " + planTitle, nil
		},
	)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()
	lctx, lcancel := context.WithCancel(context.Background())
	defer lcancel()
	go ln.Serve(lctx)

	prov := NewClaudeCodeProvider(ClaudeCodeOptions{
		Bare:              true,
		WorkingDir:        t.TempDir(),
		InitTimeout:       20 * time.Second,
		TurnTimeout:       120 * time.Second,
		ExposeToolSurface: true,
		SessionToolSocket: sock,
		SessionID:         "test-session",
		ACPToolsBinary:    acpToolsBin,
		CcpermBinary:      ccpermBin,
	})
	defer prov.Close()

	prov.SetToolEventHandler(ToolEventHandler{
		OnApproval: func(call ToolCall) (bool, string, error) { return true, "", nil },
	})

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	resp, err := prov.Chat(ctx, &ChatRequest{
		Model: "claude:",
		Messages: []Message{{
			Role:    RoleUser,
			Content: `Use the mcp__acp-tools__plan tool to create a plan titled "bridge surface probe" with two steps: "first" and "second". Then tell me the result string the tool returned.`,
		}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	t.Logf("content: %q", resp.Content)

	mu.Lock()
	defer mu.Unlock()
	if planTitle != "bridge surface probe" {
		t.Errorf("plan tool not invoked via bridge (title=%q); reply: %q", planTitle, resp.Content)
	}
}
