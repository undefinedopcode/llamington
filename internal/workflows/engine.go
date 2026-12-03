// Package workflows — the in-memory runtime engine and instance model.
//
// The Engine holds a catalog of parsed Workflow definitions and runs instances.
// Each instance carries a mutable context bag that flows between states. The
// step loop: enter state → run on_enter action → (gate, Phase 3) → evaluate
// transitions in order → pick first matching target → repeat until terminal.
//
// Step execution reuses the in-process session stack through the StepRunner
// interface, a narrow seam defined here (not bridge.SubagentRunner) so this
// package never imports internal/bridge — the bridge provides an adapter. This
// keeps the dependency graph acyclic: bridge imports workflows (for tool
// builders); workflows imports agent only for the Tool type used by the
// compile-time kind wiring elsewhere.
package workflows

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/agent"
)

// Status is the lifecycle state of a workflow instance.
type Status string

const (
	StatusRunning   Status = "running"
	StatusSucceeded Status = "succeeded"
	StatusFailed    Status = "failed"
	StatusCancelled Status = "cancelled"
	StatusPaused    Status = "paused" // reached a gate unattended (Phase 3)
)

// ErrConcurrencyLimit is returned by Start when admitting the instance would
// exceed either the workflow's own MaxConcurrent cap or the engine-wide
// Config.MaxConcurrent cap. Start never queues — the caller (a model calling
// workflow_start, or a rescheduled re-run firing from cron) is told the run was
// refused so it can retry later or cancel the in-flight instance instead.
// Callers match it with errors.Is.
var ErrConcurrencyLimit = errors.New("workflow concurrency limit reached")

// StepLog records one completed state visit in an instance's history.
type StepLog struct {
	State   string    `json:"state"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended"`
	// Captured is the raw output of the state's action: the assistant text
	// of a prompt step, or a foreach step's per-item summary. It is kept
	// verbatim, and kept when the step failed, so a viewer can show what
	// the agent actually said rather than only what was parsed into the
	// context bag. (It is not the context key written — see Capture.As
	// on the state's action for that.)
	Captured  string `json:"captured,omitempty"`
	NextState string `json:"nextState,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Instance is one run of a Workflow. In Phase 1 instances live only in memory;
// persistence (Phase 2) serializes this struct to JSON on disk.
type Instance struct {
	ID           string         `json:"id"`
	Definition   string         `json:"definition"`
	Status       Status         `json:"status"`
	CurrentState string         `json:"currentState"`
	Context      map[string]any `json:"context"`
	Inputs       map[string]any `json:"inputs"`
	History      []StepLog      `json:"history"`
	CreatedAt    time.Time      `json:"createdAt"`
	UpdatedAt    time.Time      `json:"updatedAt"`
	Error        string         `json:"error,omitempty"`

	// cancel is closed by Cancel to signal the step loop to stop.
	cancel chan struct{}

	// sessionID is the parent session that started this instance, used to
	// route completion notifications. Empty when no notifier is configured.
	sessionID string
	// notifier delivers a completion/failure/cancel message to the parent
	// session. nil = no notifications (run() skips the notify step).
	notifier Notifier

	// cwd is the project working directory for child sessions (from StartArgs),
	// carried through to reschedule requests so a scheduled re-run inherits it.
	cwd string
}

// Summary is the listing view of an instance.
type Summary struct {
	ID           string    `json:"id"`
	Definition   string    `json:"definition"`
	Status       Status    `json:"status"`
	CurrentState string    `json:"currentState"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// StartArgs holds parameters for Engine.Start.
type StartArgs struct {
	Name   string
	Inputs map[string]any
	CWD    string // working directory for child sessions

	// SessionID is the parent session that started this workflow. When a
	// Notifier is set (on the engine or below), it receives a best-effort
	// notification when the instance completes, fails, or is cancelled, so the
	// parent model doesn't have to poll. Empty = no notifications for this
	// instance.
	SessionID string

	// Notifier overrides the engine-wide Notifier for this instance. nil =
	// fall back to the engine's Notifier (set via SetNotifier). Explicit nil
	// does NOT disable notifications; pass a no-op Notifier to silence.
	Notifier Notifier
}

// StepRunner runs one agent prompt in a child session and returns the result.
// The bridge provides an adapter from bridge.SubagentRunner; defining the
// interface here keeps workflows from importing internal/bridge.
type StepRunner interface {
	Run(ctx context.Context, req StepRequest) (*StepResult, error)
}

// Notifier delivers an asynchronous message to the parent session that started
// a workflow instance, so the parent model learns the workflow transitioned or
// completed without polling workflow_status. The concrete adapter closes over
// core.Engine.EnqueueCronPrompt; defining the interface here keeps workflows
// free of core/bridge imports, mirroring StepRunner.
//
// Enqueue is best-effort: if the parent session is gone or the host is shutting
// down, the implementation logs and drops. It must be safe to call from the
// workflow engine's step-loop goroutine.
type Notifier interface {
	Enqueue(ctx context.Context, sessionID, prompt string) error
}

// NotifierFunc is a func adapter for Notifier.
type NotifierFunc func(ctx context.Context, sessionID, prompt string) error

// Enqueue implements Notifier.
func (f NotifierFunc) Enqueue(ctx context.Context, sessionID, prompt string) error {
	return f(ctx, sessionID, prompt)
}

// RescheduleRequest describes a scheduled re-run of a workflow that a finished
// instance asked for via its Reschedules rules. It carries everything the
// cron-backed implementation needs to fire a fresh run later: the workflow name,
// input overrides, the rendered schedule string, the CWD for the child
// sessions, and the session that should receive the restart when it fires.
type RescheduleRequest struct {
	// Definition is the workflow name to restart.
	Definition string

	// Inputs overrides for the next run (resolved against definition defaults).
	Inputs map[string]any

	// Schedule is the rendered cron schedule (Go duration or 5-field crontab)
	// the next run should happen after.
	Schedule string

	// CWD is the project working directory child sessions use.
	CWD string

	// SessionID is the session that ran this workflow; the fired restart is
	// routed to it so the restart runs as a full turn in that session's
	// context (or starts the workflow directly).
	SessionID string
}

// Rescheduler schedules a future re-run of a workflow. The engine defines the
// seam here (mirroring StepRunner and Notifier) so this package stays free of
// cron/core imports; the composition root supplies a real implementation that
// creates a one-shot cron entry carrying a restart directive. It must be safe
// to call from the workflow engine's step-loop goroutine.
type Rescheduler interface {
	// Reschedule schedules a fresh run of req.Definition to start after
	// req.Schedule. Best-effort: a nil scheduler is a no-op (no reschedule).
	Reschedule(ctx context.Context, req RescheduleRequest) error
}

// ReschedulerFunc is a func adapter for Rescheduler.
type ReschedulerFunc func(ctx context.Context, req RescheduleRequest) error

// Reschedule implements Rescheduler.
func (f ReschedulerFunc) Reschedule(ctx context.Context, req RescheduleRequest) error {
	return f(ctx, req)
}

// StepRequest is the workflows-side description of one state action prompt.
type StepRequest struct {
	Prompt        string
	CWD           string
	AllowedTools  []string
	SubagentDepth int

	// Skills are loaded into the child session before the prompt runs.
	Skills []string

	// Model overrides the child session model (name from config.Models).
	// Empty = server default.
	Model string

	// MCPServers wires additional MCP tool servers into the child session.
	// nil = config default applies; empty slice = suppress config servers.
	MCPServers []acp.MCPServer

	// MaxTurns caps the child session's agent loop. 0 = server default.
	MaxTurns int

	// SystemPrompt, when non-empty, overrides the child's default system prompt.
	SystemPrompt string

	// ExtraTools are in-process tool closures (agent.Tool with Handler funcs)
	// injected by the engine into the child session's tool surface. They bypass
	// the AllowedTools filter (appended after it by SetupSession) and are used
	// to give the step's agent a submit_result validation tool. Nil = none.
	// These can't cross the JSON-RPC boundary; the bridge's SubagentRunner
	// registers them in a process-local map and passes a tag through the
	// session creation path.
	ExtraTools []agent.Tool
}

// StepResult is the outcome of a step action prompt.
type StepResult struct {
	StopReason    string
	AssistantText string
	Error         string

	// CapturedResult holds the validated structured result when the agent
	// called submit_result during its turn. When non-nil, the engine writes
	// this directly to the context bag instead of parsing AssistantText.
	// This shifts validation from post-hoc (fail the step) to in-loop (the
	// tool returned an error the agent could self-correct on).
	CapturedResult any
}

// Config holds workflow engine configuration.
type Config struct {
	// Enabled controls whether the engine is active.
	Enabled bool `json:"enabled" yaml:"enabled"`

	// Dir overrides the on-disk root for workflow definitions (global). When
	// empty, definitions load from ~/.llamington/workflows/. (Phase 1 loads
	// definitions at Open time; instance persistence lands in Phase 2.)
	Dir string `json:"dir,omitempty" yaml:"dir"`

	// MaxConcurrent caps the number of simultaneously running instances across
	// all definitions. 0 = use the default (8); negative = no engine-wide cap.
	// A workflow definition can additionally cap its own runs with
	// max_concurrent (see Workflow.MaxConcurrent); the stricter of the two wins.
	MaxConcurrent int `json:"maxConcurrent,omitempty" yaml:"maxConcurrent"`
}

// DefaultConfig returns sensible defaults for the workflow engine.
func DefaultConfig() Config {
	return Config{Enabled: true, MaxConcurrent: 8}
}

// Engine is the workflow runtime. It holds a catalog of definitions and a set
// of live instances. It is safe for concurrent use. A single shared instance
// is injected into each engine (see core.Engine.SetWorkflowStore) so workflows
// are visible process-wide.
type Engine struct {
	config   Config
	runner   StepRunner
	notifier Notifier         // optional; when set, Engine.Start stamps it onto each instance
	resched  Rescheduler      // optional; when set, terminal completion may schedule a future run
	now      func() time.Time // injectable clock for tests

	mu        sync.Mutex
	defs      map[string]*Workflow
	instances map[string]*Instance
	// running counts live (started, not yet finished) instances per definition
	// name, and runningTotal their sum. They back the concurrency caps: a
	// counter guarded by mu is authoritative in a way Instance.Status is not,
	// since the step loop mutates Status from its own goroutine. A slot is
	// taken in Start and released by run's defer, so every terminal path —
	// success, failure, cancellation — gives it back.
	running      map[string]int
	runningTotal int
	localDir     string // project-scoped definitions dir; empty until Open
	globalDir    string
	enabled      bool
	loadErr      error
}

// NewEngine constructs a workflow engine. runner may be nil — Start will fail
// on prompt actions but noop actions and listing still work. Open loads
// definitions from disk. Use SetStepRunner to wire the runner after
// construction (e.g. when the runner is constructed after the engine).
func NewEngine(config Config, runner StepRunner) *Engine {
	return &Engine{
		config:    config,
		runner:    runner,
		now:       time.Now,
		defs:      make(map[string]*Workflow),
		instances: make(map[string]*Instance),
		running:   make(map[string]int),
		enabled:   config.Enabled,
	}
}

// Open initializes the engine against a project directory, loading workflow
// definitions from project-local and global locations. It is idempotent (a
// no-op when already open for an equivalent dir) and never panics — a failure
// disables the engine and records a load error, mirroring artifacts.Manager.
func (e *Engine) Open(ctx context.Context, projectDir string) error {
	if !e.enabled {
		return nil
	}
	globalRoot := e.config.Dir
	if globalRoot == "" {
		home, err := userHomeDir()
		if err != nil {
			home = osTempDir()
		}
		globalRoot = joinPath(home, ".llamington", "workflows")
	}
	e.globalDir = globalRoot
	if projectDir != "" {
		e.localDir = joinPath(projectDir, ".llamington", "workflows")
	}
	// Load global definitions first, then project-local so local definitions
	// override on name collision.
	defs, err := LoadDir(e.globalDir)
	if err != nil {
		slog.Warn("workflow global load failed", "error", err)
	}
	e.mu.Lock()
	e.defs = defs
	e.mu.Unlock()
	if e.localDir != "" {
		local, err := LoadDir(e.localDir)
		if err != nil {
			slog.Warn("workflow project load failed", "dir", e.localDir, "error", err)
		} else {
			e.mu.Lock()
			for name, w := range local {
				e.defs[name] = w
			}
			e.mu.Unlock()
		}
	}
	return nil
}

// Enabled reports whether the engine is usable.
func (e *Engine) Enabled() bool { return e.enabled }

// Diagnostic returns a short diagnostic string (used by the bridge for
// debug logging). Named Diagnostic rather than Status to avoid clashing with
// the Status(ctx, id) instance-lookup method.
func (e *Engine) Diagnostic() string {
	if !e.enabled {
		return "disabled"
	}
	if e.loadErr != nil {
		return "error: " + e.loadErr.Error()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return fmt.Sprintf("%d definition(s), %d instance(s), %d running", len(e.defs), len(e.instances), e.runningTotal)
}

// Definitions returns the catalog of loaded workflow definitions (sorted by
// name). Used by List and tests.
func (e *Engine) Definitions() []*Workflow {
	e.mu.Lock()
	defer e.mu.Unlock()
	names := make([]string, 0, len(e.defs))
	for n := range e.defs {
		names = append(names, n)
	}
	sortStrings(names)
	out := make([]*Workflow, 0, len(names))
	for _, n := range names {
		out = append(out, e.defs[n])
	}
	return out
}

// Register adds or replaces a workflow definition in the in-memory catalog.
// Used by tests and (Phase 2+) by a workflow.create tool.
func (e *Engine) Register(w *Workflow) {
	if w == nil || w.Name == "" {
		return
	}
	e.mu.Lock()
	e.defs[w.Name] = w
	e.mu.Unlock()
}

// SetStepRunner sets the step runner used to execute prompt-action states.
// Call after construction when the runner is built later (e.g. the bridge
// adapter is created after the engine in the composition root). Pass nil to
// disable prompt actions (noop/router workflows still work).
func (e *Engine) SetStepRunner(r StepRunner) { e.runner = r }

// SetNotifier sets the notifier used to deliver asynchronous workflow
// completion/transition messages to the parent session. When non-nil, it is
// stamped onto every instance started by this engine (unless StartArgs
// overrides it). Call before any Start. Pass nil to disable notifications
// (the model must then poll workflow_status).
func (e *Engine) SetNotifier(n Notifier) { e.notifier = n }

// SetRescheduler sets the rescheduler used to schedule a future run of a
// workflow when it terminates with a matching Reschedules rule. When nil,
// workflow reschedules are a no-op (the workflow still completes normally).
// Call before any Start. Safe to leave unset — a workflow without a
// Reschedules block never consults it.
func (e *Engine) SetRescheduler(r Rescheduler) { e.resched = r }

// Start begins a new instance of the named workflow. It resolves inputs against
// the definition defaults, seeds the context bag, and launches the step loop
// in a background goroutine. Returns the instance id immediately.
func (e *Engine) Start(ctx context.Context, args StartArgs) (*Instance, error) {
	if !e.enabled {
		return nil, fmt.Errorf("workflows not enabled")
	}
	e.mu.Lock()
	def, ok := e.defs[args.Name]
	if !ok {
		e.mu.Unlock()
		return nil, fmt.Errorf("workflow %q not found", args.Name)
	}
	e.mu.Unlock()

	// Resolve inputs: caller values override definition defaults.
	inputs := make(map[string]any)
	for _, in := range def.Inputs {
		inputs[in.Name] = in.Default
	}
	for k, v := range args.Inputs {
		inputs[k] = v
	}

	// Seed context bag from the definition's context block (deep-ish copy:
	// top-level map; values are JSON-round-trippable from YAML).
	contextBag := make(map[string]any)
	for k, v := range def.Context {
		contextBag[k] = v
	}

	inst := &Instance{
		ID:           newID(),
		Definition:   def.Name,
		Status:       StatusRunning,
		CurrentState: def.StartState,
		Context:      contextBag,
		Inputs:       inputs,
		History:      []StepLog{},
		CreatedAt:    e.now(),
		UpdatedAt:    e.now(),
		cancel:       make(chan struct{}),
	}
	inst.cwd = args.CWD
	// Resolve the notifier: per-Start override wins, else engine-wide. nil =
	// fall back to the engine's Notifier (set via SetNotifier). Explicit nil
	// does NOT disable notifications; pass a no-op Notifier to silence.
	// The sessionID is stamped unconditionally: a notifier uses it to route
	// completion messages, and a reschedule rule uses it (independent of any
	// notifier) to route the scheduled re-run back to the owning session.
	notifier := args.Notifier
	if notifier == nil {
		notifier = e.notifier
	}
	if notifier != nil {
		inst.notifier = notifier
	}
	inst.sessionID = args.SessionID
	// Admission and registration share one critical section so two concurrent
	// Starts can't both see a free slot and both take it.
	e.mu.Lock()
	if err := e.admitLocked(def); err != nil {
		e.mu.Unlock()
		return nil, err
	}
	e.instances[inst.ID] = inst
	e.running[def.Name]++
	e.runningTotal++
	e.mu.Unlock()

	go e.run(context.Background(), def, inst, args.CWD)
	return inst, nil
}

// admitLocked reports whether a new instance of def may start, given the
// workflow's own cap and the engine-wide cap. The caller must hold e.mu.
// Returns an ErrConcurrencyLimit-wrapped error naming the cap that refused the
// run, so the message a model sees says what to do about it.
func (e *Engine) admitLocked(def *Workflow) error {
	if limit := def.MaxConcurrent; limit > 0 && e.running[def.Name] >= limit {
		return fmt.Errorf("%w: workflow %q allows %d concurrent run(s) and %d %s already running; wait for it to finish or cancel it (workflow_list to find the instance, workflow_cancel to stop it)",
			ErrConcurrencyLimit, def.Name, limit, e.running[def.Name], isAre(e.running[def.Name]))
	}
	if limit := e.maxConcurrent(); limit > 0 && e.runningTotal >= limit {
		return fmt.Errorf("%w: the workflow engine allows %d concurrent instance(s) across all workflows and %d %s already running; wait for one to finish or cancel one (workflow_list / workflow_cancel)",
			ErrConcurrencyLimit, limit, e.runningTotal, isAre(e.runningTotal))
	}
	return nil
}

// maxConcurrent resolves the engine-wide cap. 0 (unset) falls back to the
// default; a negative value means "no engine-wide cap", leaving only
// per-workflow limits.
func (e *Engine) maxConcurrent() int {
	switch {
	case e.config.MaxConcurrent > 0:
		return e.config.MaxConcurrent
	case e.config.MaxConcurrent < 0:
		return 0
	default:
		return DefaultConfig().MaxConcurrent
	}
}

// releaseSlot returns the concurrency slot a finished instance held. It is
// deferred once per run so every exit path releases exactly one slot. Note that
// cancellation is only observed between states, so a cancelled instance keeps
// its slot until its in-flight step returns.
func (e *Engine) releaseSlot(definition string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if n := e.running[definition]; n > 1 {
		e.running[definition] = n - 1
	} else {
		delete(e.running, definition)
	}
	if e.runningTotal > 0 {
		e.runningTotal--
	}
}

// Running reports how many instances of the named workflow are currently
// running (started and not yet finished). Pass an empty name for the total
// across all definitions.
func (e *Engine) Running(definition string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	if definition == "" {
		return e.runningTotal
	}
	return e.running[definition]
}

func isAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// run is the per-instance step loop. It runs to terminal, failure, or
// cancellation. Each state's action result is captured into the context bag
// and a checkpoint (history append + status update) is recorded before
// evaluating transitions.
func (e *Engine) run(ctx context.Context, def *Workflow, inst *Instance, cwd string) {
	defer e.persist(inst)
	defer e.releaseSlot(inst.Definition)
	for {
		// Check for cancellation between states.
		select {
		case <-inst.cancel:
			inst.Status = StatusCancelled
			e.persist(inst)
			e.notify(inst)
			return
		default:
		}

		state, ok := def.States[inst.CurrentState]
		if !ok {
			inst.Status = StatusFailed
			inst.Error = fmt.Sprintf("unknown state %q", inst.CurrentState)
			e.persist(inst)
			e.notify(inst)
			e.maybeReschedule(def, inst)
			return
		}

		if state.Terminal {
			inst.Status = StatusSucceeded
			e.persist(inst)
			e.notify(inst)
			e.maybeReschedule(def, inst)
			return
		}

		step := StepLog{State: inst.CurrentState, Started: e.now()}

		// Run the on_enter action.
		nextState, rawOutput, err := e.runAction(ctx, def, inst, state, cwd)
		step.Ended = e.now()
		if err != nil {
			step.Captured = rawOutput
			step.Error = err.Error()
			inst.History = append(inst.History, step)
			inst.Status = StatusFailed
			inst.Error = err.Error()
			e.persist(inst)
			e.notify(inst)
			e.maybeReschedule(def, inst)
			return
		}
		step.Captured = rawOutput
		step.NextState = nextState
		inst.History = append(inst.History, step)
		e.persist(inst)

		inst.CurrentState = nextState
		e.persist(inst)
	}
}

// notify delivers a best-effort completion/failure/cancel message to the parent
// session that started this instance. It is a no-op when inst.notifier is nil
// (no notifier configured) or inst.sessionID is empty. Errors are logged and
// dropped — the workflow has already reached a terminal state and must not
// block on delivery. The prompt is self-contained: a fired turn has no access
// to the user's current attention, so it spells out the instance id, final
// state, and status.
func (e *Engine) notify(inst *Instance) {
	if inst.notifier == nil || inst.sessionID == "" {
		return
	}
	prompt := fmt.Sprintf(
		"[Workflow notification] Workflow %q (instance id=%s) finished with status %s. "+
			"Final state: %s. "+
			"If this workflow produced an outcome you need to act on, call workflow_status with id=%s for the full history and captured context.",
		inst.Definition, inst.ID, inst.Status, inst.CurrentState, inst.ID)
	if inst.Error != "" {
		prompt += " Error: " + inst.Error
	}
	if err := inst.notifier.Enqueue(context.Background(), inst.sessionID, prompt); err != nil {
		slog.Warn("workflow notify failed", "instance", inst.ID, "session", inst.sessionID, "error", err)
	}
}

// maybeReschedule evaluates the workflow's Reschedules rules at terminal
// completion (success or failure) and, if a rule matches and a Rescheduler is
// configured, schedules a fresh run of the workflow after the rendered delay.
// Cancelled instances never reach here. It is best-effort: a nil scheduler or
// any scheduling error is logged and dropped — the workflow has already
// finished and must not block on it. Reschedule does not block the parent's
// completion path.
func (e *Engine) maybeReschedule(def *Workflow, inst *Instance) {
	if len(def.Reschedules) == 0 || e.resched == nil {
		return
	}
	// The first matching rule wins, mirroring transition evaluation.
	var chosen *Reschedule
	for i := range def.Reschedules {
		r := &def.Reschedules[i]
		if r.When == "" {
			chosen = r
			break
		}
		matched, err := evalCondition(r.When, inst.Context, inst.Inputs)
		if err != nil {
			slog.Warn("workflow reschedule when-condition error",
				"instance", inst.ID, "workflow", def.Name, "when", r.When, "error", err)
			continue // skip a broken rule, keep evaluating the rest
		}
		if matched {
			chosen = r
			break
		}
	}
	if chosen == nil {
		return
	}
	schedule, err := renderTemplate(chosen.Schedule, inst, nil)
	if err != nil {
		slog.Warn("workflow reschedule: render schedule failed",
			"instance", inst.ID, "workflow", def.Name, "error", err)
		return
	}
	if strings.TrimSpace(schedule) == "" {
		slog.Warn("workflow reschedule: rendered schedule is empty", "instance", inst.ID, "workflow", def.Name)
		return
	}
	req := RescheduleRequest{
		Definition: def.Name,
		Inputs:     chosen.Inputs,
		Schedule:   strings.TrimSpace(schedule),
		CWD:        inst.cwd,
		SessionID:  inst.sessionID,
	}
	if err := e.resched.Reschedule(context.Background(), req); err != nil {
		slog.Warn("workflow reschedule failed",
			"instance", inst.ID, "workflow", def.Name, "schedule", schedule, "error", err)
		return
	}
	slog.Info("workflow scheduled a re-run",
		"instance", inst.ID, "workflow", def.Name, "schedule", schedule)
}

// runAction executes a state's on_enter action and returns the next state name
// (by evaluating transitions) plus the raw assistant text from a prompt action
// (empty for noop). For prompt actions it renders the prompt template, runs the
// StepRunner, and captures the result into the context.
func (e *Engine) runAction(ctx context.Context, def *Workflow, inst *Instance, state State, cwd string) (string, string, error) {
	switch state.OnEnter.Kind {
	case ActionNoop:
		// No action — fall through to transition evaluation.
	case ActionPrompt:
		if e.runner == nil {
			return "", "", fmt.Errorf("state %q has a prompt action but no step runner is configured", inst.CurrentState)
		}
		rendered, err := renderTemplate(state.OnEnter.Prompt, inst, nil)
		if err != nil {
			return "", "", fmt.Errorf("render prompt: %w", err)
		}
		rendered, err = e.prependPreamble(def, inst, rendered)
		if err != nil {
			return "", "", fmt.Errorf("render preamble: %w", err)
		}
		// Build the submit_result tool when the step has a JSON capture with
		// a schema. The tool validates the agent's structured output inside
		// its own turn — a validation failure becomes a tool error the agent
		// can self-correct on, instead of a post-hoc step failure.
		slot := &resultSlot{}
		extraTools := extraToolsForCapture(state.OnEnter.Capture, slot)
		if len(extraTools) > 0 {
			rendered = appendSubmitPrompt(rendered, state.OnEnter.Capture.Schema)
		}
		effModel, merr := e.effectiveModel(inst, state.OnEnter, nil)
		if merr != nil {
			return "", "", merr
		}
		res, err := e.runner.Run(ctx, StepRequest{
			Prompt:        rendered,
			CWD:           cwd,
			AllowedTools:  state.OnEnter.ToolsAllowed,
			Skills:        state.OnEnter.Skills,
			SubagentDepth: 1, // workflow steps run as depth-1 subagents
			Model:         effModel,
			MCPServers:    effectiveMCPServers(def, state.OnEnter.MCPServers),
			MaxTurns:      state.OnEnter.MaxTurns,
			SystemPrompt:  state.OnEnter.SystemPrompt,
			ExtraTools:    extraTools,
		})
		if err != nil {
			return "", "", fmt.Errorf("step runner: %w", err)
		}
		if res.Error != "" {
			return "", res.AssistantText, fmt.Errorf("step failed: %s", res.Error)
		}
		// Capture into the context bag if a capture spec is present.
		if cap := state.OnEnter.Capture; cap != nil && cap.As != "" {
			if captured := slot.get(); captured != nil {
				// Agent called submit_result — already validated. Write directly.
				key := strings.TrimPrefix(cap.As, "context.")
				inst.Context[key] = captured
			} else {
				// Fallback: parse AssistantText (legacy path).
				if err := setContextPath(inst.Context, cap.As, res.AssistantText, cap.Parse, cap.Schema); err != nil {
					// The agent neither called submit_result nor returned parseable
					// JSON. Try one nudge: re-run the session with a short reminder
					// that it MUST call submit_result. This catches models that do
					// all the work but forget the tool at the end. The nudge reuses
					// the same slot, so a successful call writes to the same slot.
					captured2, ok := e.nudgeSubmitResult(ctx, def, inst, state, cwd, extraTools, slot, res.AssistantText)
					if ok {
						key := strings.TrimPrefix(cap.As, "context.")
						inst.Context[key] = captured2
					} else {
						return "", res.AssistantText, fmt.Errorf("capture %s: %w", cap.As, err)
					}
				}
			}
		}
		next, err := e.evalTransitions(def, inst, state.Transitions)
		if err != nil {
			return "", res.AssistantText, err
		}
		return next, res.AssistantText, nil

	case ActionForeach:
		next, raw, err := e.runForeach(ctx, def, inst, state, cwd)
		if err != nil {
			return "", raw, err
		}
		return next, raw, nil

	default:
		return "", "", fmt.Errorf("state %q has unsupported action kind %q", inst.CurrentState, state.OnEnter.Kind)
	}

	// Evaluate transitions in order; first match wins.
	next, err := e.evalTransitions(def, inst, state.Transitions)
	if err != nil {
		return "", "", err
	}
	return next, "", nil
}

// nudgeSubmitResult re-runs the step's agent with a short reminder to call
// submit_result, after the main run completed without calling the tool and the
// fallback text parse also failed. It reuses the same extraTools (same slot),
// so a successful submit_result call writes to the same slot the caller reads.
// Returns (captured, true) if the nudge succeeded, (nil, false) otherwise.
// The nudge is a fresh session — the agent has no prior context, so the prompt
// is a direct imperative to call the tool with its result.
func (e *Engine) nudgeSubmitResult(ctx context.Context, def *Workflow, inst *Instance, state State, cwd string, extraTools []agent.Tool, slot *resultSlot, prevOutput string) (any, bool) {
	if len(extraTools) == 0 || state.OnEnter.Capture == nil {
		return nil, false
	}
	slog.Warn("workflow step capture failed, nudging agent to call submit_result",
		"state", inst.CurrentState, "instance", inst.ID)
	nudge := "Your previous turn did not call the submit_result tool and did not " +
		"return parseable JSON. Below is your previous output. Extract the result " +
		"from it and call submit_result with a JSON object.\n\n" +
		fmt.Sprintf("Required fields: %v.\n\n", state.OnEnter.Capture.Schema) +
		"Call the submit_result tool — do NOT return the JSON as text.\n\n" +
		"--- Previous output ---\n" + prevOutput + "\n--- End previous output ---"
	// The nudge is a fresh session — the agent has no prior context, so the prompt
	// is a direct imperative to call the tool with its result.
	effModel, merr := e.effectiveModel(inst, state.OnEnter, nil)
	if merr != nil {
		return nil, false
	}
	res, err := e.runner.Run(ctx, StepRequest{
		Prompt:        nudge,
		CWD:           cwd,
		AllowedTools:  state.OnEnter.ToolsAllowed,
		Skills:        state.OnEnter.Skills,
		SubagentDepth: 1,
		Model:         effModel,
		MCPServers:    effectiveMCPServers(def, state.OnEnter.MCPServers),
		MaxTurns:      10, // short — just needs to extract and call the tool
		SystemPrompt:  state.OnEnter.SystemPrompt,
		ExtraTools:    extraTools,
	})
	if err != nil || res.Error != "" {
		return nil, false
	}
	if captured := slot.get(); captured != nil {
		return captured, true
	}
	return nil, false
}

// effectiveMCPServers returns the MCP server list for a step. A step-level
// list (even empty) overrides the workflow-level default. When both are nil,
// the config default applies downstream.
func effectiveMCPServers(def *Workflow, stepServers []acp.MCPServer) []acp.MCPServer {
	if stepServers != nil {
		return stepServers
	}
	return def.MCPServers
}

// effectiveModel resolves the session model for a step's agent call, applying
// ModelRoutes (first match) or the ModelWhen/ModelElse two-way selector.
// Conditions are evaluated against the instance context, inputs, and the
// optional foreach item bind (map of binding name → current item).
//
// Semantics:
//   - ModelRoutes non-empty → first matching route's Model (empty When is
//     unconditional). No match, or a matching route with an empty Model,
//     falls back to Action.Model. ModelWhen/ModelElse are ignored.
//   - ModelWhen empty → static Model (the pre-existing behaviour).
//   - ModelWhen set and evaluates true → ModelElse (falls back to Model when
//     ModelElse is empty, i.e. the default model).
//   - ModelWhen set and evaluates false → Model.
//
// A condition-evaluation error is returned to the caller so it can fail the
// step loudly rather than silently route to the wrong model.
func (e *Engine) effectiveModel(inst *Instance, a Action, itemBind map[string]any) (string, error) {
	if len(a.ModelRoutes) > 0 {
		for i, r := range a.ModelRoutes {
			if r.When == "" {
				if r.Model != "" {
					return r.Model, nil
				}
				return a.Model, nil
			}
			matched, err := evalConditionWithItems(r.When, inst.Context, inst.Inputs, itemBind)
			if err != nil {
				return "", fmt.Errorf("model_routes[%d].when %q: %w", i, r.When, err)
			}
			if matched {
				if r.Model != "" {
					return r.Model, nil
				}
				return a.Model, nil
			}
		}
		return a.Model, nil
	}
	if a.ModelWhen == "" {
		return a.Model, nil
	}
	matched, err := evalConditionWithItems(a.ModelWhen, inst.Context, inst.Inputs, itemBind)
	if err != nil {
		return "", fmt.Errorf("model_when %q: %w", a.ModelWhen, err)
	}
	if matched {
		if a.ModelElse != "" {
			return a.ModelElse, nil
		}
		return a.Model, nil
	}
	return a.Model, nil
}

// prependPreamble renders the workflow-level preamble (if any) against the
// instance and prepends it to the already-rendered prompt. Returns the prompt
// unchanged when no preamble is defined.
func (e *Engine) prependPreamble(def *Workflow, inst *Instance, prompt string) (string, error) {
	if def.Preamble == "" {
		return prompt, nil
	}
	rendered, err := renderTemplate(def.Preamble, inst, nil)
	if err != nil {
		return "", err
	}
	return rendered + "\n\n" + prompt, nil
}

// runForeach executes a fanout action: resolves the over-expression to a list,
// optionally filters items, runs the prompt once per item (serially or in
// parallel), collects the per-iteration results, and stores them via the
// collect spec. Returns the next state and a summary of all iterations' raw
// output for the step log.
func (e *Engine) runForeach(ctx context.Context, def *Workflow, inst *Instance, state State, cwd string) (string, string, error) {
	if e.runner == nil {
		return "", "", fmt.Errorf("state %q has a foreach action but no step runner is configured", inst.CurrentState)
	}
	fe := state.OnEnter.Foreach

	// Resolve the over-expression to a list.
	list, err := resolveList(fe.Over, inst.Context, inst.Inputs)
	if err != nil {
		return "", "", fmt.Errorf("foreach over %q: %w", fe.Over, err)
	}

	// Filter items if a filter expression is present.
	var items []any
	for _, item := range list {
		if fe.Filter != "" {
			bind := map[string]any{fe.As: item}
			ok, ferr := evalConditionWithItem(fe.Filter, inst.Context, inst.Inputs, bind)
			if ferr != nil {
				return "", "", fmt.Errorf("foreach filter: %w", ferr)
			}
			if !ok {
				continue
			}
		}
		items = append(items, item)
	}

	// Cap iterations if a limit is present (applied after filtering, so it
	// counts only items that would actually run).
	limit, err := resolveLimit(fe.Limit, inst.Context, inst.Inputs)
	if err != nil {
		return "", "", fmt.Errorf("foreach limit: %w", err)
	}
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}

	// Run iterations.
	type iterResult struct {
		text   string
		parsed any
		err    error
	}
	results := make([]iterResult, len(items))

	runOne := func(idx int, item any) {
		bind := map[string]any{fe.As: item}
		rendered, rerr := renderTemplate(state.OnEnter.Prompt, inst, bind)
		if rerr != nil {
			results[idx].err = fmt.Errorf("render prompt for item %d: %w", idx, rerr)
			return
		}
		rendered, rerr = e.prependPreamble(def, inst, rendered)
		if rerr != nil {
			results[idx].err = fmt.Errorf("render preamble for item %d: %w", idx, rerr)
			return
		}
		// Build a per-iteration submit_result tool when the collect spec
		// has parse: json + a schema. Each iteration gets its own slot so
		// parallel iterations don't clobber each other.
		slot := &resultSlot{}
		var extraTools []agent.Tool
		if fe.Collect != nil && fe.Collect.Parse == CaptureJSON && len(fe.Collect.Schema) > 0 {
			extraTools = []agent.Tool{buildSubmitResultTool(slot, fe.Collect.Schema)}
			rendered = appendSubmitPrompt(rendered, fe.Collect.Schema)
		}
		// Resolve the per-item model (ModelRoutes / ModelWhen route by item).
		effModel, merr := e.effectiveModel(inst, state.OnEnter, bind)
		if merr != nil {
			results[idx].err = merr
			return
		}
		res, runErr := e.runner.Run(ctx, StepRequest{
			Prompt:        rendered,
			CWD:           cwd,
			AllowedTools:  state.OnEnter.ToolsAllowed,
			Skills:        state.OnEnter.Skills,
			SubagentDepth: 1,
			Model:         effModel,
			MCPServers:    effectiveMCPServers(def, state.OnEnter.MCPServers),
			MaxTurns:      state.OnEnter.MaxTurns,
			SystemPrompt:  state.OnEnter.SystemPrompt,
			ExtraTools:    extraTools,
		})
		if runErr != nil {
			results[idx].err = fmt.Errorf("step runner for item %d: %w", idx, runErr)
			return
		}
		if res.Error != "" {
			results[idx].err = fmt.Errorf("step failed for item %d: %s", idx, res.Error)
			return
		}
		results[idx].text = res.AssistantText
		// If the agent called submit_result, use the validated result.
		if captured := slot.get(); captured != nil {
			results[idx].parsed = captured
		} else if fe.Collect != nil && fe.Collect.Parse == CaptureJSON {
			// Fallback: parse AssistantText (legacy path).
			parsed, perr := parseJSONLenient(res.AssistantText)
			if perr != nil {
				// Nudge: when extraTools (submit_result) are available, re-run
				// with a short prompt including the previous output. Reuses the
				// same slot. Only possible when there's a schema (extraTools are
				// only built for schema'd JSON captures).
				if len(extraTools) > 0 {
					slog.Warn("foreach capture failed, nudging agent to call submit_result",
						"state", inst.CurrentState, "instance", inst.ID, "item", idx)
					captured2, ok := e.nudgeSubmitResult(ctx, def, inst, state, cwd, extraTools, slot, res.AssistantText)
					if ok {
						results[idx].parsed = captured2
					} else {
						// For collect, a per-item parse failure is non-fatal — store raw text.
						results[idx].parsed = res.AssistantText
					}
				} else {
					// For collect, a per-item parse failure is non-fatal — store raw text.
					results[idx].parsed = res.AssistantText
				}
			} else {
				results[idx].parsed = parsed
			}
		}
	}

	if fe.Parallel {
		var wg sync.WaitGroup
		for i, item := range items {
			wg.Add(1)
			go func(idx int, it any) {
				defer wg.Done()
				runOne(idx, it)
			}(i, item)
		}
		wg.Wait()
	} else {
		for i, item := range items {
			// Check for cancellation between serial iterations.
			select {
			case <-inst.cancel:
				inst.Status = StatusCancelled
				e.persist(inst)
				return "", "", fmt.Errorf("foreach cancelled")
			default:
			}
			runOne(i, item)
			// Fail fast on the first error in serial mode.
			if results[i].err != nil {
				break
			}
		}
	}

	// Check for errors. In serial mode, fail fast on first error. In parallel,
	// report the first error encountered.
	for _, r := range results {
		if r.err != nil {
			return "", "", r.err
		}
	}

	// Collect results into the context bag if a collect spec is present.
	if fe.Collect != nil && fe.Collect.As != "" {
		collected := make([]any, 0, len(results))
		for _, r := range results {
			if fe.Collect.Parse == CaptureJSON {
				if r.parsed != nil {
					collected = append(collected, r.parsed)
				}
			} else {
				collected = append(collected, r.text)
			}
		}
		if err := setContextPath(inst.Context, fe.Collect.As, "", CaptureText, nil); err != nil {
			return "", "", fmt.Errorf("collect %s: %w", fe.Collect.As, err)
		}
		// setContextPath expects a string for text mode, but we want to store a
		// list directly. Write the list to the context key ourselves.
		key := strings.TrimPrefix(fe.Collect.As, "context.")
		inst.Context[key] = collected
	}

	// Build a summary of all iterations' output for the step log.
	var summary strings.Builder
	for i, r := range results {
		if i > 0 {
			summary.WriteString(" | ")
		}
		summary.WriteString(truncateOutput(r.text, 80))
	}

	next, err := e.evalTransitions(def, inst, state.Transitions)
	if err != nil {
		return "", summary.String(), err
	}
	return next, summary.String(), nil
}

// evalTransitions returns the target of the first matching transition. A
// transition with an empty when-condition always matches. Conditions are
// evaluated by the expression evaluator over the instance context + inputs.
func (e *Engine) evalTransitions(def *Workflow, inst *Instance, transitions []Transition) (string, error) {
	for _, t := range transitions {
		if t.When == "" {
			return t.To, nil
		}
		ok, err := evalCondition(t.When, inst.Context, inst.Inputs)
		if err != nil {
			return "", fmt.Errorf("transition %q → %q: %w", inst.CurrentState, t.To, err)
		}
		if ok {
			return t.To, nil
		}
	}
	return "", fmt.Errorf("state %q: no transition matched", inst.CurrentState)
}

// persist is the in-memory checkpoint (Phase 1). Phase 2 will write JSON to
// disk here. Centralizing it now makes the Phase 2 swap a one-function change.
func (e *Engine) persist(inst *Instance) {
	inst.UpdatedAt = e.now()
}

// Status returns a snapshot of an instance by id. Returns an error if not found.
func (e *Engine) Status(ctx context.Context, id string) (*Instance, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	inst, ok := e.instances[id]
	if !ok {
		return nil, fmt.Errorf("workflow instance %q not found", id)
	}
	// Return a copy so callers can't mutate the live instance.
	return cloneInstance(inst), nil
}

// List returns a summary of all known instances. In Phase 1 this is all
// in-memory instances; Phase 2 will include persisted ones.
func (e *Engine) List(ctx context.Context) ([]Summary, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Summary, 0, len(e.instances))
	for _, inst := range e.instances {
		out = append(out, Summary{
			ID:           inst.ID,
			Definition:   inst.Definition,
			Status:       inst.Status,
			CurrentState: inst.CurrentState,
			CreatedAt:    inst.CreatedAt,
			UpdatedAt:    inst.UpdatedAt,
		})
	}
	// Sort by most recently updated first.
	sortByUpdated(out)
	return out, nil
}

// Cancel marks a running instance cancelled and signals its step loop. No-op
// for already-finished instances.
func (e *Engine) Cancel(ctx context.Context, id string) error {
	e.mu.Lock()
	inst, ok := e.instances[id]
	e.mu.Unlock()
	if !ok {
		return fmt.Errorf("workflow instance %q not found", id)
	}
	if inst.Status != StatusRunning {
		return nil
	}
	select {
	case <-inst.cancel:
		// Already closed.
	default:
		close(inst.cancel)
	}
	return nil
}

// --- helpers ---

func newID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		// Fallback: timestamp-based. rand.Read failing is extraordinary.
		return fmt.Sprintf("wf_%d", time.Now().UnixNano())
	}
	return "wf_" + hex.EncodeToString(b)
}

// renderTemplate renders a text/template against the instance. The root has
// .Inputs, .Context, and (for foreach iterations) the current item bound as
// .<As>. We use text/template with a small sandboxed func map.
func renderTemplate(tmpl string, inst *Instance, itemBind map[string]any) (string, error) {
	t, err := template.New("wf").Funcs(templateFuncs).Parse(tmpl)
	if err != nil {
		return "", err
	}
	root := map[string]any{
		"inputs":  inst.Inputs,
		"context": inst.Context,
	}
	for k, v := range itemBind {
		root[k] = v
	}
	var sb strings.Builder
	if err := t.Execute(&sb, root); err != nil {
		return "", err
	}
	return sb.String(), nil
}

// setContextPath writes a value into a dotted context path (e.g.
// "context.outdated" or "outdated"). The "context." prefix is stripped. When
// parse is CaptureJSON, the value is parsed as JSON first.
//
// JSON extraction is tolerant of prose wrapping: if the raw text isn't valid
// JSON as-is, we scan for the first balanced [...] or {...} substring and parse
// that. This handles the common case where the model wraps its JSON in a
// sentence or code fence. If no JSON value can be extracted, we return an
// error rather than silently storing the raw text — a raw string would corrupt
// downstream len() conditions (len of a string is its byte length, not the
// number of array elements) and hide a real parse problem.
func setContextPath(ctxBag map[string]any, path, raw string, parse CaptureMode, schema []string) error {
	key := strings.TrimPrefix(path, "context.")
	var val any = raw
	if parse == CaptureJSON {
		// An empty or whitespace-only response is treated as an empty JSON
		// array rather than a parse error. A subagent that completes
		// normally (no error) but produces no final text most naturally
		// maps to "no findings" for a JSON-array capture. Genuine subagent
		// failures are caught earlier by the res.Error check in runAction.
		if strings.TrimSpace(raw) == "" {
			val = []any{}
		} else {
			v, err := parseJSONLenient(raw)
			if err != nil {
				return fmt.Errorf("capture %s: JSON parse failed: %w", path, err)
			}
			val = v
		}
		// Schema validation: if the parsed value is an object, check that all
		// required fields are present. Missing fields fail the step.
		if len(schema) > 0 {
			if err := validateSchema(val, schema, path); err != nil {
				return err
			}
		}
	}
	ctxBag[key] = val
	return nil
}

// parseJSONLenient parses raw as JSON, tolerating prose wrapping. It first
// tries a direct json.Unmarshal. If that fails, it scans for the first
// balanced [...] or {...} substring (the start of a JSON array or object) and
// parses that. Returns the parsed value or an error if no JSON value can be
// extracted.
func parseJSONLenient(raw string) (any, error) {
	trimmed := strings.TrimSpace(raw)
	var v any
	if err := json.Unmarshal([]byte(trimmed), &v); err == nil {
		return v, nil
	}
	if sub, ok := extractJSON(raw); ok {
		var vv any
		if err := json.Unmarshal([]byte(sub), &vv); err == nil {
			return vv, nil
		}
	}
	return nil, fmt.Errorf("no JSON value found in %d-byte response", len(raw))
}

// extractJSON scans raw for the first balanced [...] or {...} span starting at
// a '[' or '{' character. It tracks nesting and respects string literals
// (including escaped quotes) so brackets inside strings don't affect the
// depth count. Returns the substring and true on success.
func extractJSON(raw string) (string, bool) {
	start := -1
	var open byte
	depth := 0
	inStr := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inStr {
			if c == '\\' {
				i++ // skip escaped char
				continue
			}
			if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '[', '{':
			if start == -1 {
				start = i
				open = c
			}
			if start != -1 {
				depth++
			}
		case ']', '}':
			if start != -1 {
				depth--
				if depth == 0 {
					return raw[start : i+1], true
				}
			}
		}
	}
	_ = open
	return "", false
}

func cloneInstance(inst *Instance) *Instance {
	c := *inst
	c.cancel = nil // don't expose the channel
	// Shallow-copy slices/maps; callers treat the result as read-only.
	if inst.Context != nil {
		c.Context = make(map[string]any, len(inst.Context))
		for k, v := range inst.Context {
			c.Context[k] = v
		}
	}
	if inst.Inputs != nil {
		c.Inputs = make(map[string]any, len(inst.Inputs))
		for k, v := range inst.Inputs {
			c.Inputs[k] = v
		}
	}
	if inst.History != nil {
		c.History = append([]StepLog(nil), inst.History...)
	}
	return &c
}

func sortByUpdated(s []Summary) {
	sort.Slice(s, func(i, j int) bool { return s[i].UpdatedAt.After(s[j].UpdatedAt) })
}

// sortStrings sorts a slice in place (stable).
func sortStrings(s []string) { sort.Strings(s) }

// resolveList resolves a context/inputs path to a []any. The path may be a
// bare ref like "context.cards" or "inputs.items". Returns an error if the
// path doesn't resolve to a list.
func resolveList(path string, ctxBag, inputs map[string]any) ([]any, error) {
	var val any
	if strings.HasPrefix(path, "context.") || path == "context" {
		val = lookup(strings.TrimPrefix(path, "context."), ctxBag)
	} else if strings.HasPrefix(path, "inputs.") || path == "inputs" {
		val = lookup(strings.TrimPrefix(path, "inputs."), inputs)
	} else {
		return nil, fmt.Errorf("must be a context.* or inputs.* path")
	}
	if val == nil {
		return []any{}, nil // nil list = no iterations
	}
	switch v := val.(type) {
	case []any:
		return v, nil
	case []map[string]any:
		out := make([]any, len(v))
		for i, m := range v {
			out[i] = m
		}
		return out, nil
	default:
		return nil, fmt.Errorf("resolved to %T, not a list", val)
	}
}

// resolveLimit resolves a foreach limit: an integer literal or an
// inputs.*/context.* path to a number. Empty (or an unset path) = 0 = no cap.
func resolveLimit(spec string, ctxBag, inputs map[string]any) (int, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return 0, nil
	}
	var val any = spec
	if strings.HasPrefix(spec, "context.") {
		val = lookup(strings.TrimPrefix(spec, "context."), ctxBag)
	} else if strings.HasPrefix(spec, "inputs.") {
		val = lookup(strings.TrimPrefix(spec, "inputs."), inputs)
	}
	if val == nil {
		return 0, nil
	}
	f, ok := toFloat(val)
	if !ok || f < 0 || f != math.Trunc(f) {
		return 0, fmt.Errorf("%q resolved to %v, not a non-negative integer", spec, val)
	}
	return int(f), nil
}

// evalConditionWithItem evaluates a condition with an extra item binding. The
// item is injected into the parser's items map so the filter expression can
// reference it as a bare ref (e.g. "card.decision").
func evalConditionWithItem(expr string, ctxBag, inputs map[string]any, bind map[string]any) (bool, error) {
	return evalConditionWithItems(expr, ctxBag, inputs, bind)
}

// validateSchema checks that a parsed JSON value (expected to be an object)
// contains all required top-level fields. Returns an error naming the first
// missing field.
func validateSchema(val any, required []string, path string) error {
	obj, ok := val.(map[string]any)
	if !ok {
		// Not an object — schema validation only applies to objects. Arrays,
		// strings, numbers pass through (the workflow's when conditions can
		// guard on type if needed).
		return nil
	}
	for _, field := range required {
		if _, present := obj[field]; !present {
			return fmt.Errorf("capture %s: schema validation failed: missing required field %q", path, field)
		}
	}
	return nil
}

// truncateOutput truncates a string to n characters, appending "..." if cut.
func truncateOutput(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
