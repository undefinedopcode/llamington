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

	err := logger.StartSession("session-123", "/home/user/project")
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
	logger.StartSession("test-session", "/tmp")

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
	logger.StartSession("test", "/tmp")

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
	logger.StartSession("session-1", "/home/user/project")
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
	logger.StartSession("session-1", "/tmp")
	logger.LogOutgoing(map[string]any{"test": 1})

	// Start second session (should close first)
	logger.StartSession("session-2", "/tmp")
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
