package workflows

import (
	"context"
	"sync"
	"testing"
	"time"
)

// reschedRecorder records every Reschedule call, with a mutex because the
// engine calls it from the step-loop goroutine.
type reschedRecorder struct {
	mu       sync.Mutex
	requests []RescheduleRequest
	err      error
}

func (r *reschedRecorder) Reschedule(ctx context.Context, req RescheduleRequest) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, req)
	return r.err
}

func (r *reschedRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

func (r *reschedRecorder) first() *RescheduleRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.requests) == 0 {
		return nil
	}
	cp := r.requests[0]
	return &cp
}

// TestRescheduleRuleAtTerminal verifies a matching reschedule rule schedules a
// re-run when the workflow reaches its terminal state.
func TestRescheduleRuleAtTerminal(t *testing.T) {
	def := `
name: resched-term
context:
  syncResult:
    cards: [1]
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	// Attach a reschedule rule directly (the block parsed above has none).
	w.Reschedules = []Reschedule{
		{When: "len(context.syncResult.cards) > 0", Schedule: "5m"},
		{Schedule: "30m"}, // fallback
	}
	rec := &reschedRecorder{}
	e := NewEngine(DefaultConfig(), &mockRunner{fallback: "ok"})
	e.SetRescheduler(rec)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "resched-term", CWD: "/proj", SessionID: "sess-1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)

	if inst.Status != StatusSucceeded {
		t.Fatalf("status = %q, want succeeded", inst.Status)
	}
	if rec.count() != 1 {
		t.Fatalf("reschedule count = %d, want 1", rec.count())
	}
	req := rec.first()
	if req.Definition != "resched-term" {
		t.Errorf("Definition = %q, want resched-term", req.Definition)
	}
	if req.Schedule != "5m" {
		t.Errorf("Schedule = %q, want 5m (first matching rule)", req.Schedule)
	}
	if req.CWD != "/proj" {
		t.Errorf("CWD = %q, want /proj", req.CWD)
	}
	if req.SessionID != "sess-1" {
		t.Errorf("SessionID = %q, want sess-1", req.SessionID)
	}
}

// TestRescheduleRuleNoMatchUsesFallback verifies an unmatched first rule falls
// through to the unconditional fallback.
func TestRescheduleRuleNoMatchUsesFallback(t *testing.T) {
	def := `
name: resched-fallback
context:
  syncResult:
    cards: []
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	w.Reschedules = []Reschedule{
		{When: "len(context.syncResult.cards) > 0", Schedule: "5m"},
		{Schedule: "30m"},
	}
	rec := &reschedRecorder{}
	e := NewEngine(DefaultConfig(), &mockRunner{fallback: "ok"})
	e.SetRescheduler(rec)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "resched-fallback"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)
	if rec.count() != 1 {
		t.Fatalf("reschedule count = %d, want 1", rec.count())
	}
	if req := rec.first(); req.Schedule != "30m" {
		t.Errorf("Schedule = %q, want 30m (fallback rule)", req.Schedule)
	}
}

// TestRescheduleNoRulesDoesNotCall verifies a workflow with no reschedule rules
// never consults the rescheduler.
func TestRescheduleNoRulesDoesNotCall(t *testing.T) {
	def := `
name: resched-none
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	rec := &reschedRecorder{}
	e := NewEngine(DefaultConfig(), &mockRunner{fallback: "ok"})
	e.SetRescheduler(rec)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "resched-none"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)
	if rec.count() != 0 {
		t.Errorf("reschedule count = %d, want 0 (no rules)", rec.count())
	}
}

// TestRescheduleCancelledDoesNotSchedule verifies a cancelled instance never
// schedules a re-run.
func TestRescheduleCancelledDoesNotSchedule(t *testing.T) {
	def := `
name: resched-cancel
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: wait
  wait:
    on_enter:
      prompt: "do a long thing"
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	w.Reschedules = []Reschedule{{Schedule: "30m"}}
	rec := &reschedRecorder{}
	e := NewEngine(DefaultConfig(), &mockRunner{fallback: "ok"})
	e.SetRescheduler(rec)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "resched-cancel"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Cancel before it can finish.
	if err := e.Cancel(context.Background(), inst.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)
	if rec.count() != 0 {
		t.Errorf("reschedule count = %d, want 0 (cancelled)", rec.count())
	}
}

// TestRescheduleInputsOverride verifies input overrides are carried to the
// reschedule request.
func TestRescheduleInputsOverride(t *testing.T) {
	def := `
name: resched-inputs
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	w.Reschedules = []Reschedule{{Schedule: "5m", Inputs: map[string]any{"maxCardsPerRun": float64(1)}}}
	rec := &reschedRecorder{}
	e := NewEngine(DefaultConfig(), &mockRunner{fallback: "ok"})
	e.SetRescheduler(rec)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "resched-inputs"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)
	req := rec.first()
	if req == nil {
		t.Fatalf("no reschedule request recorded")
	}
	if got := req.Inputs["maxCardsPerRun"]; got == nil {
		t.Errorf("Inputs[maxCardsPerRun] not carried")
	}
}
