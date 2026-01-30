package llamington

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/aprilzxd/ollama-acp/internal/acp"
	"github.com/aprilzxd/ollama-acp/pkg/jsonrpc"
)

// ChatMessage represents a message in the chat.
type ChatMessage struct {
	Role      string // "user", "assistant", "system", "tool"
	Content   string
	Timestamp time.Time
	ToolCall  *ToolCallState
}

// ToolCallState tracks a tool call's status.
type ToolCallState struct {
	ID        string
	Title     string
	Kind      string
	Status    string
	RawInput  string
	RawOutput string
	Expanded  bool
}

// PermissionDialog state for the permission prompt.
type PermissionDialog struct {
	RequestID *jsonrpc.RequestID
	ToolCall  acp.ToolCallInfo
	Options   []acp.PermissionOption
	Selected  int
}

// Model is the main bubbletea model.
type Model struct {
	// Connection
	client    *Client
	handlers  *Handlers
	sessionID string
	connected bool
	cwd       string
	config    *Config

	// Channel for RPC messages
	teaChan chan tea.Msg

	// UI dimensions
	width  int
	height int

	// Chat state
	messages      []ChatMessage
	streamBuffer  *strings.Builder
	pendingPrompt bool
	toolCalls     map[string]*ToolCallState

	// Components
	viewport  viewport.Model
	textarea  textarea.Model
	spinner   spinner.Model
	styles    Styles

	// Permission dialog (nil if not showing)
	permDialog *PermissionDialog

	// Error state
	lastError string
}

// NewModel creates a new TUI model.
func NewModel(client *Client, handlers *Handlers, config *Config, teaChan chan tea.Msg, cwd string) Model {
	ta := textarea.New()
	ta.Placeholder = "Type a message..."
	ta.Focus()
	ta.CharLimit = 0
	ta.SetHeight(3)
	ta.ShowLineNumbers = false

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(lipgloss.Color("#00BFFF"))

	return Model{
		client:       client,
		handlers:     handlers,
		config:       config,
		teaChan:      teaChan,
		cwd:          cwd,
		messages:     []ChatMessage{},
		streamBuffer: &strings.Builder{},
		toolCalls:    make(map[string]*ToolCallState),
		textarea:     ta,
		spinner:      sp,
		styles:       DefaultStyles(),
	}
}

// Init initializes the model.
func (m Model) Init() tea.Cmd {
	return tea.Batch(
		textarea.Blink,
		m.spinner.Tick,
		m.listenForMessages(),
		m.initializeConnection(),
	)
}

func (m Model) listenForMessages() tea.Cmd {
	return func() tea.Msg {
		return <-m.teaChan
	}
}

func (m Model) initializeConnection() tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		if err := m.client.Initialize(ctx); err != nil {
			return ErrorMsg{Err: err}
		}

		sessionID, err := m.client.NewSession(ctx, m.cwd, m.config.MCPServers)
		if err != nil {
			return ErrorMsg{Err: err}
		}

		return ConnectedMsg{SessionID: sessionID}
	}
}

// Update handles messages.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.KeyMsg:
		// Handle permission dialog first
		if m.permDialog != nil {
			return m.updatePermissionDialog(msg)
		}

		switch msg.Type {
		case tea.KeyCtrlC:
			if m.pendingPrompt && m.sessionID != "" {
				m.client.Cancel(context.Background(), m.sessionID)
			}
			return m, tea.Quit
		case tea.KeyEnter:
			if !msg.Alt && !m.pendingPrompt {
				return m.sendPrompt()
			}
		case tea.KeyTab:
			// Toggle expansion of last tool call
			m.toggleLastToolExpansion()
			m.viewport.SetContent(m.renderChat())
		}

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.viewport = viewport.New(msg.Width, msg.Height-6)
		m.viewport.SetContent(m.renderChat())
		m.textarea.SetWidth(msg.Width - 2)

	case ConnectedMsg:
		m.connected = true
		m.sessionID = msg.SessionID
		m.messages = append(m.messages, ChatMessage{
			Role:      "system",
			Content:   fmt.Sprintf("Connected. Working in %s", m.cwd),
			Timestamp: time.Now(),
		})
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()

	case DisconnectedMsg:
		m.connected = false
		m.lastError = msg.Err.Error()
		return m, tea.Quit

	case SessionUpdateMsg:
		m.handleSessionUpdate(msg.Update)
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()

	case PromptDoneMsg:
		m.pendingPrompt = false
		// Flush any remaining stream buffer
		if m.streamBuffer.Len() > 0 {
			m.messages = append(m.messages, ChatMessage{
				Role:      "assistant",
				Content:   m.streamBuffer.String(),
				Timestamp: time.Now(),
			})
			m.streamBuffer.Reset()
		}
		m.viewport.SetContent(m.renderChat())
		m.viewport.GotoBottom()

	case PermissionRequestMsg:
		m.permDialog = &PermissionDialog{
			RequestID: msg.RequestID,
			ToolCall:  msg.Request.ToolCall,
			Options:   msg.Request.Options,
			Selected:  0,
		}

	case ErrorMsg:
		m.lastError = msg.Err.Error()
		m.messages = append(m.messages, ChatMessage{
			Role:      "system",
			Content:   "Error: " + msg.Err.Error(),
			Timestamp: time.Now(),
		})
		m.viewport.SetContent(m.renderChat())

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		cmds = append(cmds, cmd)
	}

	// Update textarea
	if m.permDialog == nil {
		var cmd tea.Cmd
		m.textarea, cmd = m.textarea.Update(msg)
		cmds = append(cmds, cmd)
	}

	// Update viewport
	var cmd tea.Cmd
	m.viewport, cmd = m.viewport.Update(msg)
	cmds = append(cmds, cmd)

	// Keep listening for messages
	cmds = append(cmds, m.listenForMessages())

	return m, tea.Batch(cmds...)
}

func (m Model) sendPrompt() (tea.Model, tea.Cmd) {
	text := strings.TrimSpace(m.textarea.Value())
	if text == "" {
		return m, nil
	}

	m.textarea.Reset()
	m.pendingPrompt = true
	m.messages = append(m.messages, ChatMessage{
		Role:      "user",
		Content:   text,
		Timestamp: time.Now(),
	})
	m.viewport.SetContent(m.renderChat())
	m.viewport.GotoBottom()

	return m, func() tea.Msg {
		if err := m.client.Prompt(context.Background(), m.sessionID, text); err != nil {
			return ErrorMsg{Err: err}
		}
		return nil
	}
}

// toggleLastToolExpansion toggles the expanded state of the most recent tool call.
func (m *Model) toggleLastToolExpansion() {
	// Find the last tool message
	for i := len(m.messages) - 1; i >= 0; i-- {
		if m.messages[i].Role == "tool" && m.messages[i].ToolCall != nil {
			m.messages[i].ToolCall.Expanded = !m.messages[i].ToolCall.Expanded
			return
		}
	}
}

func (m Model) updatePermissionDialog(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyUp:
		if m.permDialog.Selected > 0 {
			m.permDialog.Selected--
		}
	case tea.KeyDown:
		if m.permDialog.Selected < len(m.permDialog.Options)-1 {
			m.permDialog.Selected++
		}
	case tea.KeyEnter:
		selected := m.permDialog.Options[m.permDialog.Selected]
		resp := &acp.RequestPermissionResponse{
			Outcome: acp.PermissionOutcome{
				Type:     "selected",
				OptionID: selected.ID,
			},
		}
		m.client.RespondToRequest(m.permDialog.RequestID, resp)
		m.permDialog = nil
	case tea.KeyEsc:
		resp := &acp.RequestPermissionResponse{
			Outcome: acp.PermissionOutcome{
				Type: "cancelled",
			},
		}
		m.client.RespondToRequest(m.permDialog.RequestID, resp)
		m.permDialog = nil
	}
	return m, m.listenForMessages()
}

func (m *Model) handleSessionUpdate(update acp.SessionUpdate) {
	switch update.SessionUpdate {
	case acp.UpdateTypeToolCall, acp.UpdateTypeToolCallUpdate:
		// Preserve existing expanded state if updating
		var expanded bool
		if existing, ok := m.toolCalls[update.ToolCallID]; ok {
			expanded = existing.Expanded
		}

		tc := &ToolCallState{
			ID:       update.ToolCallID,
			Title:    update.Title,
			Kind:     string(update.Kind),
			Status:   string(update.Status),
			Expanded: expanded,
		}
		if update.RawInput != nil {
			tc.RawInput = string(update.RawInput)
		}
		if update.RawOutput != nil {
			tc.RawOutput = string(update.RawOutput)
		}

		// Auto-expand failed tools
		if update.Status == acp.ToolStatusFailed {
			tc.Expanded = true
		}

		m.toolCalls[update.ToolCallID] = tc

		// Add tool message if completed or failed
		if update.Status == acp.ToolStatusCompleted || update.Status == acp.ToolStatusFailed {
			m.messages = append(m.messages, ChatMessage{
				Role:      "tool",
				Timestamp: time.Now(),
				ToolCall:  tc,
			})
		}

	case acp.UpdateTypeAgentMessageChunk:
		// Extract text from content
		if cb, ok := update.Content.(map[string]any); ok {
			if text, ok := cb["text"].(string); ok {
				m.streamBuffer.WriteString(text)
			}
		}
	}
}

// View renders the UI.
func (m Model) View() string {
	if m.width == 0 {
		return "Initializing..."
	}

	var b strings.Builder

	// Main chat area
	b.WriteString(m.viewport.View())
	b.WriteString("\n")

	// Status line
	status := m.renderStatus()
	b.WriteString(status)
	b.WriteString("\n")

	// Input area
	b.WriteString(m.textarea.View())

	// Permission dialog overlay
	if m.permDialog != nil {
		dialog := m.renderPermissionDialog()
		// Center the dialog
		lines := strings.Split(dialog, "\n")
		startY := (m.height - len(lines)) / 2
		startX := (m.width - lipgloss.Width(lines[0])) / 2
		if startX < 0 {
			startX = 0
		}

		output := b.String()
		outputLines := strings.Split(output, "\n")

		for i, line := range lines {
			y := startY + i
			if y >= 0 && y < len(outputLines) {
				// Overlay the dialog line
				padding := strings.Repeat(" ", startX)
				outputLines[y] = padding + line
			}
		}
		return strings.Join(outputLines, "\n")
	}

	return b.String()
}

func (m Model) renderChat() string {
	var b strings.Builder

	for _, msg := range m.messages {
		switch msg.Role {
		case "user":
			b.WriteString(m.styles.UserLabel.Render("You: "))
			b.WriteString(m.styles.UserMessage.Render(msg.Content))
		case "assistant":
			b.WriteString(m.styles.AssistantLabel.Render("Assistant: "))
			b.WriteString(m.styles.AssistantMsg.Render(msg.Content))
		case "system":
			b.WriteString(m.styles.SystemMessage.Render(msg.Content))
		case "tool":
			if msg.ToolCall != nil {
				b.WriteString(m.renderToolCall(msg.ToolCall))
			}
		}
		b.WriteString("\n\n")
	}

	// Show streaming content
	if m.streamBuffer.Len() > 0 {
		b.WriteString(m.styles.AssistantLabel.Render("Assistant: "))
		b.WriteString(m.styles.AssistantMsg.Render(m.streamBuffer.String()))
		b.WriteString("\n")
	}

	return b.String()
}

func (m Model) renderToolCall(tc *ToolCallState) string {
	var icon string
	var style lipgloss.Style

	switch tc.Status {
	case "pending":
		icon = "..."
		style = m.styles.ToolPending
	case "in_progress":
		icon = ">>>"
		style = m.styles.ToolRunning
	case "completed":
		icon = "[+]"
		style = m.styles.ToolCompleted
	case "failed":
		icon = "[!]"
		style = m.styles.ToolFailed
	default:
		icon = "[-]"
		style = m.styles.ToolPending
	}

	shortName := shortenToolName(tc.Title)
	summary := getToolSummary(tc)

	// Header line
	header := fmt.Sprintf("%s %s", icon, shortName)
	if summary != "" {
		header += " " + style.Faint(true).Render(summary)
	}

	var b strings.Builder
	b.WriteString(style.Render(header))

	// Expanded content
	if tc.Expanded && (tc.Status == "completed" || tc.Status == "failed") {
		b.WriteString("\n")
		b.WriteString(m.renderToolDetails(tc))
	}

	return b.String()
}

// shortenToolName converts full tool names to short display names.
func shortenToolName(title string) string {
	// Common patterns: "acp-tools__bash" -> "Bash"
	name := strings.ToLower(title)

	switch {
	case strings.Contains(name, "bash"):
		return "Bash"
	case strings.Contains(name, "edit"):
		return "Edit"
	case strings.Contains(name, "write"):
		return "Write"
	case strings.Contains(name, "read"):
		return "Read"
	case strings.Contains(name, "glob"):
		return "Glob"
	case strings.Contains(name, "grep"):
		return "Grep"
	case strings.Contains(name, "fs_read"):
		return "Read"
	case strings.Contains(name, "fs_write"):
		return "Write"
	default:
		// Try to extract last part after __ or /
		if idx := strings.LastIndex(title, "__"); idx >= 0 {
			return strings.Title(title[idx+2:])
		}
		if idx := strings.LastIndex(title, "/"); idx >= 0 {
			return strings.Title(title[idx+1:])
		}
		return title
	}
}

// getToolSummary returns a brief description based on tool type and input.
func getToolSummary(tc *ToolCallState) string {
	name := strings.ToLower(tc.Title)
	input := tc.RawInput

	switch {
	case strings.Contains(name, "bash"):
		// Extract command from input JSON
		if cmd := extractJSONField(input, "command"); cmd != "" {
			if len(cmd) > 60 {
				cmd = cmd[:57] + "..."
			}
			return cmd
		}
	case strings.Contains(name, "edit"):
		if path := extractJSONField(input, "file_path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "write"):
		if path := extractJSONField(input, "file_path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "read"):
		if path := extractJSONField(input, "file_path"); path != "" {
			return shortPath(path)
		}
		if path := extractJSONField(input, "path"); path != "" {
			return shortPath(path)
		}
	case strings.Contains(name, "glob"):
		if pattern := extractJSONField(input, "pattern"); pattern != "" {
			return pattern
		}
	case strings.Contains(name, "grep"):
		if pattern := extractJSONField(input, "pattern"); pattern != "" {
			if len(pattern) > 40 {
				pattern = pattern[:37] + "..."
			}
			return pattern
		}
	}
	return ""
}

// extractJSONField extracts a string field from JSON input.
func extractJSONField(jsonStr, field string) string {
	// Simple extraction without full JSON parsing
	search := fmt.Sprintf(`"%s":"`, field)
	idx := strings.Index(jsonStr, search)
	if idx < 0 {
		search = fmt.Sprintf(`"%s": "`, field)
		idx = strings.Index(jsonStr, search)
	}
	if idx < 0 {
		return ""
	}

	start := idx + len(search)
	end := strings.Index(jsonStr[start:], `"`)
	if end < 0 {
		return ""
	}

	value := jsonStr[start : start+end]
	// Unescape basic escapes
	value = strings.ReplaceAll(value, `\"`, `"`)
	value = strings.ReplaceAll(value, `\\`, `\`)
	value = strings.ReplaceAll(value, `\n`, "\n")
	return value
}

// shortPath returns a shortened file path.
func shortPath(path string) string {
	// Show just filename or last 2 components
	parts := strings.Split(path, "/")
	if len(parts) <= 2 {
		return path
	}
	return ".../" + strings.Join(parts[len(parts)-2:], "/")
}

// renderToolDetails renders expanded tool output.
func (m Model) renderToolDetails(tc *ToolCallState) string {
	name := strings.ToLower(tc.Title)
	indent := "    "

	var b strings.Builder
	detailStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#888888"))

	switch {
	case strings.Contains(name, "bash"):
		// Show command output
		if tc.RawOutput != "" {
			output := extractJSONField(tc.RawOutput, "output")
			if output == "" {
				output = tc.RawOutput
			}
			lines := strings.Split(output, "\n")
			maxLines := 10
			if len(lines) > maxLines {
				lines = append(lines[:maxLines], fmt.Sprintf("... (%d more lines)", len(lines)-maxLines))
			}
			for _, line := range lines {
				b.WriteString(indent)
				b.WriteString(detailStyle.Render(line))
				b.WriteString("\n")
			}
		}

	case strings.Contains(name, "edit"):
		// Show diff-like output
		oldStr := extractJSONField(tc.RawInput, "old_string")
		newStr := extractJSONField(tc.RawInput, "new_string")
		if oldStr != "" || newStr != "" {
			b.WriteString(indent)
			b.WriteString(m.styles.ToolFailed.Render("- " + truncateLines(oldStr, 3)))
			b.WriteString("\n")
			b.WriteString(indent)
			b.WriteString(m.styles.ToolCompleted.Render("+ " + truncateLines(newStr, 3)))
			b.WriteString("\n")
		}

	case strings.Contains(name, "read"):
		// Show file preview
		if tc.RawOutput != "" {
			content := extractJSONField(tc.RawOutput, "content")
			if content == "" {
				content = tc.RawOutput
			}
			lines := strings.Split(content, "\n")
			maxLines := 5
			if len(lines) > maxLines {
				lines = append(lines[:maxLines], fmt.Sprintf("... (%d more lines)", len(lines)-maxLines))
			}
			for _, line := range lines {
				b.WriteString(indent)
				b.WriteString(detailStyle.Render(line))
				b.WriteString("\n")
			}
		}

	case strings.Contains(name, "glob"), strings.Contains(name, "grep"):
		// Show matched files
		if tc.RawOutput != "" {
			lines := strings.Split(tc.RawOutput, "\n")
			maxLines := 8
			if len(lines) > maxLines {
				lines = append(lines[:maxLines], fmt.Sprintf("... (%d more)", len(lines)-maxLines))
			}
			for _, line := range lines {
				if line != "" {
					b.WriteString(indent)
					b.WriteString(detailStyle.Render(shortPath(line)))
					b.WriteString("\n")
				}
			}
		}

	default:
		// Generic output
		if tc.RawOutput != "" && len(tc.RawOutput) < 500 {
			b.WriteString(indent)
			b.WriteString(detailStyle.Render(truncateLines(tc.RawOutput, 5)))
			b.WriteString("\n")
		}
	}

	return b.String()
}

// truncateLines limits text to n lines.
func truncateLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return s
	}
	return strings.Join(lines[:n], "\n") + fmt.Sprintf("\n... (%d more lines)", len(lines)-n)
}

func (m Model) renderStatus() string {
	var parts []string

	if m.connected {
		parts = append(parts, "Connected")
	} else {
		parts = append(parts, "Disconnected")
	}

	if m.pendingPrompt {
		parts = append(parts, m.spinner.View()+" Thinking...")
	}

	if m.lastError != "" {
		parts = append(parts, m.styles.ErrorStyle.Render("Error: "+m.lastError))
	}

	return m.styles.StatusBar.Width(m.width).Render(strings.Join(parts, " | "))
}

func (m Model) renderPermissionDialog() string {
	var b strings.Builder

	b.WriteString(m.styles.DialogTitle.Render(" Permission Required "))
	b.WriteString("\n\n")

	b.WriteString(fmt.Sprintf("Tool: %s\n", m.permDialog.ToolCall.Name))
	if m.permDialog.ToolCall.RawInput != "" {
		// Truncate long input
		input := m.permDialog.ToolCall.RawInput
		if len(input) > 100 {
			input = input[:100] + "..."
		}
		b.WriteString(fmt.Sprintf("Input: %s\n", input))
	}
	b.WriteString("\n")

	for i, opt := range m.permDialog.Options {
		cursor := "  "
		style := m.styles.OptionItem
		if i == m.permDialog.Selected {
			cursor = "> "
			style = m.styles.SelectedOpt
		}
		b.WriteString(style.Render(fmt.Sprintf("%s%s", cursor, opt.Label)))
		b.WriteString("\n")
	}

	b.WriteString("\n[Up/Down] Select  [Enter] Confirm  [Esc] Cancel")

	return m.styles.DialogBox.Render(b.String())
}
