package llamington

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/clientops"
)

// Reproduce the system-prompt editor layout at a typical terminal size and
// report which rows the dialog box occupies vs. which rows the View() actually
// emits, so we can see the bottom of the dialog falling off-screen.
func TestPromptDialogFitsOnScreen(t *testing.T) {
	const w, h = 80, 24

	ta := textarea.New()
	ta.Placeholder = "Type a message..."
	ta.Focus()
	ta.SetHeight(3)
	ta.ShowLineNumbers = false
	ta.SetWidth(w - 2)

	m := Model{
		config:       &Config{},
		handlers:     clientops.New(),
		streamBuffer: &strings.Builder{},
		toolCalls:    make(map[string]*ToolCallState),
		textarea:     ta,
		width:        w,
		height:       h,
		connected:    true,
		cwd:          "/tmp/project",
		gitBranch:    "main",
		commands:     []acp.SlashCommand{{Name: "theme", Description: "change theme"}},
	}
	m.applyTheme("dark")
	m.viewport = viewport.New(w, h-6)
	m.viewport.SetContent(m.renderChat())
	m.viewport.GotoBottom()

	editor := textarea.New()
	editor.SetValue("You are a helpful assistant.")
	editor.Focus()
	editor.CharLimit = 0
	editor.SetWidth(m.width - 10)
	editor.SetHeight(m.height - 16)
	editor.ShowLineNumbers = false
	m.promptDialog = &PromptDialog{Editor: editor}

	view := m.View()
	rows := strings.Split(view, "\n")
	frameH := len(rows)

	dialog := m.promptDialog.Render(m)
	dialogLines := strings.Split(dialog, "\n")

	editorView := m.promptDialog.Editor.View()
	editorLines := strings.Split(editorView, "\n")
	t.Logf("editor.Height() = %d, editor View lines = %d", m.promptDialog.Editor.Height(), len(editorLines))

	// overlayDialog centers within len(outputLines), the actual frame height.
	startY := (frameH - len(dialogLines)) / 2
	if startY < 0 {
		startY = 0
	}
	endY := startY + len(dialogLines)

	t.Logf("frame lines = %d (height=%d)", frameH, h)
	t.Logf("dialog lines = %d", len(dialogLines))
	t.Logf("overlay startY = %d, endY = %d", startY, endY)
	t.Logf("viewport rows = %d", h-6)
	t.Logf("editor height set = %d", h-16)

	if frameH < endY {
		t.Errorf("frame has %d rows but dialog bottom needs row %d: bottom %d rows fall off-screen",
			frameH, endY-1, endY-frameH)
	}

	// The dialog should sit comfortably inside the frame with margin top and
	// bottom, not fill it edge to edge.
	if startY < 1 {
		t.Errorf("dialog starts at row %d; expected at least 1 row of margin above", startY)
	}
	if endY > frameH-1 {
		t.Errorf("dialog ends at row %d; expected at least 1 row of margin below (frame %d)", endY-1, frameH)
	}

	hintsVisible := false
	for _, r := range rows {
		if strings.Contains(stripANSISafe(r), "[Ctrl+S] Save") {
			hintsVisible = true
			break
		}
	}
	if !hintsVisible {
		t.Errorf("[Ctrl+S] Save hint line not visible in frame")
	}
}

func stripANSISafe(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && !((s[j] >= 'A' && s[j] <= 'Z') || (s[j] >= 'a' && s[j] <= 'z')) {
				j++
			}
			i = j
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
