package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"
)

// Hub is what a llamington process holds: its own session, and a role.
//
// The first process to bind the remote port leads: it owns the phone
// sockets, the web app and push, and takes every other process's session as
// a peer over a unix socket. Any later process follows, streaming its frames
// to the leader and taking phone input back. If the leader exits, the
// followers lose their link and race for the port; one leads from then on
// and the rest re-register with it, rings and all. The TUI calls the same
// methods whichever role the process has.

// Role of this process in the remote.
type Role string

const (
	RoleOff      Role = "off"
	RoleLeader   Role = "leader"
	RoleFollower Role = "follower"
)

type Hub struct {
	cfg         Config
	secrets     *Secrets
	secretsPath string
	static      fs.FS
	log         *slog.Logger
	host        string
	session     *Session
	pushPolicy  PushPolicy
	pushClient  *http.Client

	// OnClientsChanged, when set, is called with the number of attached
	// phones after every change so the status row can show a chip.
	OnClientsChanged func(n int)
	// OnRoleChanged, when set, is called when the process starts or stops
	// leading or following.
	OnRoleChanged func(role Role)

	mu       sync.Mutex
	role     Role
	leader   *leader
	link     *followerLink
	clients  int // as last reported by the leader, when following
	stopCh   chan struct{}
	stopping bool
}

// New builds a hub. static is the web app to serve (the embedded web UI
// dist); nil serves nothing but the socket.
func New(cfg Config, secrets *Secrets, secretsPath string, static fs.FS) *Hub {
	host, _ := os.Hostname()
	return &Hub{
		cfg: cfg, secrets: secrets, secretsPath: secretsPath, static: static,
		log:     slog.Default().With("component", "remote"),
		host:    host,
		session: newSession(host),
		role:    RoleOff,
	}
}

// ---- TUI-facing: session state -------------------------------------------------

// SetCallbacks installs the TUI's handlers for phone input.
func (h *Hub) SetCallbacks(cb Callbacks) { h.session.setCallbacks(cb) }

// SessionID is this process's session id as the phone knows it.
func (h *Hub) SessionID() string { return h.session.ID() }

// Callbacks returns the handlers installed by SetCallbacks.
func (h *Hub) Callbacks() Callbacks { return h.session.callbacks() }

// SetSession records the session identity shown in the header.
func (h *Hub) SetSession(acpSessionID, model, cwd, branch string) {
	h.session.setIdentity(acpSessionID, model, cwd, branch)
}

// SetPlan records the current plan (nil clears it).
func (h *Hub) SetPlan(plan json.RawMessage) { h.session.setPlan(plan) }

// Tee receives one JSON-RPC message the client read from the agent.
func (h *Hub) Tee(raw json.RawMessage) { h.session.tee(raw) }

// TurnStarted records a turn beginning.
func (h *Hub) TurnStarted() { h.session.turnStarted() }

// TurnEnded records a turn ending with its stop reason.
func (h *Hub) TurnEnded(stopReason string) { h.session.turnEnded(stopReason) }

// UserPrompt tells every phone a prompt was sent and from where.
func (h *Hub) UserPrompt(text, origin string) { h.session.userPrompt(text, origin) }

// RequestClosed clears the pending request and says who answered it.
func (h *Hub) RequestClosed(id json.RawMessage, by string) { h.session.requestClosed(id, by) }

// SetWorkflows records the latest poll of this process's workflow instances;
// phones hear about it only when the list changed.
func (h *Hub) SetWorkflows(list []WorkflowSummary) { h.session.setWorkflows(list) }

// SetPushPolicy sets which events push. It applies when this process leads.
func (h *Hub) SetPushPolicy(p PushPolicy) {
	h.mu.Lock()
	h.pushPolicy = p
	if h.leader != nil {
		h.leader.setPushPolicy(p)
	}
	h.mu.Unlock()
}

// ---- TUI-facing: status ---------------------------------------------------------

func (h *Hub) Config() Config  { return h.cfg }
func (h *Hub) Token() string   { return h.secrets.Token }
func (h *Hub) PairURL() string { return PairURL(h.cfg.Origin(), h.secrets.Token) }

// Role reports whether this process leads, follows or is off.
func (h *Hub) Role() Role {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.role
}

// Running reports whether the remote is on in this process, in either role.
func (h *Hub) Running() bool { return h.Role() != RoleOff }

// Addr is the bound address when leading, or the port being followed.
func (h *Hub) Addr() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch h.role {
	case RoleLeader:
		return h.leader.addr
	case RoleFollower:
		return h.cfg.ListenAddr()
	}
	return ""
}

// Clients is the number of phones attached to the leader.
func (h *Hub) Clients() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.role == RoleLeader {
		return h.leader.clients()
	}
	return h.clients
}

// Sessions lists every session the leader knows, when leading; otherwise
// just this one.
func (h *Hub) Sessions() []SessionState {
	h.mu.Lock()
	l := h.leader
	h.mu.Unlock()
	if l == nil {
		return []SessionState{h.session.State()}
	}
	return l.peerList()
}

// VAPIDPublicKey is what the phone passes to pushManager.subscribe.
func (h *Hub) VAPIDPublicKey() string {
	if h.secrets.VAPID == nil {
		return ""
	}
	return h.secrets.VAPID.Public
}

// errFollower is returned for operations only the leader can do.
var errFollower = errors.New("this terminal is following another; do that from the leader's /remote")

// PushSubscriptions is the number of phones registered for push, or -1 when
// following (the leader keeps the file).
func (h *Hub) PushSubscriptions() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.role == RoleLeader {
		return h.leader.pushSubscriptions()
	}
	return -1
}

// TestPush sends a test notification to every subscribed phone.
func (h *Hub) TestPush() (int, error) {
	h.mu.Lock()
	l := h.leader
	h.mu.Unlock()
	if l == nil {
		return 0, errFollower
	}
	return l.testPush()
}

// Rotate replaces the token and disconnects every phone. Leader only: the
// secrets file has one writer.
func (h *Hub) Rotate() error {
	h.mu.Lock()
	l := h.leader
	role := h.role
	h.mu.Unlock()
	if role == RoleFollower {
		return errFollower
	}
	if err := h.secrets.Rotate(h.secretsPath); err != nil {
		return err
	}
	if l != nil {
		l.dropAll("token rotated")
	}
	return nil
}

// ---- lifecycle -------------------------------------------------------------------

// Start joins the remote: lead if the port is free, follow if another
// process holds it. The returned address is the port either way.
func (h *Hub) Start() (string, error) {
	h.mu.Lock()
	if h.role != RoleOff {
		addr := h.cfg.ListenAddr()
		h.mu.Unlock()
		return addr, nil
	}
	addr := h.cfg.ListenAddr()
	if ok, why := bindAllowed(addr, h.cfg.AllowInsecure); !ok {
		h.mu.Unlock()
		return "", errors.New(why)
	}
	h.stopping = false
	h.stopCh = make(chan struct{})
	ln, err := net.Listen("tcp", addr)
	switch {
	case err == nil:
		h.becomeLeaderLocked(ln)
		h.mu.Unlock()
		h.roleChanged(RoleLeader)
		return addr, nil
	case addrInUse(err):
		h.role = RoleFollower
		stop := h.stopCh
		h.mu.Unlock()
		h.roleChanged(RoleFollower)
		go h.follow(stop)
		return addr, nil
	default:
		h.mu.Unlock()
		return "", fmt.Errorf("remote listen %s: %w", addr, err)
	}
}

// Stop leaves the remote: a leader closes its listener and every phone, a
// follower drops its link. Followers of a stopped leader elect a new one.
func (h *Hub) Stop() {
	h.mu.Lock()
	h.stopping = true
	if h.stopCh != nil {
		close(h.stopCh)
		h.stopCh = nil
	}
	l := h.leader
	link := h.link
	h.leader, h.link = nil, nil
	was := h.role
	h.role = RoleOff
	h.session.setSink(nil)
	h.mu.Unlock()
	if l != nil {
		l.stop()
	}
	if link != nil {
		link.close()
	}
	if was != RoleOff {
		h.roleChanged(RoleOff)
	}
}

func (h *Hub) roleChanged(r Role) {
	if h.OnRoleChanged != nil {
		h.OnRoleChanged(r)
	}
}

// becomeLeaderLocked turns this process into the leader on a bound listener.
func (h *Hub) becomeLeaderLocked(ln net.Listener) {
	l := newLeader(h.cfg, h.secrets, h.secretsPath, h.static, h.host, h.log)
	l.pushPolicy = h.pushPolicy
	l.pushClient = h.pushClient
	l.onClients = func(n int) {
		if h.OnClientsChanged != nil {
			h.OnClientsChanged(n)
		}
	}
	// The local session is a peer like any other, delivered by direct call.
	id := h.session.ID()
	local := &peer{id: id, local: true, state: h.session.State()}
	for _, e := range h.session.ringCopy() {
		local.ring = append(local.ring, ringEntry{seq: e.seq, data: e.data})
	}
	local.send = func(in input) { h.deliver(in, l.reply) }
	l.peers[id] = local
	h.session.setSink(func(f sessionFrame) { l.intake(id, f) })
	_ = l.start(ln, SocketPath(h.secretsPath))
	h.leader = l
	h.role = RoleLeader
}

// deliver hands phone input to the model through the callbacks. Inputs that
// expect an answer get it through reply, which reaches the leader directly
// when this process leads and over the link when it follows.
func (h *Hub) deliver(in input, reply func(key string, data json.RawMessage, errStr string)) {
	cb := h.session.callbacks()
	switch in.Type {
	case "prompt":
		if cb.Prompt != nil {
			cb.Prompt(in.Text)
		}
	case "cancel":
		if cb.Cancel != nil {
			cb.Cancel()
		}
	case "respond":
		if cb.Respond != nil {
			cb.Respond(in.ID, in.Result)
		}
	case "workflow.status":
		if cb.WorkflowStatus == nil {
			reply(in.Req, nil, "workflows are not available in this session")
			return
		}
		data, err := cb.WorkflowStatus(in.Workflow)
		if err != nil {
			reply(in.Req, nil, err.Error())
			return
		}
		reply(in.Req, data, "")
	case "workflow.cancel":
		if cb.WorkflowCancel == nil {
			reply(in.Req, nil, "workflows are not available in this session")
			return
		}
		if err := cb.WorkflowCancel(in.Workflow); err != nil {
			reply(in.Req, nil, err.Error())
			return
		}
		reply(in.Req, nil, "")
	}
}

// follow keeps a link to the leader, and takes the port itself whenever the
// leader is gone. It runs until Stop closes stop.
func (h *Hub) follow(stop chan struct{}) {
	backoff := 250 * time.Millisecond
	sock := SocketPath(h.secretsPath)
	for {
		select {
		case <-stop:
			return
		default:
		}

		if link, err := dialLeader(sock, h.session); err == nil {
			h.mu.Lock()
			if h.stopping {
				h.mu.Unlock()
				link.close()
				return
			}
			h.link = link
			h.session.setSink(func(f sessionFrame) {
				state := f.State
				_ = link.write(wireMsg{Kind: "frame", Seq: f.Seq, Data: f.Data, Session: &state})
			})
			h.mu.Unlock()
			h.log.Info("remote: following the leader", "socket", sock)
			backoff = 250 * time.Millisecond
			onInput := func(in input) {
				h.deliver(in, func(key string, data json.RawMessage, errStr string) {
					_ = link.write(wireMsg{Kind: "reply", Reply: &replyMsg{Req: key, Data: data, Error: errStr}})
				})
			}
			link.readLoop(onInput, func(n int) {
				h.mu.Lock()
				h.clients = n
				h.mu.Unlock()
				if h.OnClientsChanged != nil {
					h.OnClientsChanged(n)
				}
			})
			// The leader is gone (or dropped us).
			h.mu.Lock()
			if h.link == link {
				h.link = nil
			}
			h.session.setSink(nil)
			h.clients = 0
			h.mu.Unlock()
			if h.OnClientsChanged != nil {
				h.OnClientsChanged(0)
			}
			select {
			case <-stop:
				return
			default:
			}
		}

		// No leader answers: try to be it.
		ln, err := net.Listen("tcp", h.cfg.ListenAddr())
		if err == nil {
			h.mu.Lock()
			if h.stopping {
				h.mu.Unlock()
				ln.Close()
				return
			}
			h.becomeLeaderLocked(ln)
			h.mu.Unlock()
			h.roleChanged(RoleLeader)
			return
		}

		select {
		case <-stop:
			return
		case <-time.After(backoff):
		}
		if backoff < 2*time.Second {
			backoff *= 2
		}
	}
}
