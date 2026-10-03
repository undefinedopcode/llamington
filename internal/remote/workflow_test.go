package remote

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"
)

func wf(id, status string) WorkflowSummary {
	return WorkflowSummary{ID: id, Definition: "triage", Status: status, CurrentState: "step", CreatedAt: time.Now(), UpdatedAt: time.Now()}
}

func TestWorkflowListReachesPhoneOnlyWhenChanged(t *testing.T) {
	h := testHub(t)
	running := wf("wf_1", "running")
	h.SetWorkflows([]WorkflowSummary{running})
	h.SetWorkflows([]WorkflowSummary{running}) // same list: no second frame

	p := dial(t, h)
	p.hello(h, 0)
	snap := p.read()
	sess := firstSession(t, snap)
	list, _ := sess["workflows"].([]any)
	if len(list) != 1 {
		t.Fatalf("snapshot session carries %d workflows, want 1: %v", len(list), sess)
	}
	var types []string
	for {
		m := p.read()
		types = append(types, m["type"].(string))
		if m["type"] == "live" {
			break
		}
	}
	count := 0
	for _, ty := range types {
		if ty == "workflows" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("replay carried %d workflows frames, want 1 (unchanged polls add nothing): %v", count, types)
	}

	h.SetWorkflows([]WorkflowSummary{wf("wf_1", "succeeded")})
	m := p.readUntil("workflows")
	got, _ := m["workflows"].([]any)
	if len(got) != 1 || got[0].(map[string]any)["status"] != "succeeded" {
		t.Errorf("live workflows frame = %v", m)
	}
}

func TestWorkflowStatusAndCancelRoundTripLocally(t *testing.T) {
	h := testHub(t)
	cancelled := make(chan string, 1)
	h.SetCallbacks(Callbacks{
		WorkflowStatus: func(id string) (json.RawMessage, error) {
			if id != "wf_1" {
				return nil, errors.New("no such instance")
			}
			return json.RawMessage(`{"id":"wf_1","status":"running","history":[]}`), nil
		},
		WorkflowCancel: func(id string) error { cancelled <- id; return nil },
	})
	p := dial(t, h)
	p.hello(h, 0)
	p.readUntil("live")

	p.send(map[string]any{"type": "workflow.status", "workflow": "wf_1", "req": "q7"})
	m := p.readUntil("workflow.result")
	if m["req"] != "q7" || m["error"] != nil {
		t.Fatalf("result = %v", m)
	}
	if inst, _ := m["instance"].(map[string]any); inst["id"] != "wf_1" {
		t.Errorf("instance = %v", m["instance"])
	}

	p.send(map[string]any{"type": "workflow.status", "workflow": "nope", "req": "q8"})
	if m := p.readUntil("workflow.result"); m["error"] != "no such instance" {
		t.Errorf("missing instance gave %v", m)
	}

	p.send(map[string]any{"type": "workflow.cancel", "workflow": "wf_1", "req": "q9"})
	select {
	case id := <-cancelled:
		if id != "wf_1" {
			t.Errorf("cancelled %q", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel never reached the callback")
	}
	if m := p.readUntil("workflow.result"); m["req"] != "q9" || m["error"] != nil {
		t.Errorf("cancel result = %v", m)
	}
}

func TestWorkflowStatusRoundTripsThroughFollower(t *testing.T) {
	a, b := twoHubs(t)
	waitSessions(t, a, 2)
	b.SetCallbacks(Callbacks{
		WorkflowStatus: func(id string) (json.RawMessage, error) {
			return json.RawMessage(`{"id":"` + id + `","status":"paused"}`), nil
		},
	})
	b.SetWorkflows([]WorkflowSummary{wf("wf_b", "paused")})

	p := dial(t, a)
	p.hello(a, 0)
	p.readUntil("live")
	p.send(map[string]any{"type": "workflow.status", "session": b.SessionID(), "workflow": "wf_b", "req": "q1"})
	m := p.readUntil("workflow.result")
	if m["session"] != b.SessionID() || m["error"] != nil {
		t.Fatalf("result = %v", m)
	}
	if inst, _ := m["instance"].(map[string]any); inst["status"] != "paused" {
		t.Errorf("instance = %v", m["instance"])
	}

	// A session with no workflow support answers with an error, not silence.
	p.send(map[string]any{"type": "workflow.status", "session": a.SessionID(), "workflow": "wf_x", "req": "q2"})
	if m := p.readUntil("workflow.result"); m["error"] == nil {
		t.Errorf("session without workflows gave %v, want an error", m)
	}
}

func TestWorkflowFinishPushes(t *testing.T) {
	svc := newFakePushService(t)
	h := pushHub(t, svc)
	_ = h.leader.addPushSubscription(phoneSubscription(t, svc.srv.URL+"/send/1"))
	h.SetSession("acp", "qwen", "/home/april/proj", "")

	h.SetWorkflows([]WorkflowSummary{wf("wf_1", "running")})
	time.Sleep(100 * time.Millisecond)
	if svc.count() != 0 {
		t.Fatalf("a running workflow pushed %d times", svc.count())
	}
	h.SetWorkflows([]WorkflowSummary{wf("wf_1", "succeeded")})
	if !svc.waitFor(1) {
		t.Fatal("a finished workflow did not push")
	}
	// Already finished: a later poll with the same terminal status is quiet.
	h.SetWorkflows([]WorkflowSummary{wf("wf_1", "succeeded"), wf("wf_2", "failed")})
	time.Sleep(150 * time.Millisecond)
	if svc.count() != 1 {
		t.Errorf("pushed %d times; a workflow first seen as finished must not buzz", svc.count())
	}
	if svc.hits[0].Method != http.MethodPost {
		t.Errorf("push was %s", svc.hits[0].Method)
	}
}
