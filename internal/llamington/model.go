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
		tc := &ToolCallState{
			ID:     update.ToolCallID,
			Title:  update.Title,
			Kind:   string(update.Kind),
			Status: string(update.Status),
		}
		if update.RawInput != nil {
			tc.RawInput = string(update.RawInput)
		}
		if update.RawOutput != nil {
			tc.RawOutput = string(update.RawOutput)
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
		icon = "[?]"
		style = m.styles.ToolPending
	case "in_progress":
		icon = "[*]"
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

	return style.Render(fmt.Sprintf("%s %s", icon, tc.Title))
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
