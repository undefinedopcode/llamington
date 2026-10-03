package remote

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// The link between a follower process and the leader: line-delimited JSON
// over a unix socket beside the secrets file. A follower sends its session's
// state and ring once (register), then every frame with the state as it
// stands after it; the leader sends phone input and the phone count back.
//
// Leadership is decided by the port. A process that cannot bind it follows
// whoever could; when the leader exits, every follower loses its link, and
// the first to bind the port leads from then on. Nothing is elected, nothing
// is stored: the port is the lock.

// wireMsg is one line on the unix socket in either direction.
type wireMsg struct {
	Kind    string          `json:"kind"` // register | frame (to the leader); input | clients (to the follower)
	Session *SessionState   `json:"session,omitempty"`
	Ring    []wireRing      `json:"ring,omitempty"`
	Seq     uint64          `json:"seq,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
	Input   *input          `json:"input,omitempty"`
	N       int             `json:"n,omitempty"`
	Reply   *replyMsg       `json:"reply,omitempty"`
}

// replyMsg answers an input that carried a Req: a workflow's instance, or
// why there is none.
type replyMsg struct {
	Req   string          `json:"req"`
	Data  json.RawMessage `json:"data,omitempty"`
	Error string          `json:"error,omitempty"`
}

type wireRing struct {
	Seq  uint64          `json:"seq"`
	Data json.RawMessage `json:"data"`
}

// SocketPath is the unix socket beside the secrets file: the same path for
// every process of one user, which is what makes them find each other.
func SocketPath(secretsPath string) string {
	return filepath.Join(filepath.Dir(secretsPath), "remote.sock")
}

// removeStaleSocket unlinks a socket file nobody answers on, so a new leader
// can listen there after a crash.
func removeStaleSocket(path string) error {
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	conn, err := net.DialTimeout("unix", path, 200*time.Millisecond)
	if err == nil {
		conn.Close()
		return errors.New("socket is in use")
	}
	return os.Remove(path)
}

// addrInUse reports whether a listen error means another process holds the
// port, which is the follower's cue rather than a failure.
func addrInUse(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE)
}

// followerLink is a live connection to the leader.
type followerLink struct {
	conn    net.Conn
	writeMu sync.Mutex
}

func (f *followerLink) write(m wireMsg) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	_ = f.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = f.conn.Write(append(data, '\n'))
	return err
}

// dialLeader connects to the leader's socket and registers the session with
// its state and ring.
func dialLeader(sockPath string, s *Session) (*followerLink, error) {
	conn, err := net.DialTimeout("unix", sockPath, time.Second)
	if err != nil {
		return nil, err
	}
	f := &followerLink{conn: conn}
	ring := s.ringCopy()
	wr := make([]wireRing, 0, len(ring))
	for _, e := range ring {
		wr = append(wr, wireRing{Seq: e.seq, Data: e.data})
	}
	state := s.State()
	if err := f.write(wireMsg{Kind: "register", Session: &state, Ring: wr}); err != nil {
		conn.Close()
		return nil, err
	}
	return f, nil
}

// readLoop delivers the leader's messages until the link drops.
func (f *followerLink) readLoop(onInput func(input), onClients func(int)) {
	r := bufio.NewReaderSize(f.conn, 1<<20)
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
		case "input":
			if m.Input != nil {
				onInput(*m.Input)
			}
		case "clients":
			onClients(m.N)
		}
	}
}

func (f *followerLink) close() {
	f.conn.Close()
}
