package remote

import (
	"encoding/json"
	"net"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"
)

// freePort finds a port nobody holds right now, so two hubs can race for
// the same address the way two llamington processes do.
func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

// twoHubs builds two hubs sharing one secrets file and one port, as two
// terminals on one machine would, and starts them in order.
func twoHubs(t *testing.T) (a, b *Hub) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "remote.json")
	secrets, err := LoadOrCreateSecrets(path)
	if err != nil {
		t.Fatal(err)
	}
	addr := freePort(t)
	static := fstest.MapFS{"index.html": {Data: []byte("<html>app</html>")}}
	a = New(Config{Listen: addr}, secrets, path, static)
	b = New(Config{Listen: addr}, secrets, path, static)
	if _, err := a.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Stop(); b.Stop() })
	return a, b
}

func waitRole(t *testing.T, h *Hub, want Role) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if h.Role() == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("role = %s after 5s, want %s", h.Role(), want)
}

func waitSessions(t *testing.T, h *Hub, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(h.Sessions()) == n {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("leader knows %d sessions after 5s, want %d", len(h.Sessions()), n)
}

func TestSecondProcessFollowsTheFirst(t *testing.T) {
	a, b := twoHubs(t)
	if a.Role() != RoleLeader {
		t.Fatalf("first hub role = %s, want leader", a.Role())
	}
	if b.Role() != RoleFollower {
		t.Fatalf("second hub role = %s, want follower", b.Role())
	}
	waitSessions(t, a, 2)

	a.SetSession("acp-a", "qwen", "/home/april/proj-a", "main")
	b.SetSession("acp-b", "llama", "/home/april/proj-b", "")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		names := map[string]bool{}
		for _, s := range a.Sessions() {
			names[s.Name] = true
		}
		if names["proj-a"] && names["proj-b"] {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// A phone on the leader sees both sessions and frames from each, tagged.
	p := dial(t, a)
	p.hello(a, 0)
	snap := p.read()
	sessions, _ := snap["sessions"].([]any)
	if len(sessions) != 2 {
		t.Fatalf("snapshot lists %d sessions, want 2: %v", len(sessions), snap)
	}
	p.readUntil("live")

	b.UserPrompt("from b", "tui")
	m := p.readUntil("user")
	if m["session"] != b.SessionID() || m["text"] != "from b" {
		t.Errorf("follower frame = %v", m)
	}

	// Input named for the follower's session reaches the follower's model.
	prompts := make(chan string, 1)
	b.SetCallbacks(Callbacks{Prompt: func(text string) { prompts <- text }})
	p.send(map[string]any{"type": "prompt", "session": b.SessionID(), "text": "hello b"})
	select {
	case got := <-prompts:
		if got != "hello b" {
			t.Errorf("follower got prompt %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("prompt never reached the follower")
	}

	// With two sessions, an unaddressed input is refused rather than guessed.
	p.send(map[string]any{"type": "prompt", "text": "which?"})
	if m := p.read(); m["type"] != "error" {
		t.Errorf("unaddressed prompt got %v, want error", m)
	}

	// The follower hears how many phones are attached.
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && b.Clients() != 1 {
		time.Sleep(20 * time.Millisecond)
	}
	if b.Clients() != 1 {
		t.Errorf("follower clients = %d, want 1", b.Clients())
	}
}

func TestFollowerTakesOverWhenLeaderStops(t *testing.T) {
	a, b := twoHubs(t)
	waitSessions(t, a, 2)
	b.SetSession("acp-b", "llama", "/home/april/proj-b", "")
	b.UserPrompt("before handoff", "tui")
	time.Sleep(100 * time.Millisecond)

	a.Stop()
	waitRole(t, b, RoleLeader)

	// The new leader serves on the same port, lists only itself, and replays
	// its own ring from before the handoff.
	p := dial(t, b)
	p.hello(b, 0)
	snap := p.read()
	sessions, _ := snap["sessions"].([]any)
	if len(sessions) != 1 || sessions[0].(map[string]any)["id"] != b.SessionID() {
		t.Fatalf("new leader snapshot = %v", snap)
	}
	m := p.readUntil("user")
	if m["text"] != "before handoff" {
		t.Errorf("ring not replayed after handoff: %v", m)
	}

	// The old leader can come back and now follows.
	if _, err := a.Start(); err != nil {
		t.Fatal(err)
	}
	waitRole(t, a, RoleFollower)
	waitSessions(t, b, 2)
}

func TestRespondRoutesToFollowersPendingRequest(t *testing.T) {
	a, b := twoHubs(t)
	waitSessions(t, a, 2)
	answers := make(chan string, 1)
	b.SetCallbacks(Callbacks{Respond: func(id, result json.RawMessage) { answers <- string(id) }})
	b.Tee(json.RawMessage(`{"jsonrpc":"2.0","id":41,"method":"session/request_permission","params":{"sessionId":"s","toolCall":{"toolCallId":"t","name":"Write"},"options":[]}}`))

	p := dial(t, a)
	p.hello(a, 0)
	snap := p.read()
	pendingSeen := false
	for _, s := range snap["sessions"].([]any) {
		if s.(map[string]any)["id"] == b.SessionID() && s.(map[string]any)["pending"] != nil {
			pendingSeen = true
		}
	}
	if !pendingSeen {
		t.Fatalf("leader snapshot does not carry the follower's pending request: %v", snap)
	}
	p.readUntil("live")
	p.send(map[string]any{"type": "respond", "session": b.SessionID(), "id": 41, "result": map[string]any{"outcome": map[string]any{"type": "selected", "optionId": "allow_once"}}})
	select {
	case got := <-answers:
		if got != "41" {
			t.Errorf("follower respond id = %s", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("respond never reached the follower")
	}
}
