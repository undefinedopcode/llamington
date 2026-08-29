package workflows

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

// gatedRunner parks every step until release is closed, so a test can hold
// an instance in the running state while it attempts further Starts.
type gatedRunner struct {
	release chan struct{}
	entered chan struct{} // buffered; one token per step entered
}

func newGatedRunner() *gatedRunner {
	return &gatedRunner{release: make(chan struct{}), entered: make(chan struct{}, 16)}
}

func (b *gatedRunner) Run(ctx context.Context, req StepRequest) (*StepResult, error) {
	select {
	case b.entered <- struct{}{}:
	default:
	}
	<-b.release
	return &StepResult{StopReason: "end_turn", AssistantText: "ok"}, nil
}

// blockingWorkflow returns a one-prompt-state definition with the given
// per-workflow concurrency cap.
func blockingWorkflow(t *testing.T, name string, maxConcurrent int) *Workflow {
	t.Helper()
	def := "\nname: " + name + "\nmax_concurrent: " + strconv.Itoa(maxConcurrent) + `
states:
  work:
    on_enter:
      prompt: "do work"
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse(%s): %v", name, err)
	}
	return w
}

func TestNegativeMaxConcurrentRejected(t *testing.T) {
	def := `
name: bad-concurrency
max_concurrent: -1
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: done
  done:
    terminal: true
`
	_, err := Parse([]byte(def))
	if err == nil {
		t.Fatal("expected error for negative max_concurrent, got nil")
	}
	if !strings.Contains(err.Error(), "max_concurrent must be non-negative") {
		t.Fatalf("error %q does not mention max_concurrent", err.Error())
	}
}

func TestPerWorkflowMaxConcurrentRefusesSecondStart(t *testing.T) {
	r := newGatedRunner()
	e := NewEngine(DefaultConfig(), r)
	e.Register(blockingWorkflow(t, "singleton", 1))

	first, err := e.Start(context.Background(), StartArgs{Name: "singleton"})
	if err != nil {
		t.Fatalf("first Start: %v", err)
	}
	if got := e.Running("singleton"); got != 1 {
		t.Fatalf("Running(singleton) = %d, want 1", got)
	}

	second, err := e.Start(context.Background(), StartArgs{Name: "singleton"})
	if err == nil {
		t.Fatalf("second Start succeeded (id=%s), want a concurrency error", second.ID)
	}
	if !errors.Is(err, ErrConcurrencyLimit) {
		t.Fatalf("second Start error = %v, want ErrConcurrencyLimit", err)
	}
	if !strings.Contains(err.Error(), "singleton") {
		t.Errorf("error %q does not name the workflow", err.Error())
	}
	if got := e.Running("singleton"); got != 1 {
		t.Errorf("Running(singleton) = %d after refusal, want 1", got)
	}

	// Letting the first instance finish frees the slot for a fresh run.
	close(r.release)
	if final := waitForStatus(t, e, first.ID, 2*time.Second); final.Status != StatusSucceeded {
		t.Fatalf("first instance status = %s, want succeeded", final.Status)
	}
	waitForRunning(t, e, "singleton", 0, 2*time.Second)

	third, err := e.Start(context.Background(), StartArgs{Name: "singleton"})
	if err != nil {
		t.Fatalf("Start after the first finished: %v", err)
	}
	waitForStatus(t, e, third.ID, 2*time.Second)
}

func TestPerWorkflowMaxConcurrentAllowsUpToLimit(t *testing.T) {
	r := newGatedRunner()
	e := NewEngine(DefaultConfig(), r)
	e.Register(blockingWorkflow(t, "pair", 2))

	for i := 0; i < 2; i++ {
		if _, err := e.Start(context.Background(), StartArgs{Name: "pair"}); err != nil {
			t.Fatalf("Start %d: %v", i, err)
		}
	}
	if _, err := e.Start(context.Background(), StartArgs{Name: "pair"}); !errors.Is(err, ErrConcurrencyLimit) {
		t.Fatalf("third Start error = %v, want ErrConcurrencyLimit", err)
	}
	close(r.release)
	waitForRunning(t, e, "pair", 0, 2*time.Second)
}

func TestZeroMaxConcurrentIsUncappedPerWorkflow(t *testing.T) {
	r := newGatedRunner()
	// Negative engine cap = no engine-wide limit, isolating the per-workflow rule.
	e := NewEngine(Config{Enabled: true, MaxConcurrent: -1}, r)
	e.Register(blockingWorkflow(t, "unbounded", 0))

	for i := 0; i < 5; i++ {
		if _, err := e.Start(context.Background(), StartArgs{Name: "unbounded"}); err != nil {
			t.Fatalf("Start %d: %v", i, err)
		}
	}
	if got := e.Running("unbounded"); got != 5 {
		t.Fatalf("Running(unbounded) = %d, want 5", got)
	}
	close(r.release)
	waitForRunning(t, e, "unbounded", 0, 2*time.Second)
}

func TestEngineWideMaxConcurrentRefusesAcrossWorkflows(t *testing.T) {
	r := newGatedRunner()
	e := NewEngine(Config{Enabled: true, MaxConcurrent: 2}, r)
	e.Register(blockingWorkflow(t, "alpha", 0))
	e.Register(blockingWorkflow(t, "beta", 0))

	if _, err := e.Start(context.Background(), StartArgs{Name: "alpha"}); err != nil {
		t.Fatalf("Start alpha: %v", err)
	}
	if _, err := e.Start(context.Background(), StartArgs{Name: "beta"}); err != nil {
		t.Fatalf("Start beta: %v", err)
	}
	_, err := e.Start(context.Background(), StartArgs{Name: "alpha"})
	if !errors.Is(err, ErrConcurrencyLimit) {
		t.Fatalf("third Start error = %v, want ErrConcurrencyLimit", err)
	}
	if !strings.Contains(err.Error(), "across all workflows") {
		t.Errorf("error %q does not identify the engine-wide cap", err.Error())
	}
	if got := e.Running(""); got != 2 {
		t.Errorf("Running(total) = %d, want 2", got)
	}
	close(r.release)
	waitForRunning(t, e, "", 0, 2*time.Second)
}

func TestCancelledInstanceReleasesConcurrencySlot(t *testing.T) {
	r := newGatedRunner()
	e := NewEngine(DefaultConfig(), r)
	e.Register(blockingWorkflow(t, "cancel-slot", 1))

	inst, err := e.Start(context.Background(), StartArgs{Name: "cancel-slot"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-r.entered // the step is in flight
	if err := e.Cancel(context.Background(), inst.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	close(r.release) // let the in-flight step return so the loop can observe the cancel
	if final := waitForStatus(t, e, inst.ID, 2*time.Second); final.Status != StatusCancelled {
		t.Fatalf("status = %s, want cancelled", final.Status)
	}
	waitForRunning(t, e, "cancel-slot", 0, 2*time.Second)

	if _, err := e.Start(context.Background(), StartArgs{Name: "cancel-slot"}); err != nil {
		t.Fatalf("Start after cancel: %v", err)
	}
}

func TestFailedInstanceReleasesConcurrencySlot(t *testing.T) {
	// No runner: a prompt action fails immediately, exercising the failure path.
	e := NewEngine(DefaultConfig(), nil)
	e.Register(blockingWorkflow(t, "failing", 1))

	inst, err := e.Start(context.Background(), StartArgs{Name: "failing"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if final := waitForStatus(t, e, inst.ID, 2*time.Second); final.Status != StatusFailed {
		t.Fatalf("status = %s, want failed", final.Status)
	}
	waitForRunning(t, e, "failing", 0, 2*time.Second)

	if _, err := e.Start(context.Background(), StartArgs{Name: "failing"}); err != nil {
		t.Fatalf("Start after failure: %v", err)
	}
}

// waitForRunning polls Running until it reaches want or the timeout elapses.
// The slot is released by the step loop's defer, so it lags instance status by
// a scheduling hop.
func waitForRunning(t *testing.T, e *Engine, definition string, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if got := e.Running(definition); got == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("Running(%q) = %d, want %d", definition, e.Running(definition), want)
}
