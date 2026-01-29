// Package transcript provides JSON message logging for ACP sessions.
package transcript

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/aprilzxd/ollama-acp/pkg/jsonrpc"
)

// Entry represents a logged message.
type Entry struct {
	Timestamp time.Time `json:"timestamp"`
	Direction string    `json:"direction"` // "incoming" or "outgoing"
	Message   any       `json:"message"`
}

// Logger logs JSON-RPC messages to transcript files.
type Logger struct {
	dir     string
	file    *os.File
	encoder *json.Encoder
	mu      sync.Mutex
}

// NewLogger creates a new transcript logger.
// The dir parameter specifies the base directory for transcripts.
func NewLogger(dir string) (*Logger, error) {
	// Expand ~ in path
	if len(dir) >= 2 && dir[:2] == "~/" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("get home dir: %w", err)
		}
		dir = filepath.Join(home, dir[2:])
	}

	// Create directory if it doesn't exist
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("create transcript dir: %w", err)
	}

	return &Logger{dir: dir}, nil
}

// StartSession creates a new transcript file for a session.
func (l *Logger) StartSession(sessionID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	// Close any existing file
	if l.file != nil {
		l.file.Close()
	}

	// Create new transcript file
	filename := filepath.Join(l.dir, sessionID+".jsonl")
	file, err := os.Create(filename)
	if err != nil {
		return fmt.Errorf("create transcript file: %w", err)
	}

	l.file = file
	l.encoder = json.NewEncoder(file)

	return nil
}

// LogIncoming logs an incoming message.
func (l *Logger) LogIncoming(msg *jsonrpc.Message) error {
	return l.log("incoming", msg)
}

// LogOutgoing logs an outgoing message.
func (l *Logger) LogOutgoing(msg any) error {
	return l.log("outgoing", msg)
}

// log writes an entry to the transcript file.
func (l *Logger) log(direction string, msg any) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.encoder == nil {
		return nil // No active session
	}

	entry := Entry{
		Timestamp: time.Now(),
		Direction: direction,
		Message:   msg,
	}

	if err := l.encoder.Encode(entry); err != nil {
		return fmt.Errorf("encode transcript entry: %w", err)
	}

	// Sync to ensure durability
	if l.file != nil {
		l.file.Sync()
	}

	return nil
}

// Close closes the transcript file.
func (l *Logger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.file != nil {
		err := l.file.Close()
		l.file = nil
		l.encoder = nil
		return err
	}
	return nil
}
