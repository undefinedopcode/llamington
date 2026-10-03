package remote

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	helloTimeout    = 5 * time.Second
	pingInterval    = 20 * time.Second
	pingPongTimeout = 45 * time.Second
	ringDepth       = 1000 // frames kept for late joiners: a few turns of chat
	queueDepth      = 1024 // per-phone outbound queue before it is declared too slow
	failWindow      = time.Minute
	failLimit       = 3
	failBlock       = 10 * time.Minute
)

// Callbacks is how phone input reaches the TUI model. Each is invoked on the
// hub's goroutine and must return quickly; the TUI side pushes a message onto
// its own channel.
type Callbacks struct {
	// Prompt sends text as a new user prompt.
	Prompt func(text string)
	// Cancel cancels the running turn.
	Cancel func()
	// Respond answers the open permission or question request. id is the
	// JSON-RPC id as it appeared on the wire; result is the response body in
	// ACP's shape (RequestPermissionResponse or AskUserQuestionResponse).
	Respond func(id, result json.RawMessage)
}

// Turn mirrors the TUI's turn clock for the snapshot.
type Turn struct {
	Active     bool      `json:"active"`
	StartedAt  time.Time `json:"startedAt,omitempty"`
	StopReason string    `json:"stopReason,omitempty"`
}

// Snapshot is what a phone receives right after a valid hello: enough to draw
// the header and any pending sheet before the replay arrives.
type Snapshot struct {
	SessionID string          `json:"sessionId"`
	Model     string          `json:"model"`
	Cwd       string          `json:"cwd"`
	Branch    string          `json:"branch,omitempty"`
	Host      string          `json:"host"`
	Turn      Turn            `json:"turn"`
	Pending   json.RawMessage `json:"pending,omitempty"` // the open request, as the JSON-RPC request frame
	Plan      json.RawMessage `json:"plan,omitempty"`
	Seq       uint64          `json:"seq"` // newest sequence number; live frames continue from here
}

type ringEntry struct {
	seq  uint64
	data []byte
}

type failRecord struct {
	count        int
	windowStart  time.Time
	blockedUntil time.Time
}

// Hub is the remote endpoint. One per llamington process.
type Hub struct {
	cfg         Config
	secrets     *Secrets
	secretsPath string
	static      fs.FS
	cb          Callbacks
	log         *slog.Logger

	// OnClientsChanged, when set, is called with the subscriber count after
	// every connect and disconnect so the status row can show a chip.
	OnClientsChanged func(n int)

	mu    sync.Mutex
	state Snapshot
	ring  []ringEntry
	seq   uint64
	subs  map[*subscriber]struct{}
	fails map[string]*failRecord

	ln   net.Listener
	srv  *http.Server
	addr string

	// Web Push (push.go): which events buzz, and the HTTP client used to
	// reach push services (nil for the default; tests inject one).
	pushPolicy PushPolicy
	pushClient *http.Client
}

// New builds a hub. static is the web app to serve (the embedded web UI
// dist); nil serves nothing but the socket.
func New(cfg Config, secrets *Secrets, secretsPath string, static fs.FS) *Hub {
	host, _ := os.Hostname()
	return &Hub{
		cfg:         cfg,
		secrets:     secrets,
		secretsPath: secretsPath,
		static:      static,
		log:         slog.Default().With("component", "remote"),
		state:       Snapshot{Host: host},
		subs:        map[*subscriber]struct{}{},
		fails:       map[string]*failRecord{},
	}
}

// SetCallbacks installs the TUI's handlers for phone input.
func (h *Hub) SetCallbacks(cb Callbacks) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cb = cb
}

// Config returns the hub's configuration.
func (h *Hub) Config() Config { return h.cfg }

// Token returns the current pairing token.
func (h *Hub) Token() string { return h.secrets.Token }

// PairURL is what the pairing QR encodes.
func (h *Hub) PairURL() string { return PairURL(h.cfg.Origin(), h.secrets.Token) }

// Rotate replaces the token and disconnects every phone.
func (h *Hub) Rotate() error {
	if err := h.secrets.Rotate(h.secretsPath); err != nil {
		return err
	}
	h.dropAll("token rotated")
	return nil
}

// Running reports whether the listener is up.
func (h *Hub) Running() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ln != nil
}

// Addr is the bound address while running.
func (h *Hub) Addr() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.addr
}

// Clients is the number of connected phones.
func (h *Hub) Clients() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// Start binds the listener and serves. It refuses addresses the transport
// policy does not allow without TLS (see bindAllowed).
func (h *Hub) Start() (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ln != nil {
		return h.addr, nil
	}
	addr := h.cfg.ListenAddr()
	if ok, why := bindAllowed(addr, h.cfg.AllowInsecure); !ok {
		return "", errors.New(why)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", fmt.Errorf("remote listen %s: %w", addr, err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", h.handleWS)
	mux.HandleFunc("/", h.handleStatic)
	h.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	h.ln = ln
	h.addr = ln.Addr().String()
	go h.srv.Serve(ln)
	h.log.Info("remote hub listening", "addr", h.addr)
	return h.addr, nil
}

// Stop closes the listener and every connection. The ring is kept so a
// restart replays as before.
func (h *Hub) Stop() {
	h.mu.Lock()
	srv := h.srv
	h.srv, h.ln, h.addr = nil, nil, ""
	h.mu.Unlock()
	h.dropAll("hub stopped")
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
}

// ---- state and broadcast -------------------------------------------------

// SetSession records the session identity shown in the header.
func (h *Hub) SetSession(sessionID, model, cwd, branch string) {
	h.mu.Lock()
	h.state.SessionID, h.state.Model, h.state.Cwd, h.state.Branch = sessionID, model, cwd, branch
	h.mu.Unlock()
	h.Event("session", map[string]any{"sessionId": sessionID, "model": model, "cwd": cwd, "branch": branch})
}

// SetPlan records the current plan (nil clears it). Plan updates also arrive
// as session updates through the tee; this keeps the snapshot current.
func (h *Hub) SetPlan(plan json.RawMessage) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.state.Plan = plan
}

// Tee receives one JSON-RPC message the client read from the agent: a
// session/update notification, or a permission or question request. It is
// forwarded verbatim inside an acp frame, and a request becomes the pending
// request of the snapshot until request.closed clears it.
func (h *Hub) Tee(raw json.RawMessage) {
	var probe struct {
		Method string          `json:"method"`
		ID     json.RawMessage `json:"id"`
		Params struct {
			Update json.RawMessage `json:"update"`
		} `json:"params"`
	}
	_ = json.Unmarshal(raw, &probe)

	var paramsRaw json.RawMessage
	h.mu.Lock()
	isRequest := len(probe.ID) > 0 && (probe.Method == "session/request_permission" || probe.Method == "session/ask_user_question")
	if isRequest {
		h.state.Pending = append(json.RawMessage(nil), raw...)
		var full struct {
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(raw, &full)
		paramsRaw = full.Params
	}
	if probe.Method == "session/update" {
		var upd struct {
			Kind string `json:"sessionUpdate"`
		}
		if json.Unmarshal(probe.Params.Update, &upd) == nil && upd.Kind == "plan_update" {
			var p struct {
				Content json.RawMessage `json:"content"`
			}
			if json.Unmarshal(probe.Params.Update, &p) == nil {
				h.state.Plan = p.Content
			}
		}
	}
	h.mu.Unlock()

	h.Event("acp", map[string]any{"msg": raw})
	if isRequest {
		h.pushForRequest(probe.Method, paramsRaw)
	}
}

// TurnStarted records a turn beginning and tells every phone.
func (h *Hub) TurnStarted() {
	h.mu.Lock()
	h.state.Turn = Turn{Active: true, StartedAt: time.Now()}
	h.mu.Unlock()
	h.Event("turn", map[string]any{"state": "started"})
}

// TurnEnded records a turn ending with its stop reason.
func (h *Hub) TurnEnded(stopReason string) {
	h.mu.Lock()
	started := h.state.Turn.StartedAt
	h.state.Turn = Turn{Active: false, StopReason: stopReason}
	h.state.Pending = nil
	h.mu.Unlock()
	var elapsed time.Duration
	if !started.IsZero() {
		elapsed = time.Since(started)
	}
	h.Event("turn", map[string]any{"state": "ended", "stopReason": stopReason, "elapsed": elapsed.Seconds()})
	h.pushForTurnEnd(stopReason, elapsed)
}

// UserPrompt tells every phone a prompt was sent and from where.
func (h *Hub) UserPrompt(text, origin string) {
	h.Event("user", map[string]any{"text": text, "origin": origin})
}

// RequestClosed clears the pending request and tells every phone who
// answered it: "tui", "remote" or "cancelled".
func (h *Hub) RequestClosed(id json.RawMessage, by string) {
	h.mu.Lock()
	h.state.Pending = nil
	h.mu.Unlock()
	h.Event("request.closed", map[string]any{"id": id, "by": by})
}

// Event broadcasts a sequenced frame of the given type and remembers it in
// the ring.
func (h *Hub) Event(typ string, fields map[string]any) {
	h.mu.Lock()
	h.seq++
	seq := h.seq
	data := frame(typ, seq, fields)
	h.ring = append(h.ring, ringEntry{seq: seq, data: data})
	if len(h.ring) > ringDepth {
		h.ring = h.ring[len(h.ring)-ringDepth:]
	}
	subs := make([]*subscriber, 0, len(h.subs))
	for s := range h.subs {
		subs = append(subs, s)
	}
	h.mu.Unlock()
	for _, s := range subs {
		s.send(data)
	}
}

// frame marshals {"type":..., "seq":..., ...fields}. seq 0 is omitted.
func frame(typ string, seq uint64, fields map[string]any) []byte {
	m := make(map[string]any, len(fields)+2)
	for k, v := range fields {
		m[k] = v
	}
	m["type"] = typ
	if seq > 0 {
		m["seq"] = seq
	}
	data, err := json.Marshal(m)
	if err != nil {
		data, _ = json.Marshal(map[string]any{"type": "error", "message": "unmarshalable frame"})
	}
	return data
}

// ---- subscribers ----------------------------------------------------------

type subscriber struct {
	conn    *websocket.Conn
	out     chan []byte
	closed  chan struct{}
	once    sync.Once
	reason  string
	resync  bool
	remote  string
	writeMu sync.Mutex
}

func (s *subscriber) send(data []byte) {
	select {
	case s.out <- data:
	default:
		// The phone is slower than the stream. Drop it with a resync so it
		// reconnects and asks for what it missed from the ring.
		s.resync = true
		s.close("too slow")
	}
}

func (s *subscriber) close(reason string) {
	s.once.Do(func() {
		s.reason = reason
		close(s.closed)
	})
}

func (h *Hub) remove(s *subscriber) {
	h.mu.Lock()
	_, present := h.subs[s]
	delete(h.subs, s)
	n := len(h.subs)
	h.mu.Unlock()
	if present && h.OnClientsChanged != nil {
		h.OnClientsChanged(n)
	}
}

func (h *Hub) dropAll(reason string) {
	h.mu.Lock()
	subs := make([]*subscriber, 0, len(h.subs))
	for s := range h.subs {
		subs = append(subs, s)
	}
	h.mu.Unlock()
	for _, s := range subs {
		s.close(reason)
	}
}

// ---- HTTP -----------------------------------------------------------------

func (h *Hub) checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" || isLocalhost(hostOnly(strings.TrimPrefix(strings.TrimPrefix(origin, "https://"), "http://"))) {
		return true
	}
	return sameHost(origin, r.Host)
}

// handleStatic serves the web app with a single-page fallback: any path that
// is not a file gets index.html, which is how /remote reaches the app.
func (h *Hub) handleStatic(w http.ResponseWriter, r *http.Request) {
	if h.static == nil {
		http.NotFound(w, r)
		return
	}
	p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if p == "" {
		p = "index.html"
	}
	if f, err := h.static.Open(p); err == nil {
		if info, err := f.Stat(); err == nil && !info.IsDir() {
			f.Close()
			if strings.HasPrefix(p, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				// The worker and the manifest must never be stale: a browser
				// checks them on every launch of the installed app.
				w.Header().Set("Cache-Control", "no-store")
			}
			if strings.HasSuffix(p, ".webmanifest") {
				// Go's mime table does not know the extension; without the
				// type Chrome ignores the manifest and never offers install.
				w.Header().Set("Content-Type", "application/manifest+json")
			}
			http.ServeFileFS(w, r, h.static, p)
			return
		}
		f.Close()
	}
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFileFS(w, r, h.static, "index.html")
}

func clientIP(r *http.Request) string {
	return hostOnly(r.RemoteAddr)
}

// blocked reports whether an address has failed too many hellos recently.
func (h *Hub) blocked(ip string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	f := h.fails[ip]
	return f != nil && time.Now().Before(f.blockedUntil)
}

func (h *Hub) noteFailure(ip string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	f := h.fails[ip]
	if f == nil || now.Sub(f.windowStart) > failWindow {
		f = &failRecord{windowStart: now}
		h.fails[ip] = f
	}
	f.count++
	if f.count >= failLimit {
		f.blockedUntil = now.Add(failBlock)
		h.log.Warn("remote: address blocked after repeated bad tokens", "ip", ip)
	}
}

func (h *Hub) handleWS(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if h.blocked(ip) {
		http.Error(w, "too many failed attempts", http.StatusTooManyRequests)
		return
	}
	up := websocket.Upgrader{CheckOrigin: h.checkOrigin}
	conn, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	go h.serve(conn, ip)
}

// hello is the first frame a phone sends.
type hello struct {
	Type   string `json:"type"`
	Token  string `json:"token"`
	Since  uint64 `json:"since"`
	Client string `json:"client"`
}

func (h *Hub) serve(conn *websocket.Conn, ip string) {
	defer conn.Close()

	// The first frame must be a valid hello, quickly.
	_ = conn.SetReadDeadline(time.Now().Add(helloTimeout))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		return
	}
	var hi hello
	if json.Unmarshal(raw, &hi) != nil || hi.Type != "hello" || !h.tokenOK(hi.Token) {
		h.noteFailure(ip)
		time.Sleep(time.Second)
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "bad token"), time.Now().Add(time.Second))
		return
	}

	s := &subscriber{conn: conn, out: make(chan []byte, queueDepth), closed: make(chan struct{}), remote: ip}

	// Register, snapshot and replay under one lock so no frame can land
	// between the replay's end and the first live frame.
	h.mu.Lock()
	h.subs[s] = struct{}{}
	n := len(h.subs)
	snap := h.state
	snap.Seq = h.seq
	snapData := frame("snapshot", 0, map[string]any{
		"sessionId": snap.SessionID, "model": snap.Model, "cwd": snap.Cwd, "branch": snap.Branch,
		"host": snap.Host, "turn": snap.Turn, "pending": snap.Pending, "plan": snap.Plan, "seq": snap.Seq,
		"vapidPublicKey": h.VAPIDPublicKey(), "pushSubscriptions": len(h.secrets.PushSubscriptions),
	})
	var replay [][]byte
	for _, e := range h.ring {
		if e.seq > hi.Since {
			replay = append(replay, e.data)
		}
	}
	h.mu.Unlock()
	if h.OnClientsChanged != nil {
		h.OnClientsChanged(n)
	}
	defer h.remove(s)

	s.out <- snapData
	// A replay longer than the queue keeps the newest frames; the oldest
	// would have been dropped as too slow anyway.
	if len(replay) > queueDepth-16 {
		replay = replay[len(replay)-(queueDepth-16):]
	}
	for _, d := range replay {
		s.out <- d
	}
	s.out <- frame("live", 0, nil)
	h.log.Info("remote: phone connected", "ip", ip, "client", hi.Client, "replayed", len(replay))

	// Writer: drains the queue; on close, optionally sends resync.
	go func() {
		for {
			select {
			case <-s.closed:
				if s.resync {
					s.writeMu.Lock()
					_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
					_ = conn.WriteMessage(websocket.TextMessage, frame("resync", 0, nil))
					s.writeMu.Unlock()
				}
				_ = conn.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseNormalClosure, s.reason), time.Now().Add(time.Second))
				conn.Close()
				return
			case data := <-s.out:
				s.writeMu.Lock()
				_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
				err := conn.WriteMessage(websocket.TextMessage, data)
				s.writeMu.Unlock()
				if err != nil {
					s.close("write failed")
					return
				}
			}
		}
	}()

	// Keepalive, as the web UI does it.
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(pingPongTimeout))
	})
	_ = conn.SetReadDeadline(time.Now().Add(pingPongTimeout))
	go func() {
		t := time.NewTicker(pingInterval)
		defer t.Stop()
		for {
			select {
			case <-s.closed:
				return
			case <-t.C:
				s.writeMu.Lock()
				err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second))
				s.writeMu.Unlock()
				if err != nil {
					s.close("ping failed")
					return
				}
			}
		}
	}()

	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			s.close("read ended")
			return
		}
		h.handleInbound(s, raw)
	}
}

func (h *Hub) tokenOK(token string) bool {
	want := h.secrets.Token
	return len(token) == len(want) && subtle.ConstantTimeCompare([]byte(token), []byte(want)) == 1
}

// inbound is any frame after hello.
type inbound struct {
	Type         string            `json:"type"`
	Text         string            `json:"text"`
	ID           json.RawMessage   `json:"id"`
	Result       json.RawMessage   `json:"result"`
	Subscription *PushSubscription `json:"subscription"`
	Endpoint     string            `json:"endpoint"`
}

func (h *Hub) handleInbound(s *subscriber, raw []byte) {
	var in inbound
	if json.Unmarshal(raw, &in) != nil {
		s.send(frame("error", 0, map[string]any{"message": "unreadable frame"}))
		return
	}
	h.mu.Lock()
	cb := h.cb
	turnActive := h.state.Turn.Active
	pending := h.state.Pending
	h.mu.Unlock()

	switch in.Type {
	case "ping":
		s.send(frame("pong", 0, nil))
	case "prompt":
		text := strings.TrimSpace(in.Text)
		switch {
		case text == "":
			s.send(frame("error", 0, map[string]any{"message": "empty prompt"}))
		case turnActive:
			s.send(frame("error", 0, map[string]any{"message": "a turn is running; cancel it or wait for it to finish"}))
		case strings.HasPrefix(text, "!") || strings.HasPrefix(text, "/"):
			s.send(frame("error", 0, map[string]any{"message": "shell and slash commands are not available from the remote"}))
		case cb.Prompt == nil:
			s.send(frame("error", 0, map[string]any{"message": "no session to prompt"}))
		default:
			cb.Prompt(text)
		}
	case "cancel":
		if cb.Cancel != nil {
			cb.Cancel()
		}
	case "respond":
		if pending == nil {
			s.send(frame("error", 0, map[string]any{"message": "nothing is waiting for an answer"}))
			return
		}
		var p struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal(pending, &p)
		if !jsonEqual(p.ID, in.ID) {
			s.send(frame("error", 0, map[string]any{"message": "that request was already answered"}))
			return
		}
		if cb.Respond != nil {
			cb.Respond(in.ID, in.Result)
		}
	case "push.subscribe":
		if in.Subscription == nil {
			s.send(frame("error", 0, map[string]any{"message": "push.subscribe needs a subscription"}))
			return
		}
		if err := h.addPushSubscription(*in.Subscription); err != nil {
			s.send(frame("error", 0, map[string]any{"message": "could not save the subscription: " + err.Error()}))
			return
		}
		s.send(frame("push.ok", 0, map[string]any{"subscribed": true, "count": h.PushSubscriptions()}))
	case "push.unsubscribe":
		h.removePushSubscription(in.Endpoint)
		s.send(frame("push.ok", 0, map[string]any{"subscribed": false, "count": h.PushSubscriptions()}))
	case "push.test":
		n, err := h.TestPush()
		if err != nil && n == 0 {
			s.send(frame("error", 0, map[string]any{"message": "test push failed: " + err.Error()}))
			return
		}
		s.send(frame("push.ok", 0, map[string]any{"subscribed": true, "count": h.PushSubscriptions(), "sent": n}))
	default:
		s.send(frame("error", 0, map[string]any{"message": "unknown frame type " + in.Type}))
	}
}

// jsonEqual compares two JSON values by their canonical encoding, so 17 and
// "17" stay distinct but whitespace does not matter.
func jsonEqual(a, b json.RawMessage) bool {
	var va, vb any
	if json.Unmarshal(a, &va) != nil || json.Unmarshal(b, &vb) != nil {
		return false
	}
	ca, _ := json.Marshal(va)
	cb, _ := json.Marshal(vb)
	return string(ca) == string(cb)
}
