// Package workflows provides a stateful, resumable workflow orchestration layer
// for Llamington agents. A workflow definition is a directed graph of states;
// a workflow instance is one run carrying a mutable context bag that flows
// between states. Each state has an on_enter action (an agent prompt run via a
// StepRunner, or a no-op) and ordered transitions with optional when
// conditions. The engine loops enter → action → evaluate transitions → next
// state until a terminal state is reached.
//
// The package mirrors internal/artifacts and internal/cron in structure. The
// Engine implements bridge.WorkflowStore (the interface defined in
// internal/bridge so core never imports this package — mirroring the
// ArtifactStore / CronScheduler seams). Step execution reuses the in-process
// session stack through a narrow StepRunner interface; the bridge provides an
// adapter from its SubagentRunner.
//
// Phase 1 scope: in-memory engine, prompt/noop actions, deterministic
// expression conditions, Start/Status/List/Cancel. Persistence, fanout, gates,
// and triggers land in later phases.
package workflows

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
)

// ActionKind classifies what a state's on_enter action does.
type ActionKind string

const (
	// ActionPrompt runs an agent prompt in a child session via the StepRunner.
	ActionPrompt ActionKind = "prompt"
	// ActionNoop does nothing — used for start/done/router states.
	ActionNoop ActionKind = "noop"
	// ActionForeach runs the prompt once per item in a list, collecting results.
	ActionForeach ActionKind = "foreach"
)

// CaptureMode controls how a prompt action's output is parsed into the context.
type CaptureMode string

const (
	// CaptureText stores the raw assistant text.
	CaptureText CaptureMode = "text"
	// CaptureJSON parses the assistant text as JSON into the context key.
	CaptureJSON CaptureMode = "json"
)

// InputDef describes one named workflow input.
type InputDef struct {
	Name    string `yaml:"name"`
	Type    string `yaml:"type"`
	Default any    `yaml:"default"`
}

// CaptureSpec describes how an action's result is written into the context bag.
type CaptureSpec struct {
	As    string      `yaml:"as"`    // dotted context path, e.g. context.outdated
	Parse CaptureMode `yaml:"parse"` // "text" (default) or "json"

	// Schema, when non-empty, validates the parsed JSON value. It is a list of
	// required top-level field names. After JSON parse, if the value is an
	// object missing any named field, the step fails with a schema error.
	// This is a lightweight alternative to full JSON Schema — enough to catch
	// malformed model output early without a schema dependency.
	Schema []string `yaml:"schema"`
}

// ForeachSpec describes a fanout action: run the prompt once per item in a list.
type ForeachSpec struct {
	// Over is a context path (e.g. "context.cards") or expression that resolves
	// to a list. Each element becomes one iteration.
	Over string `yaml:"over"`

	// As is the binding name for the current item, exposed in the prompt
	// template as {{ .<As>.field }}. E.g. as: card → {{ .card.title }}.
	As string `yaml:"as"`

	// Parallel, when true, runs all iterations concurrently. When false
	// (default), iterations run serially — required for phases that share a
	// working tree.
	Parallel bool `yaml:"parallel"`

	// Filter, when non-empty, is a condition expression evaluated against each
	// item (bound as the As name) plus the normal context/inputs. Only items
	// where the filter evaluates true are processed. Empty = no filtering.
	Filter string `yaml:"filter"`

	// Limit, when non-empty, caps the number of iterations: only the first N
	// items (in list order, after Filter) are processed; the rest are dropped
	// for this run. It is an integer literal (e.g. "3") or an inputs.*/context.*
	// path resolving to a number (e.g. "inputs.maxCardsPerRun"). Empty or a
	// value of 0 = no cap.
	Limit string `yaml:"limit"`

	// Collect writes the list of per-iteration results into the context bag.
	// Each iteration's capture (if any) is appended to a list stored at this
	// path. When Parse is json, each element is the parsed JSON value; when
	// text, each element is the raw assistant text.
	Collect *CaptureSpec `yaml:"collect"`
}

// Action is the on_enter body of a state.
type Action struct {
	Kind         ActionKind   `yaml:"-"`
	Prompt       string       `yaml:"prompt"`
	Capture      *CaptureSpec `yaml:"capture"`
	ToolsAllowed []string     `yaml:"tools_allowed"`

	// Skills names skills (SKILL.md, see internal/skills) loaded into the
	// step's session before its prompt runs, so the step's agent starts with
	// their instructions. They work even when tools_allowed leaves out
	// skill_load.
	Skills []string `yaml:"skills"`

	// Model overrides the session model for this step's child session. When
	// empty, the child uses the server's default model. The value must match a
	// name in config.Models (resolved by the SessionRegistry).
	Model string `yaml:"model"`

	// ModelWhen and ModelElse enable a two-way conditional model selection.
	// Prefer ModelRoutes when more than two models need to compete (e.g. a
	// "grok" label override in front of the fable/opus split). When ModelWhen
	// is non-empty, it is evaluated as a condition expression (the same language
	// as transition when-clauses) against the instance context, inputs, and the
	// current foreach item (bound as the foreach `as` name). If it evaluates
	// true, ModelElse is used; otherwise Model is used. This lets a single
	// fanout step route each item to a different model based on the item's
	// fields — e.g. triage technical cards to fable and everything else to opus.
	//
	// Model (not ModelElse) is the fallback so the common case — a static model
	// with no condition — keeps working unchanged. When ModelWhen is set and
	// Model is empty, Model is treated as empty (the default model) and
	// ModelElse as the conditional model. When ModelWhen is set but ModelElse is
	// empty, a false condition falls back to Model (possibly the default).
	// ModelWhen is only meaningful on foreach actions (it is evaluated per item);
	// on a plain prompt action it is evaluated against the instance with no item
	// binding, which rarely differs from a static model.
	//
	// ModelWhen/ModelElse are ignored when ModelRoutes is non-empty.
	ModelWhen string `yaml:"model_when"`
	ModelElse string `yaml:"model_else"`

	// ModelRoutes is a first-match list of condition → model mappings. Each
	// entry's When is evaluated like a transition when-clause (and like
	// ModelWhen) against the instance plus the current foreach item. The first
	// matching entry's Model is used. An empty When is unconditional and
	// therefore always matches, which is a convenient last-entry default.
	// When no entry matches, Model is used (the same fallback as ModelWhen
	// false). An empty Model on a matching route also falls back to Action.Model
	// (and then the session default). ModelRoutes takes precedence over
	// ModelWhen/ModelElse so a label override (e.g. "grok") can sit in front of
	// the existing two-way fable/opus split without rewriting it.
	ModelRoutes []ModelRoute `yaml:"model_routes"`

	// MCPServers wires additional MCP tool servers into the child session for
	// this step. nil means "not specified" — the config default applies. An
	// explicit empty array suppresses config servers for the step.
	MCPServers []acp.MCPServer `yaml:"mcp_servers"`

	// MaxTurns caps the child session's agent loop. 0 means use the server
	// default (300).
	MaxTurns int `yaml:"max_turns"`

	// SystemPrompt, when non-empty, overrides the child's default system prompt
	// for this step. Useful for tightly scoping a step's role without embedding
	// the instruction in the prompt body.
	SystemPrompt string `yaml:"system_prompt"`

	// Foreach, when non-nil, makes this a fanout action: the prompt runs once
	// per item in the list resolved by Over, with each item bound as As. The
	// per-iteration prompt/capture/model/mcp_servers/max_turns/system_prompt
	// fields above apply to each iteration. Collect gathers results into a list.
	Foreach *ForeachSpec `yaml:"foreach"`

	// Noop is set when the YAML used { tool: "noop" } — encoded via a tool
	// field rather than a kind field for ergonomic YAML.
	Tool string `yaml:"tool"`
}

// ModelRoute is one entry in Action.ModelRoutes: a condition and the model to
// use when it matches. See Action.ModelRoutes for evaluation order.
type ModelRoute struct {
	When  string `yaml:"when"`
	Model string `yaml:"model"`
}

// Transition is one edge from a state. The first matching when-condition wins.
type Transition struct {
	To   string `yaml:"to"`
	When string `yaml:"when"` // empty = unconditional
}

// GateSpec blocks the loop for human input. Phase 1: parsed but not yet
// enforced (gates land in Phase 3).
type GateSpec struct {
	Ask     string   `yaml:"ask"`
	Options []string `yaml:"options"`
	Default string   `yaml:"default"`
}

// State is one node in the workflow graph.
type State struct {
	OnEnter     Action       `yaml:"on_enter"`
	Transitions []Transition `yaml:"transitions"`
	Gate        *GateSpec    `yaml:"gate"`
	Terminal    bool         `yaml:"terminal"`
}

// Reschedule is one rule for a workflow to re-run itself after it terminates.
// At terminal completion (success or failure) the engine evaluates these rules
// in order and applies the first whose When-condition matches, telling the
// configured Rescheduler to schedule a fresh run of the workflow after the
// rendered Schedule delay. This lets a periodic loop workflow schedule its own
// next cadence based on the work it actually did — e.g. "if no cards were
// triaged, check again in 30m; if work was done, check again in 5m".
type Reschedule struct {
	// When, when non-empty, is a condition expression (the same language as
	// transition when-clauses) evaluated against the instance context and
	// inputs. Empty = unconditional. The first matching rule wins.
	When string `yaml:"when"`

	// Schedule is the delay until the next run. It is a text/template
	// rendered against the instance ({{ .context.x }}, {{ .inputs.y }}) that
	// must produce a cron-valid schedule: a Go duration ("30m", "2h") or a
	// 5-field crontab expression. The Rescheduler hands it to the cron store
	// as-is.
	Schedule string `yaml:"schedule"`

	// Inputs, when set, override the workflow's inputs for the scheduled next
	// run. Values are used as-is (resolve against definition defaults when
	// absent, mirroring Start).
	Inputs map[string]any `yaml:"inputs"`
}

// Workflow is a parsed, validated workflow definition.
type Workflow struct {
	Name        string           `yaml:"name"`
	Description string           `yaml:"description"`
	Inputs      []InputDef       `yaml:"inputs"`
	Context     map[string]any   `yaml:"context"`
	States      map[string]State `yaml:"states"`
	StartState  string           `yaml:"-"` // resolved during validation

	// Reschedules, when non-empty, is evaluated at terminal workflow
	// completion (success or failure; cancelled runs never reschedule). The
	// first rule whose When matches schedules the workflow to run again via the
	// engine's Rescheduler. This is how a workflow becomes a self-scheduling
	// periodic loop without an external scheduler owning it.
	Reschedules []Reschedule `yaml:"reschedules"`

	// MaxConcurrent caps how many instances of THIS workflow may run at the
	// same time. When a Start would exceed the cap it fails immediately with
	// ErrConcurrencyLimit rather than queueing — the caller decides whether to
	// retry later or give up. 0 (the default) means no per-workflow cap, and
	// runs are bounded only by the engine-wide Config.MaxConcurrent. A value of
	// 1 makes the workflow a singleton, which is usually what a
	// self-rescheduling periodic loop wants so a slow run can't pile up on top
	// of its own next tick.
	MaxConcurrent int `yaml:"max_concurrent"`

	// Preamble, when non-empty, is prepended to every prompt action's rendered
	// prompt before it is sent to the StepRunner. It is itself a text/template
	// rendered against the instance ({{ .inputs.x }}, {{ .context.y }}). This
	// provides the "standing policy" injection the board-dev-loop workflow needs
	// without copy-pasting into every state's prompt.
	Preamble string `yaml:"preamble"`

	// MCPServers, when non-nil, is the default MCP server list for every step
	// that doesn't set its own mcp_servers. nil = config default; an explicit
	// empty array suppresses config servers workflow-wide. A step's own
	// mcp_servers, when set, overrides this.
	MCPServers []acp.MCPServer `yaml:"mcp_servers"`

	// rawStates preserves insertion order from YAML so error messages and
	// listing output are stable. yaml.v3 does not preserve map order into a
	// Go map, so this is populated from the raw node during Parse.
	stateOrder []string
}

// Validate checks the definition for structural correctness and resolves the
// start state (the first state in document order that is not terminal). It
// returns an error describing the first problem found.
func (w *Workflow) Validate() error {
	if w.Name == "" {
		return fmt.Errorf("workflow: name is required")
	}
	if len(w.States) == 0 {
		return fmt.Errorf("workflow %q: no states defined", w.Name)
	}
	if w.MaxConcurrent < 0 {
		return fmt.Errorf("workflow %q: max_concurrent must be non-negative (got %d)", w.Name, w.MaxConcurrent)
	}
	// Reschedule rules must each carry a schedule template; an empty When is a
	// valid unconditional rule, but an empty schedule can never be scheduled.
	for i, r := range w.Reschedules {
		if strings.TrimSpace(r.Schedule) == "" {
			return fmt.Errorf("workflow %q: reschedule rule %d has no schedule", w.Name, i)
		}
	}
	// Every transition target must exist, and terminal states must not have
	// transitions. Check this before start-state resolution so a terminal-
	// with-transitions error is reported before the "no start state" error.
	for name, s := range w.States {
		if s.Terminal && len(s.Transitions) > 0 {
			return fmt.Errorf("workflow %q: state %q is terminal but has transitions", w.Name, name)
		}
		for i, t := range s.Transitions {
			if t.To == "" {
				return fmt.Errorf("workflow %q: state %q transition %d has no target", w.Name, name, i)
			}
			if _, ok := w.States[t.To]; !ok {
				return fmt.Errorf("workflow %q: state %q transitions to unknown state %q", w.Name, name, t.To)
			}
		}
		// Validate action kind resolution.
		if err := s.OnEnter.resolve(); err != nil {
			return fmt.Errorf("workflow %q: state %q: %w", w.Name, name, err)
		}
		w.States[name] = s // write back the resolved Kind
	}
	// Resolve start state: first non-terminal state in document order.
	for _, name := range w.stateOrder {
		if s, ok := w.States[name]; ok && !s.Terminal {
			w.StartState = name
			break
		}
	}
	if w.StartState == "" {
		// Fall back to any non-terminal state if order was lost.
		for name, s := range w.States {
			if !s.Terminal {
				w.StartState = name
				break
			}
		}
	}
	if w.StartState == "" {
		return fmt.Errorf("workflow %q: no non-terminal start state found", w.Name)
	}
	return nil
}

// resolve determines the ActionKind from the YAML fields. `prompt` → ActionPrompt,
// `foreach` → ActionForeach, `tool: noop` (or empty) → ActionNoop. An empty
// action defaults to noop (useful for router states that only evaluate
// transitions).
func (a *Action) resolve() error {
	if a.Foreach != nil {
		a.Kind = ActionForeach
		if a.Foreach.Over == "" {
			return fmt.Errorf("foreach: over is required")
		}
		if a.Foreach.As == "" {
			return fmt.Errorf("foreach: as is required")
		}
		if a.Prompt == "" {
			return fmt.Errorf("foreach: prompt is required (the per-iteration prompt)")
		}
		if l := strings.TrimSpace(a.Foreach.Limit); l != "" &&
			!strings.HasPrefix(l, "inputs.") && !strings.HasPrefix(l, "context.") {
			if n, err := strconv.Atoi(l); err != nil || n < 0 {
				return fmt.Errorf("foreach: limit must be a non-negative integer or an inputs.*/context.* path (got %q)", a.Foreach.Limit)
			}
		}
		if a.MaxTurns < 0 {
			return fmt.Errorf("max_turns must be non-negative (got %d)", a.MaxTurns)
		}
		return nil
	}
	if a.Prompt != "" {
		a.Kind = ActionPrompt
		if a.MaxTurns < 0 {
			return fmt.Errorf("max_turns must be non-negative (got %d)", a.MaxTurns)
		}
		return nil
	}
	switch strings.ToLower(a.Tool) {
	case "", "noop":
		a.Kind = ActionNoop
		return nil
	default:
		return fmt.Errorf("unsupported tool action %q (Phase 1 supports only noop)", a.Tool)
	}
}

// Parse decodes a YAML or JSON workflow definition. The format is sniffed from
// content (YAML is a superset of JSON, so yaml.Unmarshal handles both).
func Parse(data []byte) (*Workflow, error) {
	var w Workflow
	// First unmarshal into the struct for typed fields.
	if err := yaml.Unmarshal(data, &w); err != nil {
		return nil, fmt.Errorf("parse workflow: %w", err)
	}
	// Re-parse with a raw node to capture state key order (yaml.v3 preserves
	// document order in a *yaml.Node but not in map[string]State).
	var raw struct {
		States yaml.Node `yaml:"states"`
	}
	if err := yaml.Unmarshal(data, &raw); err == nil && raw.States.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(raw.States.Content); i += 2 {
			if key := raw.States.Content[i]; key.Kind == yaml.ScalarNode {
				w.stateOrder = append(w.stateOrder, key.Value)
			}
		}
	}
	if w.stateOrder == nil {
		// Fallback: alphabetical so StartState resolution is deterministic.
		names := make([]string, 0, len(w.States))
		for n := range w.States {
			names = append(names, n)
		}
		sort.Strings(names)
		w.stateOrder = names
	}
	if err := w.Validate(); err != nil {
		return nil, err
	}
	return &w, nil
}

// ParseFile reads and parses a workflow definition file.
func ParseFile(path string) (*Workflow, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read workflow %s: %w", path, err)
	}
	return Parse(data)
}

// LoadDir reads all *.yaml and *.yml workflow definitions from dir (and its
// .llamington/workflows subdirectory when present). Returns a map keyed by
// workflow name. A later definition with the same name overwrites an earlier
// one (project-local overrides global on collision by call order).
func LoadDir(dir string) (map[string]*Workflow, error) {
	result := make(map[string]*Workflow)
	if dir == "" {
		return result, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return result, nil
		}
		return nil, fmt.Errorf("read workflow dir %s: %w", dir, err)
	}
	var paths []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext == ".yaml" || ext == ".yml" || ext == ".json" {
			paths = append(paths, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(paths) // deterministic load order
	for _, p := range paths {
		w, err := ParseFile(p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		result[w.Name] = w
	}
	return result, nil
}
