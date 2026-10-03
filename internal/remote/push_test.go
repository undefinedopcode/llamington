package remote

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakePushService stands in for a browser vendor's push service: it records
// every delivery and answers with a configurable status.
type fakePushService struct {
	srv    *httptest.Server
	status atomic.Int32
	mu     sync.Mutex
	hits   []*http.Request
}

func newFakePushService(t *testing.T) *fakePushService {
	f := &fakePushService{}
	f.status.Store(http.StatusCreated)
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.hits = append(f.hits, r.Clone(r.Context()))
		f.mu.Unlock()
		w.WriteHeader(int(f.status.Load()))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakePushService) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.hits)
}

func (f *fakePushService) waitFor(n int) bool {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if f.count() >= n {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

// phoneSubscription makes a subscription with real P-256 and auth material,
// which the encryption step needs even though nothing decrypts it here.
func phoneSubscription(t *testing.T, endpoint string) PushSubscription {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	var s PushSubscription
	s.Endpoint = endpoint
	s.Keys.P256dh = base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
	s.Keys.Auth = base64.RawURLEncoding.EncodeToString(auth)
	s.Client = "test"
	return s
}

func pushHub(t *testing.T, svc *fakePushService) *Hub {
	t.Helper()
	h := testHub(t)
	h.leader.pushClient = svc.srv.Client()
	h.SetPushPolicy(PushPolicy{TurnEnd: true, AskQuestion: true, PermissionRequest: true})
	return h
}

func TestSecretsGetVAPIDKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "remote.json")
	s, err := LoadOrCreateSecrets(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.VAPID == nil || s.VAPID.Public == "" || s.VAPID.Private == "" {
		t.Fatal("new secrets have no VAPID keys")
	}
	again, _ := LoadOrCreateSecrets(path)
	if again.VAPID.Public != s.VAPID.Public {
		t.Error("VAPID keys changed on reload")
	}
}

func TestSubscribeOverSocketStoresSubscription(t *testing.T) {
	svc := newFakePushService(t)
	h := pushHub(t, svc)
	p := dial(t, h)
	p.hello(h, 0)
	snap := p.read()
	if snap["vapidPublicKey"] != h.VAPIDPublicKey() || h.VAPIDPublicKey() == "" {
		t.Errorf("snapshot vapidPublicKey = %v", snap["vapidPublicKey"])
	}
	p.readUntil("live")

	sub := phoneSubscription(t, svc.srv.URL+"/send/abc")
	p.send(map[string]any{"type": "push.subscribe", "subscription": sub})
	if m := p.read(); m["type"] != "push.ok" || m["count"] != float64(1) {
		t.Fatalf("got %v, want push.ok with count 1", m)
	}
	// Persisted: a reload sees it.
	again, err := LoadOrCreateSecrets(h.secretsPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.PushSubscriptions) != 1 || again.PushSubscriptions[0].Endpoint != sub.Endpoint {
		t.Errorf("secrets file holds %+v", again.PushSubscriptions)
	}

	// Subscribing again with the same endpoint replaces, not duplicates.
	p.send(map[string]any{"type": "push.subscribe", "subscription": sub})
	if m := p.read(); m["count"] != float64(1) {
		t.Errorf("duplicate subscribe gave count %v", m["count"])
	}

	p.send(map[string]any{"type": "push.unsubscribe", "endpoint": sub.Endpoint})
	if m := p.read(); m["type"] != "push.ok" || m["count"] != float64(0) {
		t.Errorf("unsubscribe gave %v", m)
	}
}

func TestRequestAndTurnEndPush(t *testing.T) {
	svc := newFakePushService(t)
	h := pushHub(t, svc)
	if err := h.leader.addPushSubscription(phoneSubscription(t, svc.srv.URL+"/send/1")); err != nil {
		t.Fatal(err)
	}

	h.Tee(json.RawMessage(`{"jsonrpc":"2.0","id":5,"method":"session/request_permission","params":{"sessionId":"s","toolCall":{"toolCallId":"t","name":"Write","title":"Edit hub.go"},"options":[]}}`))
	if !svc.waitFor(1) {
		t.Fatal("permission request did not push")
	}
	req := svc.hits[0]
	if req.Method != http.MethodPost || req.Header.Get("TTL") == "" || req.Header.Get("Authorization") == "" {
		t.Errorf("push request lacks the Web Push headers: %v", req.Header)
	}
	if enc := req.Header.Get("Content-Encoding"); enc != "aes128gcm" {
		t.Errorf("Content-Encoding = %q, want aes128gcm", enc)
	}

	h.TurnStarted()
	h.TurnEnded("end_turn")
	if !svc.waitFor(2) {
		t.Fatal("turn end did not push")
	}

	// A cancellation is the user's own doing and must not buzz.
	h.TurnStarted()
	h.TurnEnded("cancelled")
	time.Sleep(150 * time.Millisecond)
	if svc.count() != 2 {
		t.Errorf("cancelled turn pushed: %d deliveries", svc.count())
	}
}

func TestPushPolicyOffIsSilent(t *testing.T) {
	svc := newFakePushService(t)
	h := pushHub(t, svc)
	h.SetPushPolicy(PushPolicy{})
	_ = h.leader.addPushSubscription(phoneSubscription(t, svc.srv.URL+"/send/1"))
	h.Tee(json.RawMessage(`{"jsonrpc":"2.0","id":5,"method":"session/ask_user_question","params":{"sessionId":"s","questions":[{"question":"Which?","header":"Pick","options":[]}]}}`))
	h.TurnStarted()
	h.TurnEnded("end_turn")
	time.Sleep(150 * time.Millisecond)
	if svc.count() != 0 {
		t.Errorf("policy off still pushed %d times", svc.count())
	}
}

func TestExpiredSubscriptionIsForgotten(t *testing.T) {
	svc := newFakePushService(t)
	svc.status.Store(http.StatusGone)
	h := pushHub(t, svc)
	_ = h.leader.addPushSubscription(phoneSubscription(t, svc.srv.URL+"/send/dead"))

	n, err := h.TestPush()
	if n != 0 || err == nil {
		t.Errorf("TestPush = %d, %v; want 0 deliveries and an error", n, err)
	}
	if h.PushSubscriptions() != 0 {
		t.Error("a 410 from the push service did not remove the subscription")
	}
}

func TestRotateForgetsSubscriptionsKeepsKeys(t *testing.T) {
	svc := newFakePushService(t)
	h := pushHub(t, svc)
	_ = h.leader.addPushSubscription(phoneSubscription(t, svc.srv.URL+"/send/1"))
	pub := h.VAPIDPublicKey()
	if err := h.Rotate(); err != nil {
		t.Fatal(err)
	}
	if h.PushSubscriptions() != 0 {
		t.Error("rotate kept push subscriptions")
	}
	if h.VAPIDPublicKey() != pub {
		t.Error("rotate changed the VAPID keys")
	}
}
