// Package authz is the single source of truth for deciding whether a bash
// command may run without an interactive prompt. It composes the three stages
// that used to live in internal/permcheck (prefix allowlist) and
// internal/riskcheck (denylist + LLM assessor) into one explicit pipeline, so a
// reader only has to open this package to understand the full authorization
// waterfall.
//
// Pipeline order (fixed by SEC-4 — the denylist runs BEFORE the allowlist as
// defense-in-depth):
//
//  1. Denylist — a built-in list of irreversible/system-threatening patterns
//     (rm -rf, dd, mkfs, git push --force, pipe-to-shell, ...). A hit means the
//     command can NEVER be auto-allowed, even if a prefix matches. When an LLM
//     assessor is configured a hit resolves to Deny (block with rationale);
//     with no assessor it resolves to Ask (interactive dialog), matching the
//     historical behavior where a denylisted command simply fell through to the
//     permission prompt.
//  2. Prefix allowlist — a command matching an allowed prefix at a token
//     boundary, with no shell metacharacters, is auto-approved (Allow).
//  3. LLM assessor (optional) — for anything left, ask the model to classify
//     the command. Allow (above its confidence threshold) auto-approves; Deny
//     blocks; Ask / low-confidence / any error falls through to the interactive
//     dialog (fail closed).
//  4. Default — nothing approved, so Ask.
//
// The pipeline never itself auto-allows on error and never auto-allows a
// denylisted command; every uncertain path resolves to Ask.
package authz

import (
	"context"
	"log/slog"
	"strings"
)

// Action is the pipeline's final authorization decision for a command.
type Action int

const (
	// Ask means fall through to the interactive permission dialog. It is the
	// fail-closed default: any stage that is uncertain resolves here.
	Ask Action = iota
	// Allow means auto-approve the command without prompting.
	Allow
	// Deny means block the command outright; Decision.Reason carries the
	// rationale to surface to the user and the model.
	Deny
)

// String renders the action for logging.
func (a Action) String() string {
	switch a {
	case Allow:
		return "allow"
	case Deny:
		return "deny"
	default:
		return "ask"
	}
}

// Stage identifies which pipeline stage produced a Decision.
type Stage int

const (
	// StageDefault means no stage approved or blocked the command; it fell
	// through to the interactive dialog.
	StageDefault Stage = iota
	// StageDenylist means the built-in denylist matched.
	StageDenylist
	// StageAllowlist means the prefix allowlist matched.
	StageAllowlist
	// StageAssessor means the LLM assessor produced the verdict.
	StageAssessor
)

// String renders the stage for logging.
func (s Stage) String() string {
	switch s {
	case StageDenylist:
		return "denylist"
	case StageAllowlist:
		return "allowlist"
	case StageAssessor:
		return "assessor"
	default:
		return "default"
	}
}

// Decision is the result of running a command through the pipeline.
type Decision struct {
	Action Action
	Reason string // human-readable rationale (may be empty for a plain allow)
	Stage  Stage  // which stage decided
}

// Pipeline holds the configuration for one authorization waterfall: the prefix
// allowlist, the optional LLM assessor, and an optional pipeline-level
// confidence threshold. The deny stages are built in and always enforced first.
//
// A Pipeline is cheap to construct; callers typically build one per approval
// with the session's current prefixes and assessor.
type Pipeline struct {
	prefixes []string
	assessor Assessor // may be nil (no LLM stage)

	// allowConfidenceThreshold is an optional extra guard applied on top of the
	// assessor's own threshold: an assessor Allow with confidence below this is
	// downgraded to Ask. Zero (the default) disables the extra check and trusts
	// the assessor's internal threshold, preserving historical behavior.
	allowConfidenceThreshold float64
}

// Option configures a Pipeline.
type Option func(*Pipeline)

// WithAllowedPrefixes sets the prefix allowlist (stage 2).
func WithAllowedPrefixes(prefixes []string) Option {
	return func(p *Pipeline) { p.prefixes = prefixes }
}

// WithAssessor sets the optional LLM assessor (stage 3). A nil assessor skips
// the model stage entirely.
func WithAssessor(a Assessor) Option {
	return func(p *Pipeline) {
		// Treat a typed-nil Assessor as "no assessor".
		if a != nil {
			p.assessor = a
		}
	}
}

// WithPipelineAllowConfidenceThreshold sets an extra confidence gate applied to
// assessor Allow verdicts, on top of the assessor's own threshold. Zero (the
// default) disables it.
func WithPipelineAllowConfidenceThreshold(t float64) Option {
	return func(p *Pipeline) { p.allowConfidenceThreshold = t }
}

// NewPipeline builds a Pipeline from the given options. With no options it has
// an empty allowlist and no assessor, so every non-denylisted command resolves
// to Ask.
func NewPipeline(opts ...Option) *Pipeline {
	p := &Pipeline{}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

// Check runs a tool request through the authorization waterfall and returns the
// decision, its rationale, and the deciding stage.
//
// For bash requests the waterfall is the shell denylist → prefix allowlist →
// LLM assessor → interactive ask. For non-bash tool requests it is the
// kind-denylist (destructive/sensitive operations) → prefix allowlist (only for
// bash) → LLM assessor → interactive ask. A deny stage can never be
// auto-allowed, and every uncertain path fails closed to Ask.
func (p *Pipeline) Check(ctx context.Context, req ToolRequest) Decision {
	command := strings.TrimSpace(req.Command)
	// A request is a bash command iff its name is "bash". This matches the
	// assessor's branch exactly, so an enabled non-bash tool of kind "execute"
	// (e.g. task_start) is assessed with the tool-call rules, not the shell
	// denylist.
	isBash := req.Name == "bash"

	// Stage 1: built-in deny stage. A hit can never be auto-allowed (SEC-4). With
	// an assessor to speak for the block we surface Deny; without one we fall
	// through to the interactive dialog (Ask), preserving prior behavior.
	var denyD Assessment
	if isBash {
		denyD = AssessDenylist(command)
	} else {
		denyD = AssessKindDeny(req)
	}
	if denyD.Verdict == VerdictDeny {
		if p.assessor != nil {
			return Decision{Action: Deny, Reason: denyD.Rationale, Stage: StageDenylist}
		}
		return Decision{Action: Ask, Reason: denyD.Rationale, Stage: StageDenylist}
	}

	// Stage 2: prefix allowlist (bash only). Only reached when the command is not
	// denied, so an allowed prefix can safely auto-approve. Non-bash tools have no
	// prefix allowlist stage.
	if isBash && IsCommandAllowed(command, p.prefixes) {
		return Decision{Action: Allow, Reason: "matches allowed bash prefix", Stage: StageAllowlist}
	}

	// Stage 3: LLM assessor (optional). The assessor re-runs the deny stages
	// (including user-supplied extra patterns) and applies its own confidence
	// threshold internally; it fails closed to Ask on any error.
	if p.assessor != nil {
		a, err := p.assessor.Assess(ctx, req)
		if err != nil {
			// The assessor contract is to never return an error, but stay
			// fail-closed if that ever changes.
			slog.Warn("authz: assessor returned error, falling through to interactive", "error", err)
			return Decision{Action: Ask, Reason: "assessor unavailable", Stage: StageAssessor}
		}
		switch a.Verdict {
		case VerdictAllow:
			// Optional extra pipeline-level confidence gate.
			if p.allowConfidenceThreshold > 0 && a.Confidence < p.allowConfidenceThreshold {
				return Decision{Action: Ask, Reason: a.Rationale, Stage: StageAssessor}
			}
			return Decision{Action: Allow, Reason: a.Rationale, Stage: StageAssessor}
		case VerdictDeny:
			return Decision{Action: Deny, Reason: a.Rationale, Stage: StageAssessor}
		default: // VerdictAsk (and any unexpected value)
			return Decision{Action: Ask, Reason: a.Rationale, Stage: StageAssessor}
		}
	}

	// Stage 4: nothing approved.
	return Decision{Action: Ask, Reason: "no authorization stage approved the tool call", Stage: StageDefault}
}
