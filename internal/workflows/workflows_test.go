package workflows

import (
	"context"
	"strings"
	"testing"
	"time"
)

// mockRunner is a test StepRunner that returns a canned response for each
// prompt, optionally inspecting the prompt text.
type mockRunner struct {
	responses map[string]string // substring of prompt → response
	fallback  string
	calls     []string // prompts received
}

func (m *mockRunner) Run(ctx context.Context, req StepRequest) (*StepResult, error) {
	m.calls = append(m.calls, req.Prompt)
	for substr, resp := range m.responses {
		if strings.Contains(req.Prompt, substr) {
			return &StepResult{StopReason: "end_turn", AssistantText: resp}, nil
		}
	}
	return &StepResult{StopReason: "end_turn", AssistantText: m.fallback}, nil
}

// waitForStatus polls the instance status until it reaches a terminal state
// (succeeded/failed/cancelled) or the timeout elapses. The step loop runs in a
// goroutine; tests need to wait for it.
func waitForStatus(t *testing.T, e *Engine, id string, timeout time.Duration) *Instance {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		inst, err := e.Status(context.Background(), id)
		if err != nil {
			t.Fatalf("Status(%s): %v", id, err)
		}
		if inst.Status == StatusSucceeded || inst.Status == StatusFailed || inst.Status == StatusCancelled {
			return inst
		}
		time.Sleep(5 * time.Millisecond)
	}
	inst, _ := e.Status(context.Background(), id)
	t.Fatalf("instance %s did not terminate: status=%s state=%s", id, inst.Status, inst.CurrentState)
	return nil
}

func TestParseAndValidate(t *testing.T) {
	def := `
name: test-linear
description: A simple 3-state linear workflow.
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: greet
  greet:
    on_enter:
      prompt: "Say hello to {{ inputs.name }}."
      capture: { as: context.greeting, parse: text }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if w.Name != "test-linear" {
		t.Errorf("Name = %q, want test-linear", w.Name)
	}
	if w.StartState != "start" {
		t.Errorf("StartState = %q, want start", w.StartState)
	}
	if len(w.States) != 3 {
		t.Errorf("States count = %d, want 3", len(w.States))
	}
	if !w.States["done"].Terminal {
		t.Error("done state should be terminal")
	}
	if w.States["greet"].OnEnter.Kind != ActionPrompt {
		t.Errorf("greet action kind = %q, want prompt", w.States["greet"].OnEnter.Kind)
	}
	if w.States["start"].OnEnter.Kind != ActionNoop {
		t.Errorf("start action kind = %q, want noop", w.States["start"].OnEnter.Kind)
	}
}

func TestParseValidationErrors(t *testing.T) {
	tests := []struct {
		name string
		def  string
		err  string
	}{
		{"missing name", `states: {s: {terminal: true}}`, "name is required"},
		{"no states", `name: x`, "no states"},
		{"bad transition target", `name: x
states:
  s:
    transitions: [{to: nowhere}]`, "unknown state"},
		{"terminal with transitions", `name: x
states:
  s:
    terminal: true
    transitions: [{to: s}]`, "terminal but has transitions"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.def))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.err)
			}
			if !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.err)
			}
		})
	}
}

func TestLinearWorkflow(t *testing.T) {
	def := `
name: linear-test
inputs:
  - name: name
    type: string
    default: "world"
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: greet
  greet:
    on_enter:
      prompt: "Say hello to {{ .inputs.name }}."
      capture: { as: context.greeting, parse: text }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	runner := &mockRunner{fallback: "Hello!"}
	e := NewEngine(DefaultConfig(), runner)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{
		Name:   "linear-test",
		Inputs: map[string]any{"name": "Claude"},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	final := waitForStatus(t, e, inst.ID, 2*time.Second)
	if final.Status != StatusSucceeded {
		t.Fatalf("status = %s, want succeeded (error: %s)", final.Status, final.Error)
	}
	if final.CurrentState != "done" {
		t.Errorf("currentState = %q, want done", final.CurrentState)
	}
	// The greet state should have captured "Hello!" into context.greeting.
	if g, _ := final.Context["greeting"].(string); g != "Hello!" {
		t.Errorf("context.greeting = %q, want Hello!", g)
	}
	// The runner should have been called once (only the greet state has a prompt).
	if len(runner.calls) != 1 {
		t.Errorf("runner calls = %d, want 1", len(runner.calls))
	}
	// The prompt should have been templated with the input.
	if !strings.Contains(runner.calls[0], "Claude") {
		t.Errorf("prompt %q should contain the input name 'Claude'", runner.calls[0])
	}
	// History should have 3 steps (start → greet → done enters, but done is
	// terminal so it doesn't produce a step log; we expect 2 step logs: start
	// and greet).
	if len(final.History) != 2 {
		t.Errorf("history length = %d, want 2", len(final.History))
	}
}

func TestConditionalBranch(t *testing.T) {
	def := `
name: branch-test
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: collect
  collect:
    on_enter:
      prompt: "Return a JSON array of issues."
      capture: { as: context.issues, parse: json }
    transitions:
      - to: report
        when: "len(context.issues) > 0"
      - to: done
        when: "len(context.issues) == 0"
  report:
    on_enter:
      prompt: "Report on the {{ len .context.issues }} issues."
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	t.Run("with issues", func(t *testing.T) {
		runner := &mockRunner{
			responses: map[string]string{
				"Return a JSON array": `[{"id":1},{"id":2}]`,
			},
			fallback: "ok",
		}
		e := NewEngine(DefaultConfig(), runner)
		e.Register(w)

		inst, err := e.Start(context.Background(), StartArgs{Name: "branch-test"})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		final := waitForStatus(t, e, inst.ID, 2*time.Second)
		if final.Status != StatusSucceeded {
			t.Fatalf("status = %s (error: %s)", final.Status, final.Error)
		}
		if final.CurrentState != "done" {
			t.Errorf("currentState = %q, want done", final.CurrentState)
		}
		// Should have gone through the report state.
		foundReport := false
		for _, step := range final.History {
			if step.State == "report" {
				foundReport = true
			}
		}
		if !foundReport {
			t.Error("expected to pass through 'report' state")
		}
		// context.issues should be parsed as JSON (a slice).
		issues, ok := final.Context["issues"].([]any)
		if !ok {
			t.Errorf("context.issues should be a []any, got %T", final.Context["issues"])
		} else if len(issues) != 2 {
			t.Errorf("context.issues length = %d, want 2", len(issues))
		}
	})

	t.Run("no issues", func(t *testing.T) {
		runner := &mockRunner{
			responses: map[string]string{
				"Return a JSON array": `[]`,
			},
			fallback: "ok",
		}
		e := NewEngine(DefaultConfig(), runner)
		e.Register(w)

		inst, err := e.Start(context.Background(), StartArgs{Name: "branch-test"})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		final := waitForStatus(t, e, inst.ID, 2*time.Second)
		if final.Status != StatusSucceeded {
			t.Fatalf("status = %s (error: %s)", final.Status, final.Error)
		}
		// Should have skipped the report state and gone straight to done.
		for _, step := range final.History {
			if step.State == "report" {
				t.Error("should not have entered 'report' state when no issues")
			}
		}
	})
}

func TestCancel(t *testing.T) {
	// A workflow with a slow runner that blocks until cancelled.
	def := `
name: cancel-test
states:
  start:
    on_enter:
      prompt: "Do something slow."
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	blockCh := make(chan struct{})
	runner := &blockingRunner{block: blockCh}
	e := NewEngine(DefaultConfig(), runner)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "cancel-test"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	// Cancel while the first step is still running.
	if err := e.Cancel(context.Background(), inst.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	// Unblock the runner so the loop can observe the cancellation.
	close(blockCh)

	final := waitForStatus(t, e, inst.ID, 2*time.Second)
	if final.Status != StatusCancelled {
		t.Errorf("status = %s, want cancelled", final.Status)
	}
}

type blockingRunner struct {
	block chan struct{}
}

func (b *blockingRunner) Run(ctx context.Context, req StepRequest) (*StepResult, error) {
	<-b.block
	return &StepResult{StopReason: "end_turn", AssistantText: "done"}, nil
}

func TestExprEvaluator(t *testing.T) {
	ctx := map[string]any{"count": float64(3), "name": "test", "items": []any{1, 2, 3}}
	inputs := map[string]any{"flag": true}

	tests := []struct {
		expr string
		want bool
	}{
		{"len(context.items) > 0", true},
		{"len(context.items) == 3", true},
		{"len(context.items) < 3", false},
		{"len(context.items) >= 3", true},
		{"context.count > 2", true},
		{"context.count == 3", true},
		{"context.name == \"test\"", true},
		{"context.name != \"other\"", true},
		{"inputs.flag == true", true},
		{"len(context.items) > 0 && context.count > 2", true},
		{"len(context.items) > 5 || context.count == 3", true},
		{"len(context.items) > 5 && context.count == 3", false},
		{"!inputs.flag", false},
		{"!(len(context.items) == 0)", true},
	}
	for _, tc := range tests {
		t.Run(tc.expr, func(t *testing.T) {
			got, err := evalCondition(tc.expr, ctx, inputs)
			if err != nil {
				t.Fatalf("evalCondition(%q): %v", tc.expr, err)
			}
			if got != tc.want {
				t.Errorf("evalCondition(%q) = %v, want %v", tc.expr, got, tc.want)
			}
		})
	}
}

func TestListAndStatus(t *testing.T) {
	e := NewEngine(DefaultConfig(), &mockRunner{fallback: "ok"})
	// No instances initially.
	summaries, err := e.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(summaries) != 0 {
		t.Errorf("initial list = %d, want 0", len(summaries))
	}

	// Status on a nonexistent instance should error.
	if _, err := e.Status(context.Background(), "nonexistent"); err == nil {
		t.Error("Status(nonexistent) should error")
	}
}