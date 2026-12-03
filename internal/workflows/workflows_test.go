package workflows

import (
	"context"
	"strings"
	"sync"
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

// captureRunner is a test StepRunner that records the full StepRequest for
// each call, so tests can assert that model/mcp_servers/max_turns/system_prompt
// are plumbed through correctly.
type captureRunner struct {
	reqs []StepRequest
}

func (c *captureRunner) Run(ctx context.Context, req StepRequest) (*StepResult, error) {
	c.reqs = append(c.reqs, req)
	return &StepResult{StopReason: "end_turn", AssistantText: "ok"}, nil
}

func TestParseActionOverrides(t *testing.T) {
	def := `
name: override-test
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: review
  review:
    on_enter:
      prompt: "review the code"
      model: "qwen3:32b"
      max_turns: 50
      system_prompt: "You are a code reviewer."
      mcp_servers:
        - name: "kb"
          type: "stdio"
          command: ["./ollama-acp-tools"]
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	a := w.States["review"].OnEnter
	if a.Kind != ActionPrompt {
		t.Fatalf("kind = %q, want prompt", a.Kind)
	}
	if a.Model != "qwen3:32b" {
		t.Errorf("Model = %q, want qwen3:32b", a.Model)
	}
	if a.MaxTurns != 50 {
		t.Errorf("MaxTurns = %d, want 50", a.MaxTurns)
	}
	if a.SystemPrompt != "You are a code reviewer." {
		t.Errorf("SystemPrompt = %q", a.SystemPrompt)
	}
	if len(a.MCPServers) != 1 {
		t.Fatalf("MCPServers len = %d, want 1", len(a.MCPServers))
	}
	if a.MCPServers[0].Name != "kb" {
		t.Errorf("MCPServers[0].Name = %q, want kb", a.MCPServers[0].Name)
	}
}

func TestNegativeMaxTurnsRejected(t *testing.T) {
	def := `
name: bad-turns
states:
  start:
    on_enter:
      prompt: "hi"
      max_turns: -5
    transitions:
      - to: done
  done:
    terminal: true
`
	_, err := Parse([]byte(def))
	if err == nil {
		t.Fatal("expected error for negative max_turns, got nil")
	}
	if !strings.Contains(err.Error(), "max_turns must be non-negative") {
		t.Fatalf("error %q does not mention max_turns", err.Error())
	}
}

func TestStepRequestPlumbsOverrides(t *testing.T) {
	def := `
name: plumb-test
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: work
  work:
    on_enter:
      prompt: "do work"
      model: "llama3:70b"
      max_turns: 20
      system_prompt: "Be concise."
      skills: [release, go-testing]
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	r := &captureRunner{}
	e := NewEngine(DefaultConfig(), r)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "plumb-test"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)

	if len(r.reqs) != 1 {
		t.Fatalf("expected 1 StepRequest, got %d", len(r.reqs))
	}
	req := r.reqs[0]
	if req.Model != "llama3:70b" {
		t.Errorf("Model = %q, want llama3:70b", req.Model)
	}
	if req.MaxTurns != 20 {
		t.Errorf("MaxTurns = %d, want 20", req.MaxTurns)
	}
	if req.SystemPrompt != "Be concise." {
		t.Errorf("SystemPrompt = %q, want 'Be concise.'", req.SystemPrompt)
	}
	if strings.Join(req.Skills, ",") != "release,go-testing" {
		t.Errorf("Skills = %q", req.Skills)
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

func TestExprContains(t *testing.T) {
	ctx := map[string]any{
		"labels": []any{"fable", "help"},
		"title":  "fix the shader crash",
	}
	inputs := map[string]any{}
	items := map[string]any{"card": map[string]any{"labels": []any{"bug"}, "title": "physics collision"}}

	tests := []struct {
		name string
		expr string
		ctx  map[string]any
		in   map[string]any
		it   map[string]any
		want bool
	}{
		{"substring in title", `contains(context.title "shader")`, ctx, inputs, nil, true},
		{"no substring", `contains(context.title "sound")`, ctx, inputs, nil, false},
		{"slice membership", `contains(context.labels "help")`, ctx, inputs, nil, true},
		{"slice non-member", `contains(context.labels "bug")`, ctx, inputs, nil, false},
		{"case-insensitive", `contains(context.title "SHADER")`, ctx, inputs, nil, true},
		{"foreach item slice", `contains(card.labels "bug")`, ctx, inputs, items, true},
		{"foreach item title", `contains(card.title "physics")`, ctx, inputs, items, true},
		{"foreach item negative", `contains(card.title "audio")`, ctx, inputs, items, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := evalConditionWithItems(tc.expr, tc.ctx, tc.in, tc.it)
			if err != nil {
				t.Fatalf("evalConditionWithItems(%q): %v", tc.expr, err)
			}
			if got != tc.want {
				t.Errorf("evalConditionWithItems(%q) = %v, want %v", tc.expr, got, tc.want)
			}
		})
	}
}

func TestModelWhenRoutesPerItem(t *testing.T) {
	def := `
name: model-when
context:
  cards:
    - {title: "fix shader glow", labels: ["shader"]}
    - {title: "add help entry", labels: ["help"]}
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: triage
  triage:
    on_enter:
      prompt: "Triage {{ .card.title }}"
      model: "opus"
      model_when: "contains(card.labels \"shader\")"
      model_else: "fable"
      foreach:
        over: "context.cards"
        as: card
        parallel: false
        collect: { as: context.out, parse: text }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	r := &captureRunner{}
	e := NewEngine(DefaultConfig(), r)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "model-when"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)

	if len(r.reqs) != 2 {
		t.Fatalf("expected 2 StepRequests, got %d", len(r.reqs))
	}
	// First card carries the "shader" label → model_when true → fable.
	if r.reqs[0].Model != "fable" {
		t.Errorf("card 0 Model = %q, want fable", r.reqs[0].Model)
	}
	// Second card does not carry "shader" → model_when false → opus.
	if r.reqs[1].Model != "opus" {
		t.Errorf("card 1 Model = %q, want opus", r.reqs[1].Model)
	}
}

func TestModelWhenParseError(t *testing.T) {
	def := `
name: model-when-bad
context:
  cards: [{title: "x"}]
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: triage
  triage:
    on_enter:
      prompt: "Triage {{ .card.title }}"
      model_when: "contains(.card.labels"
      model_else: "fable"
      foreach:
        over: "context.cards"
        as: card
        parallel: false
        collect: { as: context.out, parse: text }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	r := &captureRunner{}
	e := NewEngine(DefaultConfig(), r)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "model-when-bad"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	final := waitForStatus(t, e, inst.ID, 5*time.Second)
	if final.Status != StatusFailed {
		t.Fatalf("status = %s, want failed (malformed model_when should fail the step)", final.Status)
	}
}

func TestModelRoutesGrokLabelWins(t *testing.T) {
	def := `
name: model-routes
context:
  cards:
    - {title: "fix shader glow", labels: ["grok", "fable"]}
    - {title: "fix shader glow", labels: ["fable"]}
    - {title: "add help entry", labels: ["help"]}
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: triage
  triage:
    on_enter:
      prompt: "Triage {{ .card.title }}"
      model: "opus"
      model_when: "contains(card.labels \"fable\")"
      model_else: "fable"
      model_routes:
        - {when: 'contains(card.labels "grok")', model: grok}
        - {when: 'contains(card.labels "fable")', model: fable}
      foreach:
        over: "context.cards"
        as: card
        parallel: false
        collect: { as: context.out, parse: text }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	r := &captureRunner{}
	e := NewEngine(DefaultConfig(), r)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "model-routes"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)

	if len(r.reqs) != 3 {
		t.Fatalf("expected 3 StepRequests, got %d", len(r.reqs))
	}
	// grok + fable → first matching route is grok (override).
	if r.reqs[0].Model != "grok" {
		t.Errorf("card 0 Model = %q, want grok", r.reqs[0].Model)
	}
	// fable only → second route.
	if r.reqs[1].Model != "fable" {
		t.Errorf("card 1 Model = %q, want fable", r.reqs[1].Model)
	}
	// neither → Action.Model fallback (opus). model_when/model_else ignored.
	if r.reqs[2].Model != "opus" {
		t.Errorf("card 2 Model = %q, want opus", r.reqs[2].Model)
	}
}

func TestModelRoutesParseError(t *testing.T) {
	def := `
name: model-routes-bad
context:
  cards: [{title: "x"}]
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: triage
  triage:
    on_enter:
      prompt: "Triage {{ .card.title }}"
      model: opus
      model_routes:
        - {when: "contains(.card.labels", model: grok}
      foreach:
        over: "context.cards"
        as: card
        parallel: false
        collect: { as: context.out, parse: text }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	r := &captureRunner{}
	e := NewEngine(DefaultConfig(), r)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "model-routes-bad"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	final := waitForStatus(t, e, inst.ID, 5*time.Second)
	if final.Status != StatusFailed {
		t.Fatalf("status = %s, want failed (malformed model_routes when should fail the step)", final.Status)
	}
}

func TestModelRoutesUnconditionalDefault(t *testing.T) {
	def := `
name: model-routes-default
context:
  cards:
    - {title: "plain card", labels: []}
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: triage
  triage:
    on_enter:
      prompt: "Triage {{ .card.title }}"
      model: "opus"
      model_routes:
        - {when: 'contains(card.labels "grok")', model: grok}
        - {model: sonnet}
      foreach:
        over: "context.cards"
        as: card
        parallel: false
        collect: { as: context.out, parse: text }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	r := &captureRunner{}
	e := NewEngine(DefaultConfig(), r)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "model-routes-default"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)

	if len(r.reqs) != 1 {
		t.Fatalf("expected 1 StepRequest, got %d", len(r.reqs))
	}
	if r.reqs[0].Model != "sonnet" {
		t.Errorf("Model = %q, want sonnet (unconditional last route)", r.reqs[0].Model)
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

// TestCaptureJSONExtraction exercises setContextPath's lenient JSON parsing:
// prose-wrapped arrays, code-fenced JSON, and genuinely unparseable output.
func TestCaptureJSONExtraction(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantLen int  // expected length of parsed slice; -1 = expect error
		wantErr bool
	}{
		{"bare array", `[]`, 0, false},
		{"bare array with items", `[{"id":1},{"id":2}]`, 2, false},
		{"prose-wrapped", `Here are my findings: [{"severity":"high","summary":"x"}]`, 1, false},
		{"code-fenced", "```json\n[{\"id\":1}]\n```", 1, false},
		{"leading whitespace", "  \n  []  ", 0, false},
		{"object", `{"count":3}`, -1, false}, // object, not a slice — len is 0 for slice check
		{"prose only", "I couldn't find any issues.", -1, true},
		{"empty", "", 0, false}, // empty response → empty array, not an error
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			bag := map[string]any{}
			err := setContextPath(bag, "context.findings", tc.raw, CaptureJSON, nil)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil (value=%v)", bag["findings"])
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantLen >= 0 {
				arr, ok := bag["findings"].([]any)
				if !ok {
					t.Fatalf("expected []any, got %T (%v)", bag["findings"], bag["findings"])
				}
				if len(arr) != tc.wantLen {
					t.Errorf("slice length = %d, want %d", len(arr), tc.wantLen)
				}
			}
		})
	}
}

// TestExtractJSON checks the bracket-balancing scanner directly.
func TestExtractJSON(t *testing.T) {
	tests := []struct {
		raw  string
		want string
		ok   bool
	}{
		{"[]", "[]", true},
		{"prefix [1,2] suffix", "[1,2]", true},
		{"text [1, [2, 3]] tail", "[1, [2, 3]]", true},
		{"no brackets here", "", false},
		{"unbalanced [1, 2", "", false},
		{`key "a]b" value [1]`, "[1]", true}, // ] inside string shouldn't close
		{`{"a":"}"}`, `{"a":"}"}`, true},    // } inside string shouldn't close
	}
	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			got, ok := extractJSON(tc.raw)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v (got %q)", ok, tc.ok, got)
			}
			if ok && got != tc.want {
				t.Errorf("extracted = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestCapturedFieldOnHistory verifies that StepLog.Captured is populated with
// the raw assistant text for prompt steps and empty for noop steps.
func TestCapturedFieldOnHistory(t *testing.T) {
	def := `
name: capture-log-test
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: collect
  collect:
    on_enter:
      prompt: "Return a JSON array."
      capture: { as: context.items, parse: json }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	runner := &mockRunner{
		responses: map[string]string{
			"Return a JSON array": `[{"x":1}]`,
		},
		fallback: "fallback",
	}
	e := NewEngine(DefaultConfig(), runner)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "capture-log-test"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	final := waitForStatus(t, e, inst.ID, 2*time.Second)
	if final.Status != StatusSucceeded {
		t.Fatalf("status = %s (error: %s)", final.Status, final.Error)
	}

	// Find the collect step in history and check its Captured field.
	var collectStep *StepLog
	for i := range final.History {
		if final.History[i].State == "collect" {
			collectStep = &final.History[i]
			break
		}
	}
	if collectStep == nil {
		t.Fatal("no 'collect' step in history")
	}
	if collectStep.Captured != `[{"x":1}]` {
		t.Errorf("collect.Captured = %q, want %q", collectStep.Captured, `[{"x":1}]`)
	}

	// The start step (noop) should have an empty Captured.
	var startStep *StepLog
	for i := range final.History {
		if final.History[i].State == "start" {
			startStep = &final.History[i]
			break
		}
	}
	if startStep == nil {
		t.Fatal("no 'start' step in history")
	}
	if startStep.Captured != "" {
		t.Errorf("start.Captured = %q, want empty (noop)", startStep.Captured)
	}
}

// TestCaptureJSONProseWrappedInWorkflow is an end-to-end check that a prose-
// wrapped JSON response flows through the engine correctly: the context gets a
// real []any (not a raw string), and the len()-based transition branches right.
func TestCaptureJSONProseWrappedInWorkflow(t *testing.T) {
	def := `
name: prose-branch-test
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: collect
  collect:
    on_enter:
      prompt: "Return a JSON array of findings."
      capture: { as: context.findings, parse: json }
    transitions:
      - to: report
        when: "len(context.findings) > 0"
      - to: done
        when: "len(context.findings) == 0"
  report:
    on_enter:
      prompt: "Report."
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	runner := &mockRunner{
		responses: map[string]string{
			"Return a JSON array": "Here are the findings:\n[{\"severity\":\"high\",\"summary\":\"missed ref\"}]\nLet me know if you need more.",
		},
		fallback: "ok",
	}
	e := NewEngine(DefaultConfig(), runner)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "prose-branch-test"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	final := waitForStatus(t, e, inst.ID, 2*time.Second)
	if final.Status != StatusSucceeded {
		t.Fatalf("status = %s (error: %s)", final.Status, final.Error)
	}

	// Should have branched to report (len > 0), not straight to done.
	foundReport := false
	for _, step := range final.History {
		if step.State == "report" {
			foundReport = true
		}
	}
	if !foundReport {
		t.Error("expected to pass through 'report' state for prose-wrapped findings")
	}

	// context.findings should be a real []any with 1 element.
	findings, ok := final.Context["findings"].([]any)
	if !ok {
		t.Fatalf("context.findings should be []any, got %T (%v)", final.Context["findings"], final.Context["findings"])
	}
	if len(findings) != 1 {
		t.Errorf("findings length = %d, want 1", len(findings))
	}
}

// TestCaptureJSONUnparseableFailsStep confirms that a genuinely unparseable
// response fails the step visibly (status=failed) instead of silently storing
// a raw string that would corrupt downstream len() conditions.
func TestCaptureJSONUnparseableFailsStep(t *testing.T) {
	def := `
name: unparseable-test
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: collect
  collect:
    on_enter:
      prompt: "Return a JSON array."
      capture: { as: context.findings, parse: json }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	runner := &mockRunner{
		responses: map[string]string{
			"Return a JSON array": "I couldn't find any JSON to return, sorry.",
		},
		fallback: "ok",
	}
	e := NewEngine(DefaultConfig(), runner)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "unparseable-test"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	final := waitForStatus(t, e, inst.ID, 2*time.Second)
	if final.Status != StatusFailed {
		t.Fatalf("status = %s, want failed (error: %q)", final.Status, final.Error)
	}
	if final.Error == "" {
		t.Error("expected a non-empty error message on the instance")
	}
	// The failing step should still have recorded its raw output.
	var collectStep *StepLog
	for i := range final.History {
		if final.History[i].State == "collect" {
			collectStep = &final.History[i]
			break
		}
	}
	if collectStep == nil {
		t.Fatal("no 'collect' step in history")
	}
	if collectStep.Captured == "" {
		t.Error("collect.Captured should hold the raw (unparseable) assistant text even on failure")
	}
}

// echoRunner returns a response that echoes the first line of the prompt,
// allowing tests to verify which items were processed.
type echoRunner struct {
	mu    sync.Mutex
	calls []string
}

func (e *echoRunner) Run(ctx context.Context, req StepRequest) (*StepResult, error) {
	e.mu.Lock()
	e.calls = append(e.calls, req.Prompt)
	e.mu.Unlock()
	// Return the prompt's first non-empty line as the assistant text.
	for _, line := range strings.Split(req.Prompt, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return &StepResult{StopReason: "end_turn", AssistantText: line}, nil
		}
	}
	return &StepResult{StopReason: "end_turn", AssistantText: "empty"}, nil
}

// Calls returns a snapshot of the recorded prompts, safe to call from the
// test goroutine after the engine has finished (waitForStatus). Foreach
// parallel iterations append concurrently, so direct field access is a race.
func (e *echoRunner) Calls() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, len(e.calls))
	copy(out, e.calls)
	return out
}

// jsonRunner returns a canned JSON object for each prompt, keyed by a
// substring match. Used for foreach + collect tests.
type jsonRunner struct {
	mu      sync.Mutex
	calls   []string
	respond func(prompt string) string
}

func (j *jsonRunner) Run(ctx context.Context, req StepRequest) (*StepResult, error) {
	j.mu.Lock()
	j.calls = append(j.calls, req.Prompt)
	j.mu.Unlock()
	return &StepResult{StopReason: "end_turn", AssistantText: j.respond(req.Prompt)}, nil
}

// Calls returns a snapshot of the recorded prompts (see echoRunner.Calls).
func (j *jsonRunner) Calls() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]string, len(j.calls))
	copy(out, j.calls)
	return out
}

func TestForeachSerial(t *testing.T) {
	def := `
name: foreach-serial
context:
  items: ["alice", "bob", "carol"]
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: process
  process:
    on_enter:
      prompt: "Hello {{ .name }}"
      foreach:
        over: "context.items"
        as: name
        parallel: false
        collect: { as: context.results, parse: text }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	r := &echoRunner{}
	e := NewEngine(DefaultConfig(), r)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "foreach-serial"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)

	calls := r.Calls()
	if len(calls) != 3 {
		t.Fatalf("expected 3 runner calls, got %d", len(calls))
	}
	// Serial: items should be processed in order.
	for i, want := range []string{"Hello alice", "Hello bob", "Hello carol"} {
		if !strings.Contains(calls[i], want) {
			t.Errorf("call %d = %q, want it to contain %q", i, calls[i], want)
		}
	}
	// Collect should have 3 results.
	results, ok := inst.Context["results"].([]any)
	if !ok {
		t.Fatalf("context.results = %T, want []any", inst.Context["results"])
	}
	if len(results) != 3 {
		t.Fatalf("expected 3 results, got %d", len(results))
	}
}

func TestForeachParallel(t *testing.T) {
	def := `
name: foreach-parallel
context:
  items: ["x", "y", "z"]
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: fan
  fan:
    on_enter:
      prompt: "Process {{ .item }}"
      foreach:
        over: "context.items"
        as: item
        parallel: true
        collect: { as: context.out, parse: text }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	r := &echoRunner{}
	e := NewEngine(DefaultConfig(), r)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "foreach-parallel"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)

	if calls := r.Calls(); len(calls) != 3 {
		t.Fatalf("expected 3 runner calls, got %d", len(calls))
	}
	results, ok := inst.Context["out"].([]any)
	if !ok {
		t.Fatalf("context.out = %T, want []any", inst.Context["out"])
	}
	if len(results) != 3 {
		t.Fatalf("expected 3 results, got %d", len(results))
	}
}

func TestForeachFilter(t *testing.T) {
	def := `
name: foreach-filter
context:
  items:
    - {name: "a", kind: "skip"}
    - {name: "b", kind: "do"}
    - {name: "c", kind: "do"}
    - {name: "d", kind: "skip"}
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: filter
  filter:
    on_enter:
      prompt: "Do {{ .item.name }}"
      foreach:
        over: "context.items"
        as: item
        filter: "item.kind == \"do\""
        collect: { as: context.done, parse: text }
    transitions:
      - to: end
  end:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	r := &echoRunner{}
	e := NewEngine(DefaultConfig(), r)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "foreach-filter"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)

	// Only 2 items match the filter.
	if len(r.calls) != 2 {
		t.Fatalf("expected 2 runner calls (filtered), got %d", len(r.calls))
	}
	results, ok := inst.Context["done"].([]any)
	if !ok {
		t.Fatalf("context.done = %T, want []any", inst.Context["done"])
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
}

func TestForeachLimit(t *testing.T) {
	def := `
name: foreach-limit
inputs:
  - name: cap
    type: int
    default: 2
context:
  items:
    - {name: "a", kind: "skip"}
    - {name: "b", kind: "do"}
    - {name: "c", kind: "do"}
    - {name: "d", kind: "do"}
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: fan
  fan:
    on_enter:
      prompt: "Do {{ .item.name }}"
      foreach:
        over: "context.items"
        as: item
        filter: "item.kind == \"do\""
        limit: "inputs.cap"
        collect: { as: context.done, parse: text }
    transitions:
      - to: end
  end:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	r := &echoRunner{}
	e := NewEngine(DefaultConfig(), r)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "foreach-limit"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)

	// 3 items pass the filter; the limit keeps the first 2 (b, c).
	if len(r.calls) != 2 {
		t.Fatalf("expected 2 runner calls (limited), got %d", len(r.calls))
	}
	for i, want := range []string{"Do b", "Do c"} {
		if !strings.Contains(r.calls[i], want) {
			t.Errorf("call %d = %q, want it to contain %q", i, r.calls[i], want)
		}
	}
}

func TestForeachLimitInvalid(t *testing.T) {
	def := `
name: foreach-limit-bad
states:
  start:
    on_enter:
      prompt: "x"
      foreach: { over: "context.items", as: item, limit: "three" }
    transitions:
      - to: end
  end:
    terminal: true
`
	if _, err := Parse([]byte(def)); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("Parse: want a limit validation error, got %v", err)
	}
}

func TestForeachEmptyList(t *testing.T) {
	def := `
name: foreach-empty
context:
  items: []
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: fan
  fan:
    on_enter:
      prompt: "Process {{ .item }}"
      foreach:
        over: "context.items"
        as: item
        collect: { as: context.out, parse: text }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	r := &echoRunner{}
	e := NewEngine(DefaultConfig(), r)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "foreach-empty"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)

	if len(r.calls) != 0 {
		t.Fatalf("expected 0 runner calls for empty list, got %d", len(r.calls))
	}
	results, ok := inst.Context["out"].([]any)
	if !ok {
		t.Fatalf("context.out = %T, want []any", inst.Context["out"])
	}
	if len(results) != 0 {
		t.Fatalf("expected 0 results, got %d", len(results))
	}
}

func TestForeachJSONCollect(t *testing.T) {
	def := `
name: foreach-json
context:
  cards: ["card1", "card2"]
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: triage
  triage:
    on_enter:
      prompt: "Triage {{ .card }}"
      foreach:
        over: "context.cards"
        as: card
        collect: { as: context.triaged, parse: json }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	// Each iteration returns a JSON object with the card name.
	r := &jsonRunner{respond: func(prompt string) string {
		for _, c := range []string{"card1", "card2"} {
			if strings.Contains(prompt, c) {
				return `{"card":"` + c + `","decision":"implement"}`
			}
		}
		return `{}`
	}}
	e := NewEngine(DefaultConfig(), r)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "foreach-json"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)

	results, ok := inst.Context["triaged"].([]any)
	if !ok {
		t.Fatalf("context.triaged = %T, want []any", inst.Context["triaged"])
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	// Each result should be a parsed JSON object (map[string]any).
	for i, r := range results {
		m, ok := r.(map[string]any)
		if !ok {
			t.Fatalf("result %d = %T, want map[string]any", i, r)
		}
		if m["decision"] != "implement" {
			t.Errorf("result %d decision = %v, want implement", i, m["decision"])
		}
	}
}

func TestForeachValidationError(t *testing.T) {
	tests := []struct {
		name string
		def  string
		err  string
	}{
		{"missing over", `
name: bad
states:
  s:
    on_enter:
      prompt: "hi"
      foreach:
        as: item
    transitions: [{to: done}]
  done: {terminal: true}
`, "over is required"},
		{"missing as", `
name: bad
states:
  s:
    on_enter:
      prompt: "hi"
      foreach:
        over: "context.items"
    transitions: [{to: done}]
  done: {terminal: true}
`, "as is required"},
		{"missing prompt", `
name: bad
states:
  s:
    on_enter:
      foreach:
        over: "context.items"
        as: item
    transitions: [{to: done}]
  done: {terminal: true}
`, "prompt is required"},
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

func TestPreamblePrepended(t *testing.T) {
	def := `
name: preamble-test
preamble: |
  POLICY: Be concise. Board: {{ .inputs.board }}.
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: work
  work:
    on_enter:
      prompt: "Do the work."
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if w.Preamble == "" {
		t.Fatal("Preamble should be set")
	}
	r := &echoRunner{}
	e := NewEngine(DefaultConfig(), r)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{
		Name:   "preamble-test",
		Inputs: map[string]any{"board": "turtleSpaces"},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)

	if len(r.calls) != 1 {
		t.Fatalf("expected 1 call, got %d", len(r.calls))
	}
	// The prompt should contain the rendered preamble.
	if !strings.HasPrefix(r.calls[0], "POLICY: Be concise. Board: turtleSpaces.") {
		t.Errorf("prompt = %q, want it to start with the rendered preamble", r.calls[0])
	}
	if !strings.Contains(r.calls[0], "Do the work.") {
		t.Errorf("prompt = %q, want it to contain the original prompt", r.calls[0])
	}
}

func TestSchemaValidation(t *testing.T) {
	def := `
name: schema-test
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: collect
  collect:
    on_enter:
      prompt: "Return JSON"
      capture:
        as: context.result
        parse: json
        schema: ["severity", "summary"]
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	// Runner returns valid JSON with both required fields.
	r := &jsonRunner{respond: func(string) string {
		return `{"severity":"high","summary":"nil deref"}`
	}}
	e := NewEngine(DefaultConfig(), r)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "schema-test"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)

	if inst.Status != StatusSucceeded {
		t.Fatalf("status = %s, want succeeded (valid schema)", inst.Status)
	}
}

func TestSchemaValidationFails(t *testing.T) {
	def := `
name: schema-fail
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: collect
  collect:
    on_enter:
      prompt: "Return JSON"
      capture:
        as: context.result
        parse: json
        schema: ["severity", "summary"]
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	// Runner returns JSON missing the "summary" field.
	r := &jsonRunner{respond: func(string) string {
		return `{"severity":"high"}`
	}}
	e := NewEngine(DefaultConfig(), r)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "schema-fail"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)

	if inst.Status != StatusFailed {
		t.Fatalf("status = %s, want failed (missing required field)", inst.Status)
	}
	if !strings.Contains(inst.Error, "missing required field") {
		t.Errorf("error = %q, want it to mention missing required field", inst.Error)
	}
	if !strings.Contains(inst.Error, "summary") {
		t.Errorf("error = %q, want it to mention the missing field name", inst.Error)
	}
}
func TestTemplateDefaultFunc(t *testing.T) {
	def := `
name: default-func-test
states:
  start:
    on_enter:
      prompt: |
        Plan: {{ .inputs.plan | default "(derive a plan)" }}
        Nil: {{ .inputs.missing | default "fallback" }}
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	r := &echoRunner{}
	e := NewEngine(DefaultConfig(), r)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{
		Name:   "default-func-test",
		Inputs: map[string]any{"plan": "the actual plan"},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)

	if inst.Status != StatusSucceeded {
		t.Fatalf("status = %s, want succeeded", inst.Status)
	}
	// The echoRunner returns the first non-empty line of the prompt.
	// With plan set, it should echo "Plan: the actual plan".
	prompt := r.calls[0]
	if !strings.Contains(prompt, "Plan: the actual plan") {
		t.Errorf("prompt should contain the provided plan, got: %s", prompt)
	}
	if !strings.Contains(prompt, "Nil: fallback") {
		t.Errorf("prompt should use default for missing key, got: %s", prompt)
	}
}

func TestTemplateContainsFunc(t *testing.T) {
	def := `
name: contains-func-test
context:
  cards:
    - {title: "add help for newturtle", labels: ["help"]}
    - {title: "fix shader glow", labels: ["shader"]}
states:
  start:
    on_enter: { tool: noop }
    transitions:
      - to: triage
  triage:
    on_enter:
      prompt: |
        Card: {{ .card.title }}
        {{ if contains .card.labels "help" }}HAS_HELP_RULE{{ end }}
        {{ if contains .card.title "shader" }}HAS_SHADER{{ end }}
      foreach:
        over: "context.cards"
        as: card
        parallel: false
        collect: { as: context.out, parse: text }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	r := &echoRunner{}
	e := NewEngine(DefaultConfig(), r)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{Name: "contains-func-test"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForStatus(t, e, inst.ID, 5*time.Second)

	if len(r.calls) != 2 {
		t.Fatalf("expected 2 calls, got %d", len(r.calls))
	}
	// First card: help label → HAS_HELP_RULE, no shader in title.
	if !strings.Contains(r.calls[0], "HAS_HELP_RULE") {
		t.Errorf("card 0 prompt should contain HAS_HELP_RULE, got: %s", r.calls[0])
	}
	if strings.Contains(r.calls[0], "HAS_SHADER") {
		t.Errorf("card 0 prompt should NOT contain HAS_SHADER, got: %s", r.calls[0])
	}
	// Second card: shader in title → HAS_SHADER, no help label.
	if !strings.Contains(r.calls[1], "HAS_SHADER") {
		t.Errorf("card 1 prompt should contain HAS_SHADER, got: %s", r.calls[1])
	}
	if strings.Contains(r.calls[1], "HAS_HELP_RULE") {
		t.Errorf("card 1 prompt should NOT contain HAS_HELP_RULE, got: %s", r.calls[1])
	}
}
// recordingNotifier is a test Notifier that records each Enqueue call.
type recordingNotifier struct {
	mu       sync.Mutex
	delivers []struct{ sessionID, prompt string }
}

func (n *recordingNotifier) Enqueue(_ context.Context, sessionID, prompt string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.delivers = append(n.delivers, struct{ sessionID, prompt string }{sessionID, prompt})
	return nil
}

func (n *recordingNotifier) count() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.delivers)
}

func (n *recordingNotifier) last() (string, string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.delivers) == 0 {
		return "", ""
	}
	d := n.delivers[len(n.delivers)-1]
	return d.sessionID, d.prompt
}

// TestNotifierFiredOnCompletion verifies that the engine delivers a
// completion notification to the parent session when a workflow reaches a
// terminal state. The notification carries the parent sessionID and a
// self-contained prompt the model can act on without prior context.
func TestNotifierFiredOnCompletion(t *testing.T) {
	def := `
name: notify-ok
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
	nt := &recordingNotifier{}
	e := NewEngine(DefaultConfig(), &mockRunner{fallback: "ok"})
	e.SetNotifier(nt)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{
		Name:      "notify-ok",
		SessionID: "parent-sess-1",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	final := waitForStatus(t, e, inst.ID, 2*time.Second)
	if final.Status != StatusSucceeded {
		t.Fatalf("status = %s, want succeeded", final.Status)
	}
	// The engine should have delivered exactly one notification (on terminal).
	if got := nt.count(); got != 1 {
		t.Fatalf("notifier delivers = %d, want 1", got)
	}
	sid, prompt := nt.last()
	if sid != "parent-sess-1" {
		t.Errorf("notifier sessionID = %q, want parent-sess-1", sid)
	}
	if !strings.Contains(prompt, inst.ID) {
		t.Errorf("notifier prompt should contain the instance id %q, got: %s", inst.ID, prompt)
	}
	if !strings.Contains(prompt, string(StatusSucceeded)) {
		t.Errorf("notifier prompt should contain the status %q, got: %s", StatusSucceeded, prompt)
	}
}

// TestNotifierFiredOnFailure verifies a notification is delivered when a
// workflow step fails (runAction returns an error), carrying the error text.
func TestNotifierFiredOnFailure(t *testing.T) {
	def := `
name: notify-fail
states:
  start:
    on_enter:
      prompt: "do something"
      capture: { as: context.out, parse: json, schema: [x] }
    transitions:
      - to: done
  done:
    terminal: true
`
	w, err := Parse([]byte(def))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	// Runner returns prose that can't satisfy the JSON schema → runAction fails.
	nt := &recordingNotifier{}
	e := NewEngine(DefaultConfig(), &mockRunner{fallback: "not json"})
	e.SetNotifier(nt)
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{
		Name:      "notify-fail",
		SessionID: "parent-sess-2",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	final := waitForStatus(t, e, inst.ID, 2*time.Second)
	if final.Status != StatusFailed {
		t.Fatalf("status = %s, want failed", final.Status)
	}
	if got := nt.count(); got != 1 {
		t.Fatalf("notifier delivers = %d, want 1", got)
	}
	sid, prompt := nt.last()
	if sid != "parent-sess-2" {
		t.Errorf("notifier sessionID = %q, want parent-sess-2", sid)
	}
	if !strings.Contains(prompt, string(StatusFailed)) {
		t.Errorf("notifier prompt should contain the status %q, got: %s", StatusFailed, prompt)
	}
}

// TestNotifierNotConfigured verifies that when no notifier is set, the engine
// completes normally without attempting delivery (no panic, no goroutine leak).
func TestNotifierNotConfigured(t *testing.T) {
	def := `
name: notify-none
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
	e := NewEngine(DefaultConfig(), &mockRunner{fallback: "ok"})
	// No SetNotifier — notifications disabled.
	e.Register(w)

	inst, err := e.Start(context.Background(), StartArgs{
		Name:      "notify-none",
		SessionID: "parent-sess-3",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	final := waitForStatus(t, e, inst.ID, 2*time.Second)
	if final.Status != StatusSucceeded {
		t.Fatalf("status = %s, want succeeded", final.Status)
	}
}