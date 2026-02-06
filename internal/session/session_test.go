package session

import (
	"testing"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

func TestNewSession(t *testing.T) {
	id := "test-session-123"
	cwd := "/home/user/project"
	mcpServers := []acp.MCPServer{{Name: "test-server"}}
	clientCaps := &acp.ClientCapabilities{Terminal: true}

	sess := NewSession(id, cwd, mcpServers, clientCaps, nil, 0, nil)

	if sess.ID != id {
		t.Errorf("expected ID %q, got %q", id, sess.ID)
	}

	if sess.CWD != cwd {
		t.Errorf("expected CWD %q, got %q", cwd, sess.CWD)
	}

	if len(sess.MCPServers) != 1 {
		t.Errorf("expected 1 MCP server, got %d", len(sess.MCPServers))
	}

	if sess.ClientCaps == nil || !sess.ClientCaps.Terminal {
		t.Error("expected ClientCaps with Terminal=true")
	}

	if sess.CreatedAt.IsZero() {
		t.Error("expected CreatedAt to be set")
	}

	if time.Since(sess.CreatedAt) > time.Second {
		t.Error("expected CreatedAt to be recent")
	}
}

func TestSessionContext(t *testing.T) {
	sess := NewSession("test", "/tmp", nil, nil, nil, 0, nil)

	ctx := sess.Context()
	if ctx == nil {
		t.Fatal("expected non-nil context")
	}

	// Context should not be cancelled initially
	select {
	case <-ctx.Done():
		t.Error("expected context to not be done")
	default:
		// OK
	}
}

func TestSessionActivePrompt(t *testing.T) {
	sess := NewSession("test", "/tmp", nil, nil, nil, 0, nil)

	// Initially not active
	if sess.IsActivePrompt() {
		t.Error("expected no active prompt initially")
	}

	// Set active
	sess.SetActivePrompt(true)
	if !sess.IsActivePrompt() {
		t.Error("expected active prompt after SetActivePrompt(true)")
	}

	// Set inactive
	sess.SetActivePrompt(false)
	if sess.IsActivePrompt() {
		t.Error("expected no active prompt after SetActivePrompt(false)")
	}
}

func TestSessionAgentGetSet(t *testing.T) {
	sess := NewSession("test", "/tmp", nil, nil, nil, 0, nil)

	// Initially nil
	if sess.Agent() != nil {
		t.Error("expected nil agent initially")
	}

	// Note: We can't easily test SetAgent without creating a real agent,
	// but we can verify the nil case works
}

func TestSessionClose(t *testing.T) {
	sess := NewSession("test", "/tmp", nil, nil, nil, 0, nil)

	err := sess.Close()
	if err != nil {
		t.Errorf("expected no error on close, got %v", err)
	}

	// Context should be cancelled after close
	select {
	case <-sess.Context().Done():
		// OK - context is cancelled
	default:
		t.Error("expected context to be done after Close")
	}
}

func TestManagerNewSession(t *testing.T) {
	mgr := NewManager()

	req := &acp.NewSessionRequest{
		CWD: "/home/user/project",
	}

	sess, err := mgr.NewSession(req)
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}

	if sess.ID == "" {
		t.Error("expected session ID to be set")
	}

	if sess.CWD != "/home/user/project" {
		t.Errorf("expected CWD '/home/user/project', got %q", sess.CWD)
	}
}

func TestManagerGetSession(t *testing.T) {
	mgr := NewManager()

	// Create a session
	req := &acp.NewSessionRequest{CWD: "/tmp"}
	sess, _ := mgr.NewSession(req)

	// Should be able to retrieve it
	retrieved, err := mgr.GetSession(sess.ID)
	if err != nil {
		t.Fatalf("GetSession failed: %v", err)
	}

	if retrieved.ID != sess.ID {
		t.Error("retrieved session ID doesn't match")
	}
}

func TestManagerGetSessionNotFound(t *testing.T) {
	mgr := NewManager()

	_, err := mgr.GetSession("nonexistent-id")
	if err == nil {
		t.Error("expected error for nonexistent session")
	}
}

func TestManagerCloseSession(t *testing.T) {
	mgr := NewManager()

	// Create a session
	req := &acp.NewSessionRequest{CWD: "/tmp"}
	sess, _ := mgr.NewSession(req)
	id := sess.ID

	// Close it
	err := mgr.CloseSession(id)
	if err != nil {
		t.Fatalf("CloseSession failed: %v", err)
	}

	// Should no longer be retrievable
	_, err = mgr.GetSession(id)
	if err == nil {
		t.Error("expected error after closing session")
	}
}

func TestManagerCloseSessionNotFound(t *testing.T) {
	mgr := NewManager()

	err := mgr.CloseSession("nonexistent-id")
	if err == nil {
		t.Error("expected error for closing nonexistent session")
	}
}

func TestManagerCloseAll(t *testing.T) {
	mgr := NewManager()

	// Create multiple sessions
	for i := 0; i < 3; i++ {
		mgr.NewSession(&acp.NewSessionRequest{CWD: "/tmp"})
	}

	// Close all
	mgr.CloseAll()

	// All sessions should be gone - trying to create and retrieve should work fresh
	sess, _ := mgr.NewSession(&acp.NewSessionRequest{CWD: "/tmp"})
	retrieved, err := mgr.GetSession(sess.ID)
	if err != nil {
		t.Fatal("expected to create new session after CloseAll")
	}
	if retrieved == nil {
		t.Fatal("expected to retrieve new session")
	}
}

func TestManagerClientCapabilities(t *testing.T) {
	mgr := NewManager()

	// Initially nil
	if mgr.ClientCapabilities() != nil {
		t.Error("expected nil capabilities initially")
	}

	// Set capabilities
	caps := &acp.ClientCapabilities{
		Terminal: true,
	}
	mgr.SetClientCapabilities(caps)

	// Retrieve
	retrieved := mgr.ClientCapabilities()
	if retrieved == nil {
		t.Fatal("expected capabilities to be set")
	}

	if !retrieved.Terminal {
		t.Error("expected capabilities to match")
	}
}

func TestManagerNewSessionInheritsCapabilities(t *testing.T) {
	mgr := NewManager()

	// Set capabilities before creating session
	caps := &acp.ClientCapabilities{Terminal: true}
	mgr.SetClientCapabilities(caps)

	// Create session
	sess, _ := mgr.NewSession(&acp.NewSessionRequest{CWD: "/tmp"})

	// Session should have inherited capabilities
	if sess.ClientCaps == nil {
		t.Fatal("expected session to have client caps")
	}

	if !sess.ClientCaps.Terminal {
		t.Error("expected session to inherit Terminal capability")
	}
}

func TestNewSessionWithHiddenTools(t *testing.T) {
	hiddenTools := []string{"acp-tools__edit", "acp-tools__write"}
	sess := NewSession("test", "/tmp", nil, nil, hiddenTools, 0, nil)

	if len(sess.HiddenTools) != 2 {
		t.Errorf("expected 2 hidden tools, got %d", len(sess.HiddenTools))
	}

	if sess.HiddenTools[0] != "acp-tools__edit" {
		t.Errorf("expected first hidden tool to be 'acp-tools__edit', got %q", sess.HiddenTools[0])
	}
}

func TestManagerNewSessionWithHiddenTools(t *testing.T) {
	mgr := NewManager()

	req := &acp.NewSessionRequest{
		CWD:         "/tmp",
		HiddenTools: []string{"acp-tools__edit"},
	}

	sess, err := mgr.NewSession(req)
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}

	if len(sess.HiddenTools) != 1 {
		t.Errorf("expected 1 hidden tool, got %d", len(sess.HiddenTools))
	}

	if sess.HiddenTools[0] != "acp-tools__edit" {
		t.Errorf("expected hidden tool 'acp-tools__edit', got %q", sess.HiddenTools[0])
	}
}
