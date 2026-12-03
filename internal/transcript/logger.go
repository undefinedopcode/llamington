// Package transcript provides JSON message logging for ACP sessions.
package transcript

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/undefinedopcode/ollama-acp/pkg/jsonrpc"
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

// cwdToFolder converts a CWD path to a folder name.
// Replaces path separators with underscores and handles edge cases.
func cwdToFolder(cwd string) string {
	if cwd == "" {
		return "_unknown"
	}

	// Clean the path
	cwd = filepath.Clean(cwd)

	// Remove leading slash for absolute paths
	cwd = strings.TrimPrefix(cwd, "/")

	// Replace path separators with underscores
	folder := strings.ReplaceAll(cwd, string(filepath.Separator), "_")

	// Also handle forward slashes on Windows
	folder = strings.ReplaceAll(folder, "/", "_")

	// Remove any double underscores
	for strings.Contains(folder, "__") {
		folder = strings.ReplaceAll(folder, "__", "_")
	}

	return folder
}

// StartSession creates a new transcript file for a session.
// The cwd parameter is used to organize transcripts by project.
// The subagentDepth parameter distinguishes top-level sessions (0) from
// subagent sessions (>0): subagent transcripts are written into a
// "subagents" subfolder so that ListSessions and FindSession — which only
// scan top-level *.jsonl — naturally exclude them. Subagent transcripts are
// not resumable; this keeps the /resume picker and -continue flag showing
// only main sessions.
func (l *Logger) StartSession(sessionID, cwd string, subagentDepth int) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	// Close any existing file
	if l.file != nil {
		l.file.Close()
	}

	// Create project folder based on CWD
	projectFolder := cwdToFolder(cwd)
	projectDir := filepath.Join(l.dir, projectFolder)
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		return fmt.Errorf("create project transcript dir: %w", err)
	}

	// Subagent transcripts are segregated into a subagents/ subfolder so
	// they are excluded from the main-session listing (ListSessions only
	// scans top-level *.jsonl in the project folder).
	if subagentDepth > 0 {
		projectDir = filepath.Join(projectDir, "subagents")
		if err := os.MkdirAll(projectDir, 0755); err != nil {
			return fmt.Errorf("create subagent transcript dir: %w", err)
		}
	}

	// Create new transcript file
	filename := filepath.Join(projectDir, sessionID+".jsonl")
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

// SessionInfo contains summary info about a saved session.
type SessionInfo struct {
	ID        string    // Session UUID
	Path      string    // Full path to transcript file
	StartTime time.Time // When session started
	Preview   string    // First user message (truncated)
}

// ListSessions returns available sessions for a project, newest first.
func ListSessions(transcriptDir, cwd string) ([]SessionInfo, error) {
	// Expand ~ in path
	if len(transcriptDir) >= 2 && transcriptDir[:2] == "~/" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("get home dir: %w", err)
		}
		transcriptDir = filepath.Join(home, transcriptDir[2:])
	}

	projectFolder := cwdToFolder(cwd)
	projectDir := filepath.Join(transcriptDir, projectFolder)

	// List transcript files
	entries, err := os.ReadDir(projectDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil // No sessions yet
		}
		return nil, fmt.Errorf("read transcript dir: %w", err)
	}

	var sessions []SessionInfo
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}

		path := filepath.Join(projectDir, entry.Name())
		info, err := parseSessionInfo(path)
		if err != nil {
			continue // Skip files we can't parse
		}
		sessions = append(sessions, info)
	}

	// Sort by start time, newest first
	for i := 0; i < len(sessions)-1; i++ {
		for j := i + 1; j < len(sessions); j++ {
			if sessions[j].StartTime.After(sessions[i].StartTime) {
				sessions[i], sessions[j] = sessions[j], sessions[i]
			}
		}
	}

	return sessions, nil
}

// FindSession locates a transcript file by session ID, searching all project
// folders under transcriptDir. Returns the full path, or an error if not found.
// Unlike ListSessions (which is scoped to one project folder), FindSession
// resolves any session id regardless of which project created it.
//
// FindSession intentionally only looks at top-level <projectFolder>/<id>.jsonl
// files (one level deep) and does NOT descend into the "subagents/" subfolder.
// Subagent transcripts are not resumable — you don't resume a subagent — so
// excluding them here is the desired behavior. If debug access to subagent
// transcripts is later needed, extend FindSession to also check the
// subagents/ subdir; that is out of scope for this change.
func FindSession(transcriptDir, sessionID string) (string, error) {
	// Expand ~ in path
	if len(transcriptDir) >= 2 && transcriptDir[:2] == "~/" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("get home dir: %w", err)
		}
		transcriptDir = filepath.Join(home, transcriptDir[2:])
	}

	entries, err := os.ReadDir(transcriptDir)
	if err != nil {
		return "", fmt.Errorf("read transcript dir: %w", err)
	}

	target := sessionID + ".jsonl"
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(transcriptDir, entry.Name(), target)
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("session %s not found", sessionID)
}

// parseSessionInfo extracts summary info from a transcript file.
func parseSessionInfo(path string) (SessionInfo, error) {
	info := SessionInfo{
		ID:   strings.TrimSuffix(filepath.Base(path), ".jsonl"),
		Path: path,
	}

	file, err := os.Open(path)
	if err != nil {
		return info, err
	}
	defer file.Close()

	decoder := json.NewDecoder(file)

	// Read entries to find start time and first user prompt
	for {
		var entry Entry
		if err := decoder.Decode(&entry); err != nil {
			break // EOF or error
		}

		// First entry gives us the start time
		if info.StartTime.IsZero() {
			info.StartTime = entry.Timestamp
		}

		// Look for first user prompt
		if info.Preview == "" && entry.Direction == "incoming" {
			info.Preview = extractPromptPreview(entry.Message)
		}

		// Stop once we have both
		if !info.StartTime.IsZero() && info.Preview != "" {
			break
		}
	}

	return info, nil
}

// extractPromptPreview extracts the first user prompt text from a message.
func extractPromptPreview(msg any) string {
	// Message is a map from JSON unmarshaling
	msgMap, ok := msg.(map[string]any)
	if !ok {
		return ""
	}

	// Check if it's a session/prompt method
	method, _ := msgMap["method"].(string)
	if method != "session/prompt" {
		return ""
	}

	// Extract prompt text from params
	params, ok := msgMap["params"].(map[string]any)
	if !ok {
		return ""
	}

	prompt, ok := params["prompt"].([]any)
	if !ok || len(prompt) == 0 {
		return ""
	}

	// Get first content block
	block, ok := prompt[0].(map[string]any)
	if !ok {
		return ""
	}

	text, _ := block["text"].(string)

	// Truncate for preview
	if len(text) > 60 {
		text = text[:57] + "..."
	}

	return text
}

// ConversationMessage represents a message in a conversation.
type ConversationMessage struct {
	Role    string // "user", "assistant", or "tool"
	Content string

	// Tool call fields (only for Role == "tool")
	ToolName   string
	ToolInput  string
	ToolOutput string
	ToolStatus string // "completed" or "failed"
}

// LoadConversation loads the conversation history from a transcript.
func LoadConversation(path string) ([]ConversationMessage, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	var messages []ConversationMessage
	var currentAssistantMsg strings.Builder

	for {
		var entry Entry
		if err := decoder.Decode(&entry); err != nil {
			break // EOF or error
		}

		msgMap, ok := entry.Message.(map[string]any)
		if !ok {
			continue
		}

		method, _ := msgMap["method"].(string)

		// A resumed session starts with the history it was loaded with, sent
		// as session/load_context. Replay it, so resuming a resumed session
		// brings back the whole conversation and not only its newest turns.
		if method == "session/load_context" && entry.Direction == "incoming" {
			if currentAssistantMsg.Len() > 0 {
				messages = append(messages, ConversationMessage{
					Role:    "assistant",
					Content: currentAssistantMsg.String(),
				})
				currentAssistantMsg.Reset()
			}
			messages = append(messages, loadedContext(msgMap)...)
			continue
		}

		// Handle user prompts
		if method == "session/prompt" && entry.Direction == "incoming" {
			// Flush any pending assistant message
			if currentAssistantMsg.Len() > 0 {
				messages = append(messages, ConversationMessage{
					Role:    "assistant",
					Content: currentAssistantMsg.String(),
				})
				currentAssistantMsg.Reset()
			}

			// Extract user prompt
			if text := extractFullPrompt(msgMap); text != "" {
				messages = append(messages, ConversationMessage{
					Role:    "user",
					Content: text,
				})
			}
		}

		// Handle session updates
		if method == "session/update" && entry.Direction == "outgoing" {
			params, ok := msgMap["params"].(map[string]any)
			if !ok {
				continue
			}
			update, ok := params["update"].(map[string]any)
			if !ok {
				continue
			}
			updateType, _ := update["sessionUpdate"].(string)

			// Handle assistant message chunks
			if updateType == "agent_message_chunk" {
				content, ok := update["content"].(map[string]any)
				if ok {
					text, _ := content["text"].(string)
					currentAssistantMsg.WriteString(text)
				}
			}

			// Handle tool calls (only completed ones with output)
			if updateType == "tool_call" || updateType == "tool_call_update" {
				toolCall, ok := update["toolCall"].(map[string]any)
				if !ok {
					// Try direct fields (newer format)
					toolCall = update
				}

				status, _ := toolCall["status"].(string)

				// Only include completed tool calls
				if status == "completed" {
					// Get rawOutput - could be string or object
					rawOutput := anyToJSON(toolCall["rawOutput"])
					if rawOutput == "" {
						continue
					}

					// Flush pending assistant message first
					if currentAssistantMsg.Len() > 0 {
						messages = append(messages, ConversationMessage{
							Role:    "assistant",
							Content: currentAssistantMsg.String(),
						})
						currentAssistantMsg.Reset()
					}

					title, _ := toolCall["title"].(string)
					rawInput := anyToJSON(toolCall["rawInput"])

					messages = append(messages, ConversationMessage{
						Role:       "tool",
						ToolName:   title,
						ToolInput:  rawInput,
						ToolOutput: rawOutput,
						ToolStatus: status,
					})
				}
			}
		}
	}

	// Flush final assistant message
	if currentAssistantMsg.Len() > 0 {
		messages = append(messages, ConversationMessage{
			Role:    "assistant",
			Content: currentAssistantMsg.String(),
		})
	}

	return messages, nil
}

// loadedContext extracts the messages of a session/load_context request.
// Tool messages come back as completed tool calls, the only kind
// LoadConversation keeps.
func loadedContext(msgMap map[string]any) []ConversationMessage {
	params, ok := msgMap["params"].(map[string]any)
	if !ok {
		return nil
	}
	list, ok := params["messages"].([]any)
	if !ok {
		return nil
	}
	var out []ConversationMessage
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		str := func(k string) string { s, _ := m[k].(string); return s }
		cm := ConversationMessage{
			Role:       str("role"),
			Content:    str("content"),
			ToolName:   str("toolName"),
			ToolInput:  str("toolInput"),
			ToolOutput: str("toolOutput"),
		}
		switch cm.Role {
		case "tool":
			cm.ToolStatus = "completed"
		case "user", "assistant":
		default:
			continue
		}
		out = append(out, cm)
	}
	return out
}

// extractFullPrompt extracts the full prompt text from a session/prompt message.
func extractFullPrompt(msgMap map[string]any) string {
	params, ok := msgMap["params"].(map[string]any)
	if !ok {
		return ""
	}

	prompt, ok := params["prompt"].([]any)
	if !ok || len(prompt) == 0 {
		return ""
	}

	var result strings.Builder
	for _, p := range prompt {
		block, ok := p.(map[string]any)
		if !ok {
			continue
		}
		text, _ := block["text"].(string)
		result.WriteString(text)
	}

	return result.String()
}

// anyToJSON converts a value to JSON string.
// If it's already a string, returns it directly.
// If it's an object/map, JSON-encodes it.
func anyToJSON(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	// Try to JSON-encode it
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}
