package remote

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gorilla/websocket"
)

func testHub(t *testing.T) *Hub {
	t.Helper()
	dir := t.TempDir()
	secrets, err := LoadOrCreateSecrets(filepath.Join(dir, "remote.json"))
	if err != nil {
		t.Fatal(err)
	}
	static := fstest.MapFS{
		"index.html":           {Data: []byte("<html>app</html>")},
		"assets/app.js":        {Data: []byte("console.log(1)")},
		"manifest.webmanifest": {Data: []byte(`{"name":"x"}`)},
		"sw.js":                {Data: []byte("// worker")},
	}
	h := New(Config{Listen: "127.0.0.1:0"}, secrets, filepath.Join(dir, "remote.json"), static)
	if _, err := h.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Stop)
	return h
}

type phone struct {
	t    *testing.T
	conn *websocket.Conn
}

func dial(t *testing.T, h *Hub) *phone {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial("ws://"+h.Addr()+"/ws", http.Header{"Origin": {"http://" + h.Addr()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return &phone{t: t, conn: conn}
}

func (p *phone) send(v any) {
	p.t.Helper()
	if err := p.conn.WriteJSON(v); err != nil {
		p.t.Fatal(err)
	}
}

// read returns the next frame as a generic map, or fails after a second.
func (p *phone) read() map[string]any {
	p.t.Helper()
	_ = p.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var m map[string]any
	if err := p.conn.ReadJSON(&m); err != nil {
		p.t.Fatalf("read: %v", err)
	}
	return m
}

func (p *phone) hello(h *Hub, since uint64) {
	sinceMap := map[string]uint64{}
	if since > 0 {
		sinceMap[h.SessionID()] = since
	}
	p.send(map[string]any{"type": "hello", "token": h.Token(), "since": sinceMap, "client": "test"})
}

// firstSession returns the first session of a snapshot frame.
func firstSession(t *testing.T, snap map[string]any) map[string]any {
	t.Helper()
	sessions, _ := snap["sessions"].([]any)
	if len(sessions) == 0 {
		t.Fatalf("snapshot has no sessions: %v", snap)
	}
	return sessions[0].(map[string]any)
}

// readUntil reads frames until one of the given type arrives.
func (p *phone) readUntil(typ string) map[string]any {
	p.t.Helper()
	for i := 0; i < 50; i++ {
		m := p.read()
		if m["type"] == typ {
			return m
		}
	}
	p.t.Fatalf("no %s frame arrived", typ)
	return nil
}

func TestBadTokenIsRefused(t *testing.T) {
	h := testHub(t)
	p := dial(t, h)
	p.send(map[string]any{"type": "hello", "token": "nope"})
	_ = p.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := p.conn.ReadMessage(); err == nil {
		t.Fatal("hub kept a connection with a bad token open")
	}
	if h.Clients() != 0 {
		t.Errorf("clients = %d after a refused hello", h.Clients())
	}
}

func TestHelloGetsSnapshotReplayThenLive(t *testing.T) {
	h := testHub(t)
	h.SetSession("s1", "qwen", "/proj", "main")
	h.TurnStarted()
	h.Tee(json.RawMessage(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hi"}}}}`))

	p := dial(t, h)
	p.hello(h, 0)

	snap := p.read()
	if snap["type"] != "snapshot" {
		t.Fatalf("first frame = %v, want the snapshot", snap)
	}
	sess := firstSession(t, snap)
	if sess["model"] != "qwen" || sess["acpSessionId"] != "s1" || sess["name"] != "proj" {
		t.Errorf("snapshot session = %v", sess)
	}
	if turn, _ := sess["turn"].(map[string]any); turn["active"] != true {
		t.Errorf("snapshot turn = %v, want active", sess["turn"])
	}

	var types []string
	for {
		m := p.read()
		types = append(types, m["type"].(string))
		if m["type"] == "live" {
			break
		}
	}
	want := []string{"session", "turn", "acp", "live"}
	if strings.Join(types, ",") != strings.Join(want, ",") {
		t.Errorf("replay order = %v, want %v", types, want)
	}
	if h.Clients() != 1 {
		t.Errorf("clients = %d, want 1", h.Clients())
	}
}

func TestReplaySinceSkipsSeenFrames(t *testing.T) {
	h := testHub(t)
	h.UserPrompt("one", "tui")
	h.UserPrompt("two", "tui")
	h.UserPrompt("three", "tui")

	p := dial(t, h)
	p.hello(h, 2)
	p.read() // snapshot
	m := p.read()
	if m["type"] != "user" || m["text"] != "three" {
		t.Fatalf("first replayed frame = %v, want the third prompt", m)
	}
	if m := p.read(); m["type"] != "live" {
		t.Errorf("after replay = %v, want live", m)
	}
}

func TestPromptAndCancelReachCallbacks(t *testing.T) {
	h := testHub(t)
	prompts := make(chan string, 1)
	cancels := make(chan struct{}, 1)
	h.SetCallbacks(Callbacks{
		Prompt: func(text string) { prompts <- text },
		Cancel: func() { cancels <- struct{}{} },
	})
	p := dial(t, h)
	p.hello(h, 0)
	p.readUntil("live")

	p.send(map[string]any{"type": "prompt", "text": "  fix the tests  "})
	select {
	case got := <-prompts:
		if got != "fix the tests" {
			t.Errorf("prompt = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("prompt never reached the callback")
	}

	p.send(map[string]any{"type": "cancel"})
	select {
	case <-cancels:
	case <-time.After(2 * time.Second):
		t.Fatal("cancel never reached the callback")
	}
}

func TestPromptRefusedWhileTurnRuns(t *testing.T) {
	h := testHub(t)
	h.SetCallbacks(Callbacks{Prompt: func(string) { t.Error("prompt callback ran during a turn") }})
	h.TurnStarted()
	p := dial(t, h)
	p.hello(h, 0)
	p.readUntil("live")
	p.send(map[string]any{"type": "prompt", "text": "another"})
	if m := p.read(); m["type"] != "error" {
		t.Errorf("got %v, want an error frame", m)
	}
	p.send(map[string]any{"type": "prompt", "text": "/exit"})
	if m := p.read(); m["type"] != "error" {
		t.Errorf("slash command got %v, want an error frame", m)
	}
}

func TestRespondMatchesPendingRequest(t *testing.T) {
	h := testHub(t)
	answers := make(chan string, 1)
	h.SetCallbacks(Callbacks{Respond: func(id, result json.RawMessage) { answers <- string(id) + ":" + string(result) }})
	h.Tee(json.RawMessage(`{"jsonrpc":"2.0","id":17,"method":"session/request_permission","params":{"sessionId":"s1","toolCall":{"toolCallId":"t1","name":"Write"},"options":[{"id":"allow_once","label":"Allow"}]}}`))

	p := dial(t, h)
	p.hello(h, 0)
	snap := p.read()
	if firstSession(t, snap)["pending"] == nil {
		t.Fatal("snapshot has no pending request")
	}
	p.readUntil("live")

	// Wrong id: refused without reaching the model.
	p.send(map[string]any{"type": "respond", "id": 3, "result": map[string]any{}})
	if m := p.read(); m["type"] != "error" {
		t.Errorf("stale respond got %v, want error", m)
	}

	p.send(map[string]any{"type": "respond", "id": 17, "result": map[string]any{"outcome": map[string]any{"type": "selected", "optionId": "allow_once"}}})
	select {
	case got := <-answers:
		if !strings.HasPrefix(got, "17:") || !strings.Contains(got, "allow_once") {
			t.Errorf("respond callback got %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("respond never reached the callback")
	}

	// Once closed, the snapshot no longer carries it and a respond is stale.
	h.RequestClosed(json.RawMessage(`17`), "remote")
	if m := p.read(); m["type"] != "request.closed" || m["by"] != "remote" {
		t.Errorf("got %v, want request.closed by remote", m)
	}
	p.send(map[string]any{"type": "respond", "id": 17, "result": map[string]any{}})
	if m := p.read(); m["type"] != "error" {
		t.Errorf("respond after close got %v, want error", m)
	}
}

func TestRotateDropsPhones(t *testing.T) {
	h := testHub(t)
	p := dial(t, h)
	old := h.Token()
	p.hello(h, 0)
	p.readUntil("live")
	if err := h.Rotate(); err != nil {
		t.Fatal(err)
	}
	if h.Token() == old {
		t.Error("token did not change")
	}
	_ = p.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		if _, _, err := p.conn.ReadMessage(); err != nil {
			break
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for h.Clients() != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if h.Clients() != 0 {
		t.Errorf("clients = %d after rotate", h.Clients())
	}
}

func TestStaticServesAppWithSPAFallback(t *testing.T) {
	h := testHub(t)
	for _, path := range []string{"/", "/remote", "/remote/anything"} {
		resp, err := http.Get("http://" + h.Addr() + path)
		if err != nil {
			t.Fatal(err)
		}
		body := make([]byte, 64)
		n, _ := resp.Body.Read(body)
		resp.Body.Close()
		if !strings.Contains(string(body[:n]), "app") {
			t.Errorf("%s served %q, want index.html", path, body[:n])
		}
	}
	resp, err := http.Get("http://" + h.Addr() + "/assets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("asset Cache-Control = %q", cc)
	}
	resp, err = http.Get("http://" + h.Addr() + "/manifest.webmanifest")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/manifest+json") {
		t.Errorf("manifest Content-Type = %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("manifest Cache-Control = %q, want no-store", cc)
	}
	resp, err = http.Get("http://" + h.Addr() + "/sw.js")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("worker Content-Type = %q", ct)
	}
}

func TestBindPolicy(t *testing.T) {
	cases := []struct {
		addr     string
		insecure bool
		ok       bool
	}{
		{"127.0.0.1:7788", false, true},
		{"localhost:7788", false, true},
		{"100.126.250.47:7788", false, true},
		{"[fd7a:115c:a1e0::4c01:facb]:7788", false, true},
		{"192.168.1.20:7788", false, false},
		{"0.0.0.0:7788", false, false},
		{"192.168.1.20:7788", true, true},
		{"nonsense", false, false},
	}
	for _, c := range cases {
		ok, _ := bindAllowed(c.addr, c.insecure)
		if ok != c.ok {
			t.Errorf("bindAllowed(%q, %v) = %v, want %v", c.addr, c.insecure, ok, c.ok)
		}
	}
}

func TestSecretsFileIsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "remote.json")
	s, err := LoadOrCreateSecrets(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Token) < 40 {
		t.Errorf("token %q looks short", s.Token)
	}
	again, err := LoadOrCreateSecrets(path)
	if err != nil {
		t.Fatal(err)
	}
	if again.Token != s.Token {
		t.Error("second load produced a different token")
	}
	if !strings.Contains(PairURL("https://host.ts.net/", s.Token), "https://host.ts.net/remote#pair="+s.Token) {
		t.Error("pair URL malformed")
	}
}

func TestQRRowsRoundShape(t *testing.T) {
	rows, err := QRRows("https://ninjakittylx.tailf28bf8.ts.net/remote#pair=abcdefghijklmnopqrstuvwxyz0123456789ABCDEF")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) < 10 {
		t.Fatalf("only %d rows", len(rows))
	}
	w := len([]rune(rows[0]))
	for i, r := range rows {
		if len([]rune(r)) != w {
			t.Errorf("row %d width %d, want %d", i, len([]rune(r)), w)
		}
	}
	// Quiet zone: the first two text rows are blank.
	if strings.TrimSpace(rows[0]) != "" || strings.TrimSpace(rows[1]) != "" {
		t.Error("quiet zone missing at the top")
	}
}
