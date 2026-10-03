package remote

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	helloTimeout    = 5 * time.Second
	pingInterval    = 20 * time.Second
	pingPongTimeout = 45 * time.Second
	ringDepth       = 1000 // frames a session keeps for late joiners: a few turns of chat
	queueDepth      = 1024 // per-phone outbound queue before it is declared too slow
	failWindow      = time.Minute
	failLimit       = 3
	failBlock       = 10 * time.Minute
)

// The leader is the one llamington process on a machine that holds the
// remote port. It owns the phone sockets, the pairing check, the web app and
// push; every session on the machine, its own included, is a peer whose
// frames pass through intake and whose phone input it routes back.

// input is phone input bound for one session. Req, when set, is the key a
// reply must carry back (see leader.reply); Workflow names an instance.
type input struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	ID       json.RawMessage `json:"id,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
	Req      string          `json:"req,omitempty"`
	Workflow string          `json:"workflow,omitempty"`
}

// pendingReply is a phone's request waiting on a session's answer.
type pendingReply struct {
	sub      *subscriber
	req      string // the phone's own request id, echoed back
	session  string
	workflow string
	op       string
	timer    *time.Timer
}

// peer is one session as the leader mirrors it: state and ring kept current
// by intake, and a way to deliver input.
type peer struct {
	id    string
	local bool
	state SessionState
	ring  []ringEntry
	send  func(input)
	// notify tells a follower how many phones are attached; nil for local.
	notify func(n int)
}

type failRecord struct {
	count        int
	windowStart  time.Time
	blockedUntil time.Time
}

type leader struct {
	cfg         Config
	secrets     *Secrets
	secretsPath string
	static      fs.FS
	log         *slog.Logger
	host        string

	mu        sync.Mutex
	peers     map[string]*peer
	subs      map[*subscriber]struct{}
	fails     map[string]*failRecord
	followers map[net.Conn]struct{} // live follower links, closed on stop so they re-elect
	replies   map[string]*pendingReply
	replySeq  uint64

	ln     net.Listener
	srv    *http.Server
	addr   string
	unixLn net.Listener

	pushPolicy PushPolicy
	pushClient *http.Client

	onClients func(n int)
}

func newLeader(cfg Config, secrets *Secrets, secretsPath string, static fs.FS, host string, log *slog.Logger) *leader {
	return &leader{
		cfg: cfg, secrets: secrets, secretsPath: secretsPath, static: static, log: log, host: host,
		peers:     map[string]*peer{},
		subs:      map[*subscriber]struct{}{},
		fails:     map[string]*failRecord{},
		followers: map[net.Conn]struct{}{},
		replies:   map[string]*pendingReply{},
	}
}

// ask sends an input that expects an answer and remembers who asked. The
// answer arrives through reply, from the local session directly or from a
// follower over its link, and goes back to the phone as a workflow.result
// frame. An unanswered request times out so the phone is not left waiting.
func (l *leader) ask(p *peer, s *subscriber, in input, phoneReq string) {
	l.mu.Lock()
	l.replySeq++
	key := fmt.Sprintf("r%d", l.replySeq)
	pr := &pendingReply{sub: s, req: phoneReq, session: p.id, workflow: in.Workflow, op: in.Type}
	pr.timer = time.AfterFunc(15*time.Second, func() { l.reply(key, nil, "the session did not answer in time") })
	l.replies[key] = pr
	l.mu.Unlock()
	in.Req = key
	p.send(in)
}

// reply resolves a request by key and tells the phone that asked.
func (l *leader) reply(key string, data json.RawMessage, errStr string) {
	l.mu.Lock()
	pr := l.replies[key]
	delete(l.replies, key)
	l.mu.Unlock()
	if pr == nil {
		return
	}
	pr.timer.Stop()
	fields := map[string]any{"req": pr.req, "session": pr.session, "workflow": pr.workflow, "op": pr.op}
	if errStr != "" {
		fields["error"] = errStr
	} else if len(data) > 0 {
		fields["instance"] = data
	}
	pr.sub.send(frame("workflow.result", 0, fields))
}

// start serves on an already-bound TCP listener and opens the unix socket
// followers connect to.
func (l *leader) start(ln net.Listener, sockPath string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", l.handleWS)
	mux.HandleFunc("/", l.handleStatic)
	l.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	l.ln = ln
	l.addr = ln.Addr().String()
	go l.srv.Serve(ln)

	if sockPath != "" {
		_ = removeStaleSocket(sockPath)
		uln, err := net.Listen("unix", sockPath)
		if err != nil {
			l.log.Warn("remote: followers cannot join", "socket", sockPath, "error", err)
		} else {
			l.unixLn = uln
			go l.acceptFollowers(uln)
		}
	}
	l.log.Info("remote hub leading", "addr", l.addr)
	return nil
}

func (l *leader) stop() {
	l.mu.Lock()
	srv := l.srv
	uln := l.unixLn
	l.srv, l.ln, l.addr, l.unixLn = nil, nil, "", nil
	subs := make([]*subscriber, 0, len(l.subs))
	for s := range l.subs {
		subs = append(subs, s)
	}
	conns := make([]net.Conn, 0, len(l.followers))
	for c := range l.followers {
		conns = append(conns, c)
	}
	l.mu.Unlock()
	for _, s := range subs {
		s.close("hub stopped")
	}
	if uln != nil {
		uln.Close()
	}
	// Dropping the links is what tells followers to elect a new leader.
	for _, c := range conns {
		c.Close()
	}
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
}

// ---- peers ------------------------------------------------------------------

// addPeer registers a session with the leader. A follower brings its ring so
// a phone joining after a handoff still gets the recent past.
func (l *leader) addPeer(p *peer) {
	l.mu.Lock()
	l.peers[p.id] = p
	l.mu.Unlock()
	l.broadcastSessions()
}

func (l *leader) removePeer(id string) {
	l.mu.Lock()
	_, present := l.peers[id]
	delete(l.peers, id)
	l.mu.Unlock()
	if present {
		l.broadcastSessions()
	}
}

func (l *leader) peerList() []SessionState {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]SessionState, 0, len(l.peers))
	for _, p := range l.peers {
		out = append(out, p.state)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out
}

// broadcastSessions tells every phone the current session list.
func (l *leader) broadcastSessions() {
	l.broadcast(frame("sessions", 0, map[string]any{"sessions": l.peerList()}))
}

// intake takes one sequenced frame from a peer: mirrors its state and ring,
// forwards the frame to every phone, and buzzes when it is one of the three
// moments worth a notification.
func (l *leader) intake(id string, f sessionFrame) {
	l.mu.Lock()
	p := l.peers[id]
	if p == nil {
		l.mu.Unlock()
		return
	}
	identityChanged := p.state.Name != f.State.Name || p.state.Model != f.State.Model || p.state.ACPSession != f.State.ACPSession
	prev := p.state
	p.state = f.State
	p.ring = append(p.ring, ringEntry{seq: f.Seq, data: f.Data})
	if len(p.ring) > ringDepth {
		p.ring = p.ring[len(p.ring)-ringDepth:]
	}
	l.mu.Unlock()

	l.broadcast(f.Data)
	if identityChanged {
		l.broadcastSessions()
	}
	l.pushForFrame(f.State, f.Data)
	l.pushWorkflowChanges(prev, f.State)
}

func (l *leader) broadcast(data []byte) {
	l.mu.Lock()
	subs := make([]*subscriber, 0, len(l.subs))
	for s := range l.subs {
		subs = append(subs, s)
	}
	l.mu.Unlock()
	for _, s := range subs {
		s.send(data)
	}
}

func (l *leader) clients() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.subs)
}

func (l *leader) clientsChanged() {
	l.mu.Lock()
	n := len(l.subs)
	peers := make([]*peer, 0, len(l.peers))
	for _, p := range l.peers {
		peers = append(peers, p)
	}
	l.mu.Unlock()
	if l.onClients != nil {
		l.onClients(n)
	}
	for _, p := range peers {
		if p.notify != nil {
			p.notify(n)
		}
	}
}

// ---- followers over the unix socket ------------------------------------------

func (l *leader) acceptFollowers(uln net.Listener) {
	for {
		conn, err := uln.Accept()
		if err != nil {
			return
		}
		go l.serveFollower(conn)
	}
}

// serveFollower runs one follower's link: a register line with its state and
// ring, then frames; inputs and client counts go back the other way.
func (l *leader) serveFollower(conn net.Conn) {
	l.mu.Lock()
	l.followers[conn] = struct{}{}
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.followers, conn)
		l.mu.Unlock()
		conn.Close()
	}()
	var writeMu sync.Mutex
	write := func(m wireMsg) error {
		data, err := json.Marshal(m)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_, err = conn.Write(append(data, '\n'))
		return err
	}

	r := bufio.NewReaderSize(conn, 1<<20)
	var reg wireMsg
	_ = conn.SetReadDeadline(time.Now().Add(helloTimeout))
	if line, err := r.ReadBytes('\n'); err != nil || json.Unmarshal(line, &reg) != nil || reg.Kind != "register" || reg.Session == nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	p := &peer{id: reg.Session.ID, state: *reg.Session}
	for _, e := range reg.Ring {
		p.ring = append(p.ring, ringEntry{seq: e.Seq, data: e.Data})
	}
	p.send = func(in input) { _ = write(wireMsg{Kind: "input", Input: &in}) }
	p.notify = func(n int) { _ = write(wireMsg{Kind: "clients", N: n}) }
	l.addPeer(p)
	defer l.removePeer(p.id)
	l.log.Info("remote: follower joined", "session", p.id, "name", p.state.Name)
	_ = write(wireMsg{Kind: "clients", N: l.clients()})

	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var m wireMsg
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		switch m.Kind {
		case "frame":
			if m.Session != nil {
				l.intake(p.id, sessionFrame{Seq: m.Seq, Data: m.Data, State: *m.Session})
			}
		case "reply":
			if m.Reply != nil {
				l.reply(m.Reply.Req, m.Reply.Data, m.Reply.Error)
			}
		}
	}
}

// ---- phones ---------------------------------------------------------------------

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
		// reconnects and asks for what it missed from the rings.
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

func (l *leader) checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" || isLocalhost(hostOnly(strings.TrimPrefix(strings.TrimPrefix(origin, "https://"), "http://"))) {
		return true
	}
	return sameHost(origin, r.Host)
}

// handleStatic serves the web app with a single-page fallback: any path that
// is not a file gets index.html, which is how /remote reaches the app.
func (l *leader) handleStatic(w http.ResponseWriter, r *http.Request) {
	if l.static == nil {
		http.NotFound(w, r)
		return
	}
	p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if p == "" {
		p = "index.html"
	}
	if f, err := l.static.Open(p); err == nil {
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
			http.ServeFileFS(w, r, l.static, p)
			return
		}
		f.Close()
	}
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFileFS(w, r, l.static, "index.html")
}

func clientIP(r *http.Request) string {
	return hostOnly(r.RemoteAddr)
}

func (l *leader) blocked(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.fails[ip]
	return f != nil && time.Now().Before(f.blockedUntil)
}

func (l *leader) noteFailure(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	f := l.fails[ip]
	if f == nil || now.Sub(f.windowStart) > failWindow {
		f = &failRecord{windowStart: now}
		l.fails[ip] = f
	}
	f.count++
	if f.count >= failLimit {
		f.blockedUntil = now.Add(failBlock)
		l.log.Warn("remote: address blocked after repeated bad tokens", "ip", ip)
	}
}

func (l *leader) handleWS(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if l.blocked(ip) {
		http.Error(w, "too many failed attempts", http.StatusTooManyRequests)
		return
	}
	up := websocket.Upgrader{CheckOrigin: l.checkOrigin}
	conn, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	go l.serve(conn, ip)
}

// hello is the first frame a phone sends. since maps session id to the last
// sequence number seen, so a reconnect asks only for what it missed.
type hello struct {
	Type   string            `json:"type"`
	Token  string            `json:"token"`
	Since  map[string]uint64 `json:"since"`
	Client string            `json:"client"`
}

func (l *leader) tokenOK(token string) bool {
	want := l.secrets.Token
	return len(token) == len(want) && subtle.ConstantTimeCompare([]byte(token), []byte(want)) == 1
}

func (l *leader) serve(conn *websocket.Conn, ip string) {
	defer conn.Close()

	_ = conn.SetReadDeadline(time.Now().Add(helloTimeout))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		return
	}
	var hi hello
	// since may arrive as a bare number from an older app; treat as nothing seen.
	var loose struct {
		Since json.RawMessage `json:"since"`
	}
	_ = json.Unmarshal(raw, &loose)
	if err := json.Unmarshal(raw, &hi); err != nil {
		hi.Since = nil
		var alt struct {
			Type   string `json:"type"`
			Token  string `json:"token"`
			Client string `json:"client"`
		}
		_ = json.Unmarshal(raw, &alt)
		hi.Type, hi.Token, hi.Client = alt.Type, alt.Token, alt.Client
	}
	if hi.Type != "hello" || !l.tokenOK(hi.Token) {
		l.noteFailure(ip)
		time.Sleep(time.Second)
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "bad token"), time.Now().Add(time.Second))
		return
	}

	s := &subscriber{conn: conn, out: make(chan []byte, queueDepth), closed: make(chan struct{}), remote: ip}

	// Register, snapshot and replay under one lock so no frame can land
	// between the replay's end and the first live frame.
	l.mu.Lock()
	l.subs[s] = struct{}{}
	sessions := make([]SessionState, 0, len(l.peers))
	var replay [][]byte
	peers := make([]*peer, 0, len(l.peers))
	for _, p := range l.peers {
		peers = append(peers, p)
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].state.StartedAt.Before(peers[j].state.StartedAt) })
	for _, p := range peers {
		sessions = append(sessions, p.state)
		since := hi.Since[p.id]
		for _, e := range p.ring {
			if e.seq > since {
				replay = append(replay, e.data)
			}
		}
	}
	snapData := frame("snapshot", 0, map[string]any{
		"host": l.host, "sessions": sessions,
		"vapidPublicKey": l.vapidPublicKey(), "pushSubscriptions": len(l.secrets.PushSubscriptions),
	})
	l.mu.Unlock()
	l.clientsChanged()
	defer func() {
		l.mu.Lock()
		delete(l.subs, s)
		l.mu.Unlock()
		l.clientsChanged()
	}()

	s.out <- snapData
	if len(replay) > queueDepth-16 {
		replay = replay[len(replay)-(queueDepth-16):]
	}
	for _, d := range replay {
		s.out <- d
	}
	s.out <- frame("live", 0, nil)
	l.log.Info("remote: phone connected", "ip", ip, "client", hi.Client, "replayed", len(replay))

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
		l.handleInbound(s, raw)
	}
}

// inbound is any frame after hello.
type inbound struct {
	Type         string            `json:"type"`
	Session      string            `json:"session"`
	Text         string            `json:"text"`
	ID           json.RawMessage   `json:"id"`
	Result       json.RawMessage   `json:"result"`
	Subscription *PushSubscription `json:"subscription"`
	Endpoint     string            `json:"endpoint"`
	Workflow     string            `json:"workflow"`
	Req          string            `json:"req"`
}

func errFrame(msg string) []byte {
	return frame("error", 0, map[string]any{"message": msg})
}

// targetPeer resolves which session an input is for: the named one, or the
// only one when a phone did not say.
func (l *leader) targetPeer(id string) (*peer, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if id != "" {
		if p := l.peers[id]; p != nil {
			return p, ""
		}
		return nil, "that session is no longer running"
	}
	if len(l.peers) == 1 {
		for _, p := range l.peers {
			return p, ""
		}
	}
	if len(l.peers) == 0 {
		return nil, "no session is running"
	}
	return nil, "say which session"
}

func (l *leader) handleInbound(s *subscriber, raw []byte) {
	var in inbound
	if json.Unmarshal(raw, &in) != nil {
		s.send(errFrame("unreadable frame"))
		return
	}
	switch in.Type {
	case "ping":
		s.send(frame("pong", 0, nil))
		return
	case "push.subscribe":
		if in.Subscription == nil {
			s.send(errFrame("push.subscribe needs a subscription"))
			return
		}
		if err := l.addPushSubscription(*in.Subscription); err != nil {
			s.send(errFrame("could not save the subscription: " + err.Error()))
			return
		}
		s.send(frame("push.ok", 0, map[string]any{"subscribed": true, "count": l.pushSubscriptions()}))
		return
	case "push.unsubscribe":
		l.removePushSubscription(in.Endpoint)
		s.send(frame("push.ok", 0, map[string]any{"subscribed": false, "count": l.pushSubscriptions()}))
		return
	case "push.test":
		n, err := l.testPush()
		if err != nil && n == 0 {
			s.send(errFrame("test push failed: " + err.Error()))
			return
		}
		s.send(frame("push.ok", 0, map[string]any{"subscribed": true, "count": l.pushSubscriptions(), "sent": n}))
		return
	}

	p, why := l.targetPeer(in.Session)
	if p == nil {
		s.send(errFrame(why))
		return
	}
	l.mu.Lock()
	state := p.state
	l.mu.Unlock()

	switch in.Type {
	case "prompt":
		text := strings.TrimSpace(in.Text)
		switch {
		case text == "":
			s.send(errFrame("empty prompt"))
		case state.Turn.Active:
			s.send(errFrame("a turn is running; cancel it or wait for it to finish"))
		case strings.HasPrefix(text, "!") || strings.HasPrefix(text, "/"):
			s.send(errFrame("shell and slash commands are not available from the remote"))
		default:
			p.send(input{Type: "prompt", Text: text})
		}
	case "cancel":
		p.send(input{Type: "cancel"})
	case "respond":
		if state.Pending == nil {
			s.send(errFrame("nothing is waiting for an answer"))
			return
		}
		var pend struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal(state.Pending, &pend)
		if !jsonEqual(pend.ID, in.ID) {
			s.send(errFrame("that request was already answered"))
			return
		}
		p.send(input{Type: "respond", ID: in.ID, Result: in.Result})
	case "workflow.status", "workflow.cancel":
		if in.Workflow == "" {
			s.send(errFrame(in.Type + " needs a workflow id"))
			return
		}
		l.ask(p, s, input{Type: in.Type, Workflow: in.Workflow}, in.Req)
	default:
		s.send(errFrame("unknown frame type " + in.Type))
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

// dropAll disconnects every phone, e.g. after the token was rotated.
func (l *leader) dropAll(reason string) {
	l.mu.Lock()
	subs := make([]*subscriber, 0, len(l.subs))
	for s := range l.subs {
		subs = append(subs, s)
	}
	l.mu.Unlock()
	for _, s := range subs {
		s.close(reason)
	}
}
