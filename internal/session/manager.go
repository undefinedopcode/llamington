package session

import (
	"fmt"
	"sync"

	"github.com/google/uuid"
	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// Manager manages multiple sessions.
type Manager struct {
	sessions   map[string]*Session
	mu         sync.RWMutex
	clientCaps *acp.ClientCapabilities
}

// NewManager creates a new session manager.
func NewManager() *Manager {
	return &Manager{
		sessions: make(map[string]*Session),
	}
}

// SetClientCapabilities stores capabilities from the initialize request.
func (m *Manager) SetClientCapabilities(caps *acp.ClientCapabilities) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clientCaps = caps
}

// ClientCapabilities returns the stored client capabilities.
func (m *Manager) ClientCapabilities() *acp.ClientCapabilities {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.clientCaps
}

// NewSession creates a new session.
func (m *Manager) NewSession(req *acp.NewSessionRequest) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	id := uuid.New().String()
	session := NewSession(id, req.CWD, req.MCPServers, m.clientCaps, req.HiddenTools, req.MaxTurns, req.AllowedBashPrefixes, req.AutoMode, req.VisionProxy, req.SubagentDepth)
	session.AllowedTools = req.AllowedTools
	session.ExtraToolsTag = req.ExtraToolsTag
	session.Skills = req.Skills

	m.sessions[id] = session
	return session, nil
}

// GetSession retrieves a session by ID.
func (m *Manager) GetSession(id string) (*Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	session, ok := m.sessions[id]
	if !ok {
		return nil, fmt.Errorf("session not found: %s", id)
	}
	return session, nil
}

// CloseSession closes and removes a session.
func (m *Manager) CloseSession(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	session, ok := m.sessions[id]
	if !ok {
		return fmt.Errorf("session not found: %s", id)
	}

	delete(m.sessions, id)
	return session.Close()
}

// CloseAll closes all sessions.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	defer m.mu.Unlock()

	for id, session := range m.sessions {
		session.Close()
		delete(m.sessions, id)
	}
}
