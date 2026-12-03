package transcript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
)

func TestCwdToFolder(t *testing.T) {
	tests := []struct {
		cwd      string
		expected string
	}{
		{"/home/user/project", "home_user_project"},
		{"/tmp", "tmp"},
		{"", "_unknown"},
		{"/", ""},
		{"/home//user", "home_user"}, // Double slashes handled
		{"home/user/project", "home_user_project"},
	}

	for _, tt := range tests {
		t.Run(tt.cwd, func(t *testing.T) {
			result := cwdToFolder(tt.cwd)
			if result != tt.expected {
				t.Errorf("cwdToFolder(%q) = %q, want %q", tt.cwd, result, tt.expected)
			}
		})
	}
}

func TestNewLogger(t *testing.T) {
	dir := t.TempDir()

	logger, err := NewLogger(dir)
	if err != nil {
		t.Fatalf("NewLogger failed: %v", err)
	}

	if logger == nil {
		t.Fatal("expected non-nil logger")
	}

	if logger.dir != dir {
		t.Errorf("expected dir %q, got %q", dir, logger.dir)
	}
}

func TestNewLoggerCreatesDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "transcript", "dir")

	_, err := NewLogger(dir)
	if err != nil {
		t.Fatalf("NewLogger failed: %v", err)
	}

	// Directory should exist
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("directory was not created: %v", err)
	}

	if !info.IsDir() {
		t.Error("expected directory to be created")
	}
}

func TestStartSession(t *testing.T) {
	dir := t.TempDir()
	logger, _ := NewLogger(dir)

	err := logger.StartSession("session-123", "/home/user/project", 0)
	if err != nil {
		t.Fatalf("StartSession failed: %v", err)
	}

	// Check that file was created
	expectedPath := filepath.Join(dir, "home_user_project", "session-123.jsonl")
	if _, err := os.Stat(expectedPath); err != nil {
		t.Errorf("transcript file not created at expected path: %v", err)
	}
}

func TestLogIncomingAndOutgoing(t *testing.T) {
	dir := t.TempDir()
	logger, _ := NewLogger(dir)
	logger.StartSession("test-session", "/tmp", 0)

	// Log incoming message
	id := jsonrpc.NewStringID("1")
	inMsg := &jsonrpc.Message{
		JSONRPC: "2.0",
		Method:  "test/method",
		ID:      &id,
	}
	if err := logger.LogIncoming(inMsg); err != nil {
		t.Fatalf("LogIncoming failed: %v", err)
	}

	// Log outgoing message
	outMsg := map[string]any{
		"jsonrpc": "2.0",
		"result":  "ok",
		"id":      "1",
	}
	if err := logger.LogOutgoing(outMsg); err != nil {
		t.Fatalf("LogOutgoing failed: %v", err)
	}

	// Close to flush
	logger.Close()

	// Read the file and verify
	path := filepath.Join(dir, "tmp", "test-session.jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read transcript: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 lines, got %d", len(lines))
	}

	// Parse first entry
	var entry1 Entry
	if err := json.Unmarshal([]byte(lines[0]), &entry1); err != nil {
		t.Fatalf("failed to parse entry 1: %v", err)
	}
	if entry1.Direction != "incoming" {
		t.Errorf("expected direction 'incoming', got %q", entry1.Direction)
	}

	// Parse second entry
	var entry2 Entry
	if err := json.Unmarshal([]byte(lines[1]), &entry2); err != nil {
		t.Fatalf("failed to parse entry 2: %v", err)
	}
	if entry2.Direction != "outgoing" {
		t.Errorf("expected direction 'outgoing', got %q", entry2.Direction)
	}
}

func TestLogWithoutSession(t *testing.T) {
	dir := t.TempDir()
	logger, _ := NewLogger(dir)

	// Don't start a session - logging should be a no-op
	err := logger.LogIncoming(&jsonrpc.Message{})
	if err != nil {
		t.Errorf("expected no error when logging without session, got %v", err)
	}
}

func TestLoggerClose(t *testing.T) {
	dir := t.TempDir()
	logger, _ := NewLogger(dir)
	logger.StartSession("test", "/tmp", 0)

	err := logger.Close()
	if err != nil {
		t.Errorf("Close failed: %v", err)
	}

	// Double close should be safe
	err = logger.Close()
	if err != nil {
		t.Errorf("second Close failed: %v", err)
	}
}

func TestExtractPromptPreview(t *testing.T) {
	tests := []struct {
		name     string
		msg      any
		expected string
	}{
		{
			name: "valid prompt",
			msg: map[string]any{
				"method": "session/prompt",
				"params": map[string]any{
					"prompt": []any{
						map[string]any{"text": "Hello, world!"},
					},
				},
			},
			expected: "Hello, world!",
		},
		{
			name: "long prompt truncated",
			msg: map[string]any{
				"method": "session/prompt",
				"params": map[string]any{
					"prompt": []any{
						map[string]any{"text": "This is a very long prompt that should be truncated because it exceeds sixty characters"},
					},
				},
			},
			expected: "This is a very long prompt that should be truncated becau...",
		},
		{
			name:     "wrong method",
			msg:      map[string]any{"method": "other/method"},
			expected: "",
		},
		{
			name:     "not a map",
			msg:      "string message",
			expected: "",
		},
		{
			name:     "nil message",
			msg:      nil,
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := extractPromptPreview(tt.msg)
			if result != tt.expected {
				t.Errorf("extractPromptPreview() = %q, want %q", result, tt.expected)
			}
		})
	}
}

func TestAnyToJSON(t *testing.T) {
	tests := []struct {
		name     string
		input    any
		expected string
	}{
		{"nil", nil, ""},
		{"string", "hello", "hello"},
		{"map", map[string]any{"key": "value"}, `{"key":"value"}`},
		{"number", 42, "42"},
		{"bool", true, "true"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := anyToJSON(tt.input)
			if result != tt.expected {
				t.Errorf("anyToJSON(%v) = %q, want %q", tt.input, result, tt.expected)
			}
		})
	}
}

func TestListSessionsEmptyDir(t *testing.T) {
	dir := t.TempDir()

	sessions, err := ListSessions(dir, "/nonexistent/project")
	if err != nil {
		t.Fatalf("ListSessions failed: %v", err)
	}

	if len(sessions) != 0 {
		t.Errorf("expected 0 sessions, got %d", len(sessions))
	}
}

func TestListSessionsWithTranscripts(t *testing.T) {
	dir := t.TempDir()
	logger, _ := NewLogger(dir)

	// Create a session with some content
	logger.StartSession("session-1", "/home/user/project", 0)
	logger.LogIncoming(&jsonrpc.Message{
		Method: "session/prompt",
		Params: json.RawMessage(`{"prompt":[{"text":"Test prompt"}]}`),
	})
	logger.Close()

	// List sessions
	sessions, err := ListSessions(dir, "/home/user/project")
	if err != nil {
		t.Fatalf("ListSessions failed: %v", err)
	}

	if len(sessions) != 1 {
		t.Fatalf("expected 1 session, got %d", len(sessions))
	}

	if sessions[0].ID != "session-1" {
		t.Errorf("expected session ID 'session-1', got %q", sessions[0].ID)
	}
}

func TestStartSessionClosesExisting(t *testing.T) {
	dir := t.TempDir()
	logger, _ := NewLogger(dir)

	// Start first session
	logger.StartSession("session-1", "/tmp", 0)
	logger.LogOutgoing(map[string]any{"test": 1})

	// Start second session (should close first)
	logger.StartSession("session-2", "/tmp", 0)
	logger.LogOutgoing(map[string]any{"test": 2})
	logger.Close()

	// Both files should exist
	path1 := filepath.Join(dir, "tmp", "session-1.jsonl")
	path2 := filepath.Join(dir, "tmp", "session-2.jsonl")

	if _, err := os.Stat(path1); err != nil {
		t.Error("session-1.jsonl should exist")
	}
	if _, err := os.Stat(path2); err != nil {
		t.Error("session-2.jsonl should exist")
	}
}

func TestStartSessionSubagentDepthSeparatesPath(t *testing.T) {
	dir := t.TempDir()
	logger, _ := NewLogger(dir)

	// A top-level session (depth 0) lands in the project folder root.
	if err := logger.StartSession("main-session", "/home/user/project", 0); err != nil {
		t.Fatalf("StartSession main failed: %v", err)
	}
	logger.Close()

	// A subagent session (depth > 0) lands in the subagents/ subfolder.
	if err := logger.StartSession("sub-session", "/home/user/project", 1); err != nil {
		t.Fatalf("StartSession subagent failed: %v", err)
	}
	logger.Close()

	mainPath := filepath.Join(dir, "home_user_project", "main-session.jsonl")
	subPath := filepath.Join(dir, "home_user_project", "subagents", "sub-session.jsonl")

	if _, err := os.Stat(mainPath); err != nil {
		t.Errorf("main session transcript not at expected path %q: %v", mainPath, err)
	}
	if _, err := os.Stat(subPath); err != nil {
		t.Errorf("subagent transcript not at expected path %q: %v", subPath, err)
	}
}

func TestListSessionsExcludesSubagentTranscripts(t *testing.T) {
	dir := t.TempDir()
	logger, _ := NewLogger(dir)

	// Create a main session and a subagent session for the same project.
	logger.StartSession("main-session", "/home/user/project", 0)
	logger.LogIncoming(&jsonrpc.Message{
		Method: "session/prompt",
		Params: json.RawMessage(`{"prompt":[{"text":"Main prompt"}]}`),
	})
	logger.Close()

	logger.StartSession("sub-session", "/home/user/project", 1)
	logger.LogIncoming(&jsonrpc.Message{
		Method: "session/prompt",
		Params: json.RawMessage(`{"prompt":[{"text":"Subagent prompt"}]}`),
	})
	logger.Close()

	sessions, err := ListSessions(dir, "/home/user/project")
	if err != nil {
		t.Fatalf("ListSessions failed: %v", err)
	}

	if len(sessions) != 1 {
		t.Fatalf("expected 1 main session (subagent excluded), got %d: %+v", len(sessions), sessions)
	}
	if sessions[0].ID != "main-session" {
		t.Errorf("expected main-session, got %q", sessions[0].ID)
	}
}

func TestFindSessionDoesNotResolveSubagent(t *testing.T) {
	dir := t.TempDir()
	logger, _ := NewLogger(dir)

	logger.StartSession("sub-session", "/home/user/project", 1)
	logger.Close()

	if _, err := FindSession(dir, "sub-session"); err == nil {
		t.Error("FindSession should not resolve subagent transcripts, but it did")
	}
}

// TestLoadConversationReplaysLoadedContext checks that a resumed session's
// transcript, which starts with the session/load_context it was resumed
// with, loads back as the whole conversation and not only its newest turns.
func TestLoadConversationReplaysLoadedContext(t *testing.T) {
	lines := []string{
		`{"direction":"incoming","message":{"jsonrpc":"2.0","id":1,"method":"session/load_context","params":{"sessionId":"s2","messages":[` +
			`{"role":"user","content":"first question"},` +
			`{"role":"assistant","content":"first answer"},` +
			`{"role":"tool","toolName":"read","toolInput":"{}","toolOutput":"data"},` +
			`{"role":"system","content":"ignored"}]}}}`,
		`{"direction":"incoming","message":{"jsonrpc":"2.0","id":2,"method":"session/prompt","params":{"sessionId":"s2","prompt":[{"type":"text","text":"second question"}]}}}`,
		`{"direction":"outgoing","message":{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s2","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"second answer"}}}}}`,
	}
	path := filepath.Join(t.TempDir(), "s2.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	msgs, err := LoadConversation(path)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range msgs {
		got = append(got, m.Role+":"+m.Content+m.ToolOutput)
	}
	want := []string{"user:first question", "assistant:first answer", "tool:data", "user:second question", "assistant:second answer"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
	if msgs[2].ToolStatus != "completed" || msgs[2].ToolName != "read" {
		t.Fatalf("tool message = %+v", msgs[2])
	}
}
