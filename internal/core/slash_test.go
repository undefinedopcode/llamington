package core

import (
	"context"
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
	"github.com/undefinedopcode/ollama-acp/internal/cron"
	"github.com/undefinedopcode/ollama-acp/internal/session"
)

// fakeProvider is an inert agent.Provider: the slash-command interpreter never
// makes a chat request for the commands under test (/help, /time, /context),
// so the methods only need to exist.
type fakeProvider struct{}

func (fakeProvider) Chat(ctx context.Context, req *agent.ChatRequest) (*agent.ChatResponse, error) {
	return &agent.ChatResponse{}, nil
}

func (fakeProvider) ChatStream(ctx context.Context, req *agent.ChatRequest, cb agent.StreamCallback) (*agent.ChatResponse, error) {
	return &agent.ChatResponse{}, nil
}

// newTestSession builds a session with no MCP servers or client capabilities.
func newTestSession() *session.Session {
	return session.NewSession("test-session", "/tmp", nil, nil, nil, 0, nil, nil, nil, 0)
}

func TestSlashHelp(t *testing.T) {
	s := &server{}
	out, send := s.slashResult(context.Background(), newTestSession(), "/help")
	if !send {
		t.Fatal("/help should produce output")
	}
	if !strings.HasPrefix(out, "Available commands:") {
		t.Fatalf("/help output missing header, got: %q", out)
	}
	for _, want := range []string{"/help", "/time", "/context", "/model", "/rag", "/memory", "/auto"} {
		if !strings.Contains(out, want) {
			t.Errorf("/help output missing %q", want)
		}
	}
}

func TestSlashTime(t *testing.T) {
	s := &server{}
	out, send := s.slashResult(context.Background(), newTestSession(), "/time")
	if !send {
		t.Fatal("/time should produce output")
	}
	if !strings.HasPrefix(out, "Current time: ") {
		t.Fatalf("/time output unexpected: %q", out)
	}
}

func TestSlashContextNoAgent(t *testing.T) {
	s := &server{}
	out, _ := s.slashResult(context.Background(), newTestSession(), "/context")
	if out != "No active session." {
		t.Fatalf("/context with no agent = %q, want %q", out, "No active session.")
	}
}

func TestSlashContextWithAgent(t *testing.T) {
	a := agent.New(fakeProvider{}, agent.WithModel("ollama:test"), agent.WithNumCtx(1000))
	a.RestoreHistory([]agent.Message{
		{Role: agent.RoleUser, Content: "hello"},
		{Role: agent.RoleAssistant, Content: "hi there"},
	})
	sess := newTestSession()
	sess.SetAgent(a, nil)

	s := &server{}
	out, send := s.slashResult(context.Background(), sess, "/context")
	if !send {
		t.Fatal("/context should produce output")
	}
	if !strings.HasPrefix(out, "Messages: 2") {
		t.Fatalf("/context output = %q, want prefix %q", out, "Messages: 2")
	}
	if !strings.Contains(out, "Max context: 1000") {
		t.Errorf("/context output missing max context, got: %q", out)
	}
}

func TestSlashUnknown(t *testing.T) {
	srv := &server{}
	out, send := srv.slashResult(context.Background(), newTestSession(), "/nope")
	if !send {
		t.Fatal("unknown command should still produce output")
	}
	if !strings.Contains(out, "Unknown command: /nope") {
		t.Fatalf("unexpected output for unknown command: %q", out)
	}
}

func TestSlashCronNotConfigured(t *testing.T) {
	srv := &server{engine: &Engine{}}
	out, send := srv.slashResult(context.Background(), newTestSession(), "/cron")
	if !send {
		t.Fatal("/cron should produce output")
	}
	if !strings.Contains(out, "not enabled") {
		t.Fatalf("/cron with no scheduler = %q, want 'not enabled'", out)
	}
}

func TestSlashCronListsEntries(t *testing.T) {
	dir := t.TempDir()
	mgr := cron.NewManager(cron.Config{Enabled: true, MaxSchedules: 10, MaxQueueDepth: 4, Dir: dir})
	mgr.SetFireFunc(func(sessionID, prompt, policy string) {})
	if err := mgr.Open(context.Background(), ""); err != nil {
		t.Fatalf("open cron manager: %v", err)
	}
	defer mgr.Close()

	eng := &Engine{}
	eng.SetCronScheduler(mgr)
	srv := &server{engine: eng}
	sess := newTestSession()

	if _, err := mgr.Create(context.Background(), cron.CreateArgs{
		Title:    "digest",
		Prompt:   "summarize",
		Schedule: "1h",
		SessionID: sess.ID,
	}); err != nil {
		t.Fatalf("create cron entry: %v", err)
	}

	out, send := srv.slashResult(context.Background(), sess, "/cron")
	if !send {
		t.Fatal("/cron should produce output")
	}
	if !strings.Contains(out, "1 scheduled prompt") {
		t.Fatalf("/cron output missing count, got: %q", out)
	}
	if !strings.Contains(out, "digest") {
		t.Errorf("/cron output missing entry title, got: %q", out)
	}
}
