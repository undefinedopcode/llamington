package remote

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
)

// Web Push for the three moments the phone should buzz: the agent needs
// permission, the agent has a question, a turn finished. The leader sends
// the notifications itself, signed with VAPID keys generated at first
// pairing, for every session on the machine; the only third party is the
// push service the phone's browser vendor runs.
//
// Pushes are sent whether or not a phone is connected: the socket can be
// alive with the screen off. The service worker on the phone suppresses the
// notification when the app is visible, since the sheet is already showing.

// PushPolicy says which events push. It mirrors the desktop notifier's
// switches so one setting covers both.
type PushPolicy struct {
	TurnEnd           bool
	AskQuestion       bool
	PermissionRequest bool
}

// VAPIDKeys sign push requests. Generated once and kept in the secrets file.
type VAPIDKeys struct {
	Public  string `json:"public"`
	Private string `json:"private"`
}

// PushSubscription is one phone's push endpoint, as the browser handed it
// over, plus when it was added.
type PushSubscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		Auth   string `json:"auth"`
		P256dh string `json:"p256dh"`
	} `json:"keys"`
	Client  string    `json:"client,omitempty"`
	AddedAt time.Time `json:"addedAt,omitempty"`
}

// pushPayload is what the service worker receives. Session names the
// project so the notification can say which terminal is asking, and the URL
// opens the app on that session.
type pushPayload struct {
	Title   string `json:"title"`
	Body    string `json:"body"`
	URL     string `json:"url"`
	Tag     string `json:"tag"`
	Session string `json:"session,omitempty"`
}

const (
	pushTTL = 10 * 60 // seconds the push service keeps an undelivered message
	// vapidSubject is the contact the push service may use about this sender.
	vapidSubject = "https://github.com/undefinedopcode/ollama-acp"
)

func (l *leader) setPushPolicy(p PushPolicy) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pushPolicy = p
}

func (l *leader) pushSubscriptions() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.secrets.PushSubscriptions)
}

func (l *leader) vapidPublicKey() string {
	if l.secrets.VAPID == nil {
		return ""
	}
	return l.secrets.VAPID.Public
}

// addPushSubscription stores a phone's subscription, replacing one with the
// same endpoint, and saves the secrets file.
func (l *leader) addPushSubscription(sub PushSubscription) error {
	if sub.Endpoint == "" || sub.Keys.Auth == "" || sub.Keys.P256dh == "" {
		return fmt.Errorf("incomplete subscription")
	}
	sub.AddedAt = time.Now()
	l.mu.Lock()
	kept := l.secrets.PushSubscriptions[:0:0]
	for _, s := range l.secrets.PushSubscriptions {
		if s.Endpoint != sub.Endpoint {
			kept = append(kept, s)
		}
	}
	l.secrets.PushSubscriptions = append(kept, sub)
	err := l.secrets.Save(l.secretsPath)
	l.mu.Unlock()
	return err
}

// removePushSubscription forgets an endpoint: the phone unsubscribed, or the
// push service said it is gone.
func (l *leader) removePushSubscription(endpoint string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.secrets.PushSubscriptions[:0:0]
	for _, s := range l.secrets.PushSubscriptions {
		if s.Endpoint != endpoint {
			kept = append(kept, s)
		}
	}
	if len(kept) == len(l.secrets.PushSubscriptions) {
		return
	}
	l.secrets.PushSubscriptions = kept
	_ = l.secrets.Save(l.secretsPath)
}

// push sends one notification to every subscribed phone, in the background.
func (l *leader) push(p pushPayload) {
	l.mu.Lock()
	subs := append([]PushSubscription(nil), l.secrets.PushSubscriptions...)
	keys := l.secrets.VAPID
	client := l.pushClient
	l.mu.Unlock()
	if keys == nil || len(subs) == 0 {
		return
	}
	body, err := json.Marshal(p)
	if err != nil {
		return
	}
	go func() {
		for _, s := range subs {
			_ = l.pushOne(s, body, keys, client)
		}
	}()
}

// pushAll sends p to every subscription synchronously and reports how many
// deliveries the push services accepted. Used by the test push.
func (l *leader) pushAll(p pushPayload) (int, error) {
	l.mu.Lock()
	subs := append([]PushSubscription(nil), l.secrets.PushSubscriptions...)
	keys := l.secrets.VAPID
	client := l.pushClient
	l.mu.Unlock()
	if keys == nil {
		return 0, fmt.Errorf("no VAPID keys")
	}
	if len(subs) == 0 {
		return 0, fmt.Errorf("no phone has turned notifications on")
	}
	body, err := json.Marshal(p)
	if err != nil {
		return 0, err
	}
	ok := 0
	var last error
	for _, s := range subs {
		if err := l.pushOne(s, body, keys, client); err != nil {
			last = err
		} else {
			ok++
		}
	}
	return ok, last
}

func (l *leader) pushOne(s PushSubscription, body []byte, keys *VAPIDKeys, client *http.Client) error {
	sub := &webpush.Subscription{Endpoint: s.Endpoint}
	sub.Keys.Auth = s.Keys.Auth
	sub.Keys.P256dh = s.Keys.P256dh
	opts := &webpush.Options{
		Subscriber:      vapidSubject,
		VAPIDPublicKey:  keys.Public,
		VAPIDPrivateKey: keys.Private,
		TTL:             pushTTL,
		Urgency:         webpush.UrgencyHigh,
	}
	if client != nil {
		// A typed nil would defeat the library's default; only set a real one.
		opts.HTTPClient = client
	}
	resp, err := webpush.SendNotification(body, sub, opts)
	if err != nil {
		l.log.Warn("remote: push failed", "endpoint", shortEndpoint(s.Endpoint), "error", err)
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		// The subscription is dead: the phone unsubscribed or the browser
		// rotated it. Forget it rather than fail every time.
		l.log.Info("remote: push subscription expired", "endpoint", shortEndpoint(s.Endpoint))
		l.removePushSubscription(s.Endpoint)
		return fmt.Errorf("subscription expired")
	case resp.StatusCode >= 300:
		l.log.Warn("remote: push rejected", "endpoint", shortEndpoint(s.Endpoint), "status", resp.StatusCode)
		return fmt.Errorf("push service answered %d", resp.StatusCode)
	}
	return nil
}

func shortEndpoint(e string) string {
	if i := strings.Index(e, "://"); i >= 0 {
		e = e[i+3:]
	}
	if len(e) > 40 {
		return e[:40] + "…"
	}
	return e
}

// ---- triggers ---------------------------------------------------------------

// pushForFrame looks at one sequenced frame as it passes through intake and
// buzzes when it is a permission request, a question, or the end of a turn.
// The session's name goes in the body so a phone with several terminals
// knows which one is asking.
func (l *leader) pushForFrame(state SessionState, data []byte) {
	l.mu.Lock()
	policy := l.pushPolicy
	l.mu.Unlock()
	if !policy.TurnEnd && !policy.AskQuestion && !policy.PermissionRequest {
		return
	}
	var f struct {
		Type       string  `json:"type"`
		State      string  `json:"state"`
		StopReason string  `json:"stopReason"`
		Elapsed    float64 `json:"elapsed"`
		Msg        struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		} `json:"msg"`
	}
	if json.Unmarshal(data, &f) != nil {
		return
	}
	url := "/remote#s=" + state.ID
	where := state.Name
	switch f.Type {
	case "acp":
		if len(f.Msg.ID) == 0 {
			return
		}
		switch f.Msg.Method {
		case "session/request_permission":
			if !policy.PermissionRequest {
				return
			}
			var p struct {
				ToolCall struct {
					Name  string `json:"name"`
					Title string `json:"title"`
				} `json:"toolCall"`
			}
			_ = json.Unmarshal(f.Msg.Params, &p)
			what := p.ToolCall.Title
			if what == "" {
				what = p.ToolCall.Name
			}
			l.push(pushPayload{Title: "Llamington needs permission", Body: joinWhere(where, what), URL: url, Tag: "llamington-request-" + state.ID, Session: state.ID})
		case "session/ask_user_question":
			if !policy.AskQuestion {
				return
			}
			var p struct {
				Questions []struct {
					Header   string `json:"header"`
					Question string `json:"question"`
				} `json:"questions"`
			}
			_ = json.Unmarshal(f.Msg.Params, &p)
			body := ""
			if len(p.Questions) > 0 {
				body = p.Questions[0].Question
				if p.Questions[0].Header != "" {
					body = p.Questions[0].Header + ": " + body
				}
			}
			l.push(pushPayload{Title: "Llamington has a question", Body: joinWhere(where, body), URL: url, Tag: "llamington-request-" + state.ID, Session: state.ID})
		}
	case "turn":
		// A cancellation is something the user did and is skipped, as the
		// desktop notifier skips it.
		if f.State != "ended" || !policy.TurnEnd || f.StopReason == "cancelled" {
			return
		}
		reason := f.StopReason
		if reason == "" {
			reason = "finished"
		}
		body := reason
		if f.Elapsed > 0 {
			body = fmt.Sprintf("%s after %s", reason, fmtDuration(time.Duration(f.Elapsed*float64(time.Second))))
		}
		l.push(pushPayload{Title: "Turn finished", Body: joinWhere(where, body), URL: url, Tag: "llamington-turn-" + state.ID, Session: state.ID})
	}
}

func joinWhere(where, what string) string {
	switch {
	case where == "":
		return what
	case what == "":
		return where
	}
	return where + " · " + what
}

func fmtDuration(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	m := int(d.Minutes())
	s := int(d.Seconds()) - m*60
	return fmt.Sprintf("%dm %02ds", m, s)
}

// testPush sends a test notification to every subscribed phone and reports
// how many the push services accepted.
func (l *leader) testPush() (int, error) {
	return l.pushAll(pushPayload{Title: "Llamington Remote", Body: "Notifications are working.", URL: "/remote", Tag: "llamington-test"})
}

// pushWorkflowChanges buzzes when a workflow instance of a session reaches
// a terminal status: it was running or paused in the previous state and is
// succeeded, failed or cancelled now. It follows the turn-end switch, since
// a finished workflow is the same kind of news as a finished turn.
func (l *leader) pushWorkflowChanges(prev, next SessionState) {
	l.mu.Lock()
	policy := l.pushPolicy
	l.mu.Unlock()
	if !policy.TurnEnd || len(next.Workflows) == 0 {
		return
	}
	was := map[string]string{}
	for _, w := range prev.Workflows {
		was[w.ID] = w.Status
	}
	for _, w := range next.Workflows {
		old, known := was[w.ID]
		live := old == "running" || old == "paused"
		done := w.Status == "succeeded" || w.Status == "failed" || w.Status == "cancelled"
		if !known || !live || !done {
			continue
		}
		l.push(pushPayload{
			Title:   "Workflow " + w.Status,
			Body:    joinWhere(next.Name, w.Definition),
			URL:     "/remote#s=" + next.ID,
			Tag:     "llamington-wf-" + w.ID,
			Session: next.ID,
		})
	}
}
