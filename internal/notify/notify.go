// Package notify sends desktop notifications to the OS.
//
// It wraps the gen2brain/beeep cross-platform library (notify-send/D-Bus on
// Linux, terminal-notifier/osascript on macOS, WinRT on Windows) behind a
// small typed API so the rest of the codebase never names a notification
// backend directly. A Notifier is safe for concurrent use; Notify dispatches
// the underlying call on a goroutine so it never blocks the agent loop, even
// when a notification daemon is slow or absent.
//
// Notification delivery is best-effort: failures are logged at debug level
// and otherwise swallowed. The agent loop must never stall because the user's
// desktop is headless, missing notify-send, or otherwise unable to surface a
// toast. For that reason New also honours the platform — a nil Notifier is
// returned when notifications are disabled, and callers may treat a nil
// receiver as a no-op (every method is nil-safe).
package notify

import (
	_ "embed"
	"log/slog"
	"sync"

	"github.com/gen2brain/beeep"
)

// iconPNG is the Llamington logo rasterized to a 128×128 PNG and embedded at
// build time. beeep accepts PNG bytes as the notification icon on every
// platform (D-Bus/notify-send on Linux, terminal-notifier/osascript on macOS,
// WinRT on Windows), so a single embedded asset surfaces the brand mark in
// every toast. The SVG source lives at
// internal/webui/frontend/src/assets/lamington.svg; regenerate the PNG with:
//
//	rsvg-convert -w 128 -h 128 .../lamington.svg -o internal/notify/lamington.png
//
//go:embed lamington.png
var iconPNG []byte

// Event identifies a notification trigger. Each maps to a config toggle and a
// default title/body so callers only supply the detail that varies.
type Event string

const (
	// EventTurnEnd fires when an agent turn finishes — success, refusal, or
	// error. It does not fire on user cancellation, which is an expected
	// outcome rather than a "the agent needs you" signal.
	EventTurnEnd Event = "turn_end"
	// EventAskQuestion fires when the ask_user_question tool is invoked,
	// i.e. the agent needs structured input before it can continue.
	EventAskQuestion Event = "ask_question"
	// EventPermissionRequest fires when the agent is waiting on a permission
	// decision (bash command, file edit, etc.) that interactive auto-approval
	// could not resolve.
	EventPermissionRequest Event = "permission_request"
)

// appTitle is the application name shown by desktop notification daemons.
const appTitle = "Llamington"

// defaultMessages holds the title/body template for each event. The body may
// contain the literal "%s", which Notify replaces with the per-call detail.
var defaultMessages = map[Event]struct {
	Title string
	Body  string
}{
	EventTurnEnd: {
		Title: "Turn complete",
		Body:  "%s",
	},
	EventAskQuestion: {
		Title: "Question for you",
		Body:  "The agent is waiting for your answer",
	},
	EventPermissionRequest: {
		Title: "Permission requested",
		Body:  "The agent needs your approval to proceed",
	},
}

// Notifier sends desktop notifications. A nil *Notifier is valid and every
// method is a no-op, so callers can hold a `*Notifier` without nil-checking at
// every call site.
type Notifier struct {
	// enabled per-event gates. A false entry suppresses that event entirely.
	enabled map[Event]bool

	// once guards the first-failure log so a missing daemon only warns once
	// per process instead of once per notification.
	once sync.Once
}

// Config controls which events fire notifications. It is the in-memory mirror
// of config.NotificationsConfig.
type Config struct {
	Enabled           bool
	TurnEnd           bool
	AskQuestion       bool
	PermissionRequest bool
}

// New returns a Notifier configured by cfg, or nil if notifications are
// globally disabled. The returned notifier is safe for concurrent use.
func New(cfg Config) *Notifier {
	if !cfg.Enabled {
		return nil
	}
	// Set the beeep application name once at construction. beeep.AppName is a
	// package global read by every Notify call, so assigning it here (rather
	// than per-call under a mutex) keeps concurrent Notify calls race-free.
	beeep.AppName = appTitle
	return &Notifier{
		enabled: map[Event]bool{
			EventTurnEnd:           cfg.TurnEnd,
			EventAskQuestion:       cfg.AskQuestion,
			EventPermissionRequest: cfg.PermissionRequest,
		},
	}
}

// Notify sends a desktop notification for ev. detail is spliced into the
// event's default body where "%s" appears (a body without "%s" ignores it).
// The call returns immediately; the notification is dispatched on a goroutine
// so a missing/slow notification daemon can never block the agent loop.
//
// Notify is safe to call on a nil *Notifier (no-op) and is safe for concurrent
// use by multiple goroutines.
func (n *Notifier) Notify(ev Event, detail string) {
	if n == nil {
		return
	}
	if !n.enabled[ev] {
		return
	}

	msg, ok := defaultMessages[ev]
	if !ok {
		return
	}
	body := msg.Body
	if detail != "" {
		body = spliceDetail(body, detail)
	}
	title := msg.Title

	// beeep.Notify can block for a noticeable time on a missing daemon (it
	// tries D-Bus, then notify-send, then kdialog, each with its own
	// spawn/timeout). Fire it on a goroutine so the caller — usually the
	// agent loop — never waits on the user's notification service.
	go func() {
		if err := beeep.Notify(title, body, iconPNG); err != nil {
			// Desktop notifications are best-effort. A headless box or a
			// missing notify-send makes every dispatch fail, so log at debug
			// and only the first time to avoid flooding the logs.
			n.once.Do(func() {
				slog.Debug("desktop notification failed (further failures suppressed)",
					"event", string(ev), "error", err)
			})
		}
	}()
}

// spliceDetail replaces the first "%s" in body with detail. If body has no
// "%s", the detail is appended after a separator so the message is still
// informative.
func spliceDetail(body, detail string) string {
	for i := 0; i+len("%s") <= len(body); i++ {
		if body[i] == '%' && body[i+1] == 's' {
			return body[:i] + detail + body[i+2:]
		}
	}
	if body == "" {
		return detail
	}
	return body + ": " + detail
}