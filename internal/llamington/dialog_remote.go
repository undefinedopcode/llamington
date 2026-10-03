package llamington

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/undefinedopcode/ollama-acp/internal/remote"
)

// RemoteDialog is the /remote screen: whether the hub is listening, how many
// phones are attached, and the pairing QR code.
type RemoteDialog struct {
	// Note is a one-line result of the last action (started, stopped, rotated,
	// or why a start failed).
	Note string
}

// showRemoteDialog opens the dialog, creating nothing: the hub exists from
// startup whether or not it is listening.
func (m *Model) showRemoteDialog() {
	m.remoteDialog = &RemoteDialog{}
}

func (d *RemoteDialog) Update(m Model, msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.remoteDialog = nil
		return m, m.listenForMessages()
	case tea.KeyRunes:
		switch string(msg.Runes) {
		case "o":
			if m.remote == nil {
				d.Note = "Remote is not available in this build."
				break
			}
			if m.remote.Running() {
				m.remote.Stop()
				d.Note = "Stopped. Phones were disconnected."
			} else if addr, err := m.remote.Start(); err != nil {
				d.Note = "Could not start: " + err.Error()
			} else {
				d.Note = "Listening at " + addr + "."
			}
		case "r":
			if m.remote == nil {
				break
			}
			if err := m.remote.Rotate(); err != nil {
				d.Note = "Could not rotate: " + err.Error()
			} else {
				d.Note = "Token rotated. Pair your phone again with the new code."
			}
		case "c":
			if m.remote == nil {
				break
			}
			return m, tea.Batch(copyToClipboard(m.remote.PairURL(), "pairing link"), m.listenForMessages())
		case "p":
			if m.remote == nil {
				break
			}
			n, err := m.remote.TestPush()
			switch {
			case err != nil && n == 0:
				d.Note = "Test push failed: " + err.Error()
			case n == 1:
				d.Note = "Test push sent to 1 phone."
			default:
				d.Note = fmt.Sprintf("Test push sent to %d phones.", n)
			}
		}
	}
	return m, m.listenForMessages()
}

func (d *RemoteDialog) Render(m Model) string {
	var b strings.Builder
	b.WriteString(m.styles.DialogTitle.Render(" Remote "))
	b.WriteString("\n\n")

	if m.remote == nil {
		b.WriteString("  Remote is not available in this build.\n")
		b.WriteString("\n" + m.styles.ToolSummary.Render("[Esc] Close"))
		return m.styles.DialogBox.Render(b.String())
	}

	hub := m.remote
	cfg := hub.Config()
	switch hub.Role() {
	case remote.RoleFollower:
		b.WriteString("  " + m.styles.StatusLabel.Render("Following") + "  another terminal leads on " + hub.Addr() + "\n")
		b.WriteString("  " + m.styles.ToolSummary.Render("This session appears in the phone's list alongside the leader's.") + "\n")
		b.WriteString("  " + m.styles.ToolSummary.Render("If the leader closes, this terminal takes over the port by itself.") + "\n")
	case remote.RoleLeader:
		b.WriteString("  " + m.styles.StatusLabel.Render("Leading") + "  " + hub.Addr() + "\n")
		if n := len(hub.Sessions()); n > 1 {
			b.WriteString(fmt.Sprintf("  Serving %d sessions on this machine:", n))
			for _, s := range hub.Sessions() {
				b.WriteString(" " + s.Name)
			}
			b.WriteString("\n")
		}
		if cfg.PublicURL != "" {
			b.WriteString("  " + m.styles.ToolSummary.Render("Phones open ") + cfg.Origin() + "\n")
		} else {
			b.WriteString("  " + m.styles.ToolSummary.Render("Phones open ") + cfg.Origin() + "\n")
			b.WriteString("  " + m.styles.ToolSummary.Render("Set remote.publicUrl when tailscale serve fronts this port.") + "\n")
		}
	default:
		b.WriteString("  " + m.styles.ErrorStyle.Render("Off") + "  press o to join on " + cfg.ListenAddr() + "\n")
	}
	switch n := hub.Clients(); n {
	case 0:
		b.WriteString("  No phone connected.\n")
	case 1:
		b.WriteString("  1 phone connected.\n")
	default:
		b.WriteString(fmt.Sprintf("  %d phones connected.\n", n))
	}
	switch n := hub.PushSubscriptions(); n {
	case -1:
		b.WriteString("  " + m.styles.ToolSummary.Render("Notifications are managed by the leader's terminal.") + "\n")
	case 0:
		b.WriteString("  " + m.styles.ToolSummary.Render("Notifications: no phone has turned them on yet (the bell in the app).") + "\n")
	case 1:
		b.WriteString("  Notifications on for 1 phone.\n")
	default:
		b.WriteString(fmt.Sprintf("  Notifications on for %d phones.\n", n))
	}
	b.WriteString("\n")

	// The QR code: always black on white so any scanner reads it, whatever
	// the terminal theme. Each row is painted as one run.
	url := hub.PairURL()
	rows, err := remote.QRRows(url)
	if err != nil {
		b.WriteString("  (QR unavailable: " + err.Error() + ")\n")
	} else {
		for _, r := range rows {
			b.WriteString("  " + m.styles.QRCode.Render(r) + "\n")
		}
	}
	b.WriteString("\n")
	b.WriteString("  Scan with the phone's camera, or press c to copy the link.\n")
	b.WriteString("  " + m.styles.ToolSummary.Render("The link carries the pairing token: share it with no one.") + "\n")
	if d.Note != "" {
		b.WriteString("\n  " + m.styles.StatusInfo.Render(d.Note) + "\n")
	}

	onOff := "Start"
	if hub.Running() {
		onOff = "Stop"
	}
	b.WriteString("\n" + m.styles.ToolSummary.Render(fmt.Sprintf("[o] %s  [r] New token  [c] Copy link  [p] Test push  [Esc] Close", onOff)))
	return m.styles.DialogBox.Render(b.String())
}
