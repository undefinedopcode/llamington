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
// permission, the agent has a question, a turn finished. The hub sends the
// notifications itself, signed with VAPID keys generated at first pairing;
// the only third party is the push service the phone's browser vendor runs.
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

// pushPayload is what the service worker receives.
type pushPayload struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
	Tag   string `json:"tag"`
}

const (
	pushTagRequest = "llamington-request"
	pushTagTurn    = "llamington-turn"
	pushTagTest    = "llamington-test"
	pushTTL        = 10 * 60 // seconds the push service keeps an undelivered message
	// vapidSubject is the contact the push service may use about this sender.
	vapidSubject = "https://github.com/undefinedopcode/ollama-acp"
)

// SetPushPolicy sets which events push. Everything is off until it is set.
func (h *Hub) SetPushPolicy(p PushPolicy) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pushPolicy = p
}

// PushSubscriptions is the number of phones registered for push.
func (h *Hub) PushSubscriptions() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.secrets.PushSubscriptions)
}

// VAPIDPublicKey is what the phone passes to pushManager.subscribe.
func (h *Hub) VAPIDPublicKey() string {
	if h.secrets.VAPID == nil {
		return ""
	}
	return h.secrets.VAPID.Public
}

// addPushSubscription stores a phone's subscription, replacing one with the
// same endpoint, and saves the secrets file.
func (h *Hub) addPushSubscription(sub PushSubscription) error {
	if sub.Endpoint == "" || sub.Keys.Auth == "" || sub.Keys.P256dh == "" {
		return fmt.Errorf("incomplete subscription")
	}
	sub.AddedAt = time.Now()
	h.mu.Lock()
	kept := h.secrets.PushSubscriptions[:0:0]
	for _, s := range h.secrets.PushSubscriptions {
		if s.Endpoint != sub.Endpoint {
			kept = append(kept, s)
		}
	}
	h.secrets.PushSubscriptions = append(kept, sub)
	err := h.secrets.Save(h.secretsPath)
	h.mu.Unlock()
	return err
}

// removePushSubscription forgets an endpoint: the phone unsubscribed, or the
// push service said it is gone.
func (h *Hub) removePushSubscription(endpoint string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	kept := h.secrets.PushSubscriptions[:0:0]
	for _, s := range h.secrets.PushSubscriptions {
		if s.Endpoint != endpoint {
			kept = append(kept, s)
		}
	}
	if len(kept) == len(h.secrets.PushSubscriptions) {
		return
	}
	h.secrets.PushSubscriptions = kept
	_ = h.secrets.Save(h.secretsPath)
}

// push sends one notification to every subscribed phone, in the background.
func (h *Hub) push(p pushPayload) {
	h.mu.Lock()
	subs := append([]PushSubscription(nil), h.secrets.PushSubscriptions...)
	keys := h.secrets.VAPID
	client := h.pushClient
	h.mu.Unlock()
	if keys == nil || len(subs) == 0 {
		return
	}
	// Nothing in the file yet means the key material predates this build;
	// a copy of keys is enough since it never changes after generation.
	body, err := json.Marshal(p)
	if err != nil {
		return
	}
	go func() {
		for _, s := range subs {
			h.pushOne(s, body, keys, client)
		}
	}()
}

// PushAll sends p to every subscription synchronously and reports how many
// deliveries the push services accepted. Used by the test push.
func (h *Hub) pushAll(p pushPayload) (int, error) {
	h.mu.Lock()
	subs := append([]PushSubscription(nil), h.secrets.PushSubscriptions...)
	keys := h.secrets.VAPID
	client := h.pushClient
	h.mu.Unlock()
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
		if err := h.pushOne(s, body, keys, client); err != nil {
			last = err
		} else {
			ok++
		}
	}
	return ok, last
}

func (h *Hub) pushOne(s PushSubscription, body []byte, keys *VAPIDKeys, client *http.Client) error {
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
		h.log.Warn("remote: push failed", "endpoint", shortEndpoint(s.Endpoint), "error", err)
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		// The subscription is dead: the phone unsubscribed or the browser
		// rotated it. Forget it rather than fail every time.
		h.log.Info("remote: push subscription expired", "endpoint", shortEndpoint(s.Endpoint))
		h.removePushSubscription(s.Endpoint)
		return fmt.Errorf("subscription expired")
	case resp.StatusCode >= 300:
		h.log.Warn("remote: push rejected", "endpoint", shortEndpoint(s.Endpoint), "status", resp.StatusCode)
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

// pushForRequest buzzes for a permission or question request that just
// arrived, using what the request carries to say what is being asked.
func (h *Hub) pushForRequest(method string, params json.RawMessage) {
	h.mu.Lock()
	policy := h.pushPolicy
	h.mu.Unlock()
	switch method {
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
		_ = json.Unmarshal(params, &p)
		what := p.ToolCall.Title
		if what == "" {
			what = p.ToolCall.Name
		}
		h.push(pushPayload{Title: "Llamington needs permission", Body: what, URL: "/remote", Tag: pushTagRequest})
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
		_ = json.Unmarshal(params, &p)
		body := ""
		if len(p.Questions) > 0 {
			body = p.Questions[0].Question
			if p.Questions[0].Header != "" {
				body = p.Questions[0].Header + ": " + body
			}
		}
		h.push(pushPayload{Title: "Llamington has a question", Body: body, URL: "/remote", Tag: pushTagRequest})
	}
}

// pushForTurnEnd buzzes when a turn finishes. A cancellation is something
// the user did and is skipped, as the desktop notifier skips it.
func (h *Hub) pushForTurnEnd(stopReason string, elapsed time.Duration) {
	h.mu.Lock()
	policy := h.pushPolicy
	h.mu.Unlock()
	if !policy.TurnEnd || stopReason == "cancelled" {
		return
	}
	reason := stopReason
	if reason == "" {
		reason = "finished"
	}
	body := reason
	if elapsed > 0 {
		body = fmt.Sprintf("%s after %s", reason, fmtDuration(elapsed))
	}
	h.push(pushPayload{Title: "Turn finished", Body: body, URL: "/remote", Tag: pushTagTurn})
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

// TestPush sends a test notification to every subscribed phone and reports
// how many the push services accepted.
func (h *Hub) TestPush() (int, error) {
	return h.pushAll(pushPayload{Title: "Llamington Remote", Body: "Notifications are working.", URL: "/remote", Tag: pushTagTest})
}
