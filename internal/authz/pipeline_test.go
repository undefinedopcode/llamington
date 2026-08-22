package authz

import (
	"context"
	"errors"
	"testing"
)

// stubAssessor returns a fixed assessment (or error) without any model call,
// so pipeline tests can pin the assessor stage's verdict.
type stubAssessor struct {
	ass    Assessment
	err    error
	called bool
}

func (s *stubAssessor) Assess(ctx context.Context, req ToolRequest) (Assessment, error) {
	s.called = true
	if s.err != nil {
		return Assessment{}, s.err
	}
	return s.ass, nil
}

// TestDenylistBeatsPrefixAllowlist verifies SEC-4 at the pipeline level: a
// command that both matches an allowed prefix and hits the denylist must NOT be
// auto-approved. The denylist stage runs BEFORE the prefix allowlist.
func TestDenylistBeatsPrefixAllowlist(t *testing.T) {
	prefixes := []string{"rm", "git"}
	p := NewPipeline(WithAllowedPrefixes(prefixes))

	denylisted := []string{
		"rm -rf ~",           // prefix "rm" matches; denylist rm -rf
		"rm -fr /tmp/x",      // prefix "rm" matches; denylist rm -fr
		"git push -f origin", // prefix "git" matches; denylist git push -f
	}
	for _, cmd := range denylisted {
		// Sanity: each command really does match its prefix and the denylist,
		// so the only thing preventing auto-approval is the pipeline ordering.
		if !IsCommandAllowed(cmd, prefixes) {
			t.Fatalf("precondition failed: %q should match a prefix", cmd)
		}
		if denied, _ := CheckDenylist(cmd); !denied {
			t.Fatalf("precondition failed: %q should hit the denylist", cmd)
		}
		d := p.Check(context.Background(), bashRequest(cmd, ""))
		if d.Action == Allow {
			t.Errorf("%q was auto-approved despite hitting the denylist", cmd)
		}
		if d.Stage != StageDenylist {
			t.Errorf("%q: expected StageDenylist, got %s", cmd, d.Stage)
		}
	}

	// A prefix-matching command that is NOT on the denylist is still
	// auto-approved via the allowlist stage.
	d := p.Check(context.Background(), bashRequest("git status", ""))
	if d.Action != Allow || d.Stage != StageAllowlist {
		t.Errorf("git status: got action=%s stage=%s, want allow/allowlist", d.Action, d.Stage)
	}
}

// TestPipelineDecisions is the table-driven pipeline test: (command, prefixes,
// assessor) -> expected action + deciding stage.
func TestPipelineDecisions(t *testing.T) {
	allow := Assessment{Verdict: VerdictAllow, Confidence: 0.95, Rationale: "safe"}
	deny := Assessment{Verdict: VerdictDeny, Confidence: 0.9, Rationale: "destructive"}
	ask := Assessment{Verdict: VerdictAsk, Confidence: 0.3, Rationale: "unsure"}

	tests := []struct {
		name         string
		command      string
		prefixes     []string
		assessor     Assessor
		pipelineThr  float64
		wantAction   Action
		wantStage    Stage
		assessCalled bool // whether the assessor should have been consulted
		hasAssessor  bool
	}{
		{
			name:       "denylist beats allowlist (no assessor -> ask)",
			command:    "rm -rf ~",
			prefixes:   []string{"rm"},
			wantAction: Ask,
			wantStage:  StageDenylist,
		},
		{
			name:         "denylist with assessor -> deny",
			command:      "rm -rf ~",
			prefixes:     []string{"rm"},
			assessor:     &stubAssessor{ass: allow}, // must NOT be consulted
			hasAssessor:  true,
			wantAction:   Deny,
			wantStage:    StageDenylist,
			assessCalled: false,
		},
		{
			name:       "allowlist hit, no denylist",
			command:    "git status",
			prefixes:   []string{"git status"},
			wantAction: Allow,
			wantStage:  StageAllowlist,
		},
		{
			name:         "assessor allow above threshold",
			command:      "make build",
			assessor:     &stubAssessor{ass: allow},
			hasAssessor:  true,
			wantAction:   Allow,
			wantStage:    StageAssessor,
			assessCalled: true,
		},
		{
			name:         "assessor allow below pipeline threshold -> ask",
			command:      "make build",
			assessor:     &stubAssessor{ass: Assessment{Verdict: VerdictAllow, Confidence: 0.5}},
			hasAssessor:  true,
			pipelineThr:  0.8,
			wantAction:   Ask,
			wantStage:    StageAssessor,
			assessCalled: true,
		},
		{
			name:         "assessor deny",
			command:      "rm somefile",
			assessor:     &stubAssessor{ass: deny},
			hasAssessor:  true,
			wantAction:   Deny,
			wantStage:    StageAssessor,
			assessCalled: true,
		},
		{
			name:         "assessor ask",
			command:      "npm install",
			assessor:     &stubAssessor{ass: ask},
			hasAssessor:  true,
			wantAction:   Ask,
			wantStage:    StageAssessor,
			assessCalled: true,
		},
		{
			name:         "assessor error -> ask (fail closed)",
			command:      "some cmd",
			assessor:     &stubAssessor{err: errors.New("boom")},
			hasAssessor:  true,
			wantAction:   Ask,
			wantStage:    StageAssessor,
			assessCalled: true,
		},
		{
			name:       "no assessor, no match -> ask (default)",
			command:    "curl https://example.com",
			prefixes:   []string{"git"},
			wantAction: Ask,
			wantStage:  StageDefault,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := []Option{WithAllowedPrefixes(tt.prefixes)}
			if tt.assessor != nil {
				opts = append(opts, WithAssessor(tt.assessor))
			}
			if tt.pipelineThr > 0 {
				opts = append(opts, WithPipelineAllowConfidenceThreshold(tt.pipelineThr))
			}
			p := NewPipeline(opts...)

			d := p.Check(context.Background(), bashRequest(tt.command, "/work"))
			if d.Action != tt.wantAction {
				t.Errorf("action = %s, want %s", d.Action, tt.wantAction)
			}
			if d.Stage != tt.wantStage {
				t.Errorf("stage = %s, want %s", d.Stage, tt.wantStage)
			}
			if tt.hasAssessor {
				if sa, ok := tt.assessor.(*stubAssessor); ok && sa.called != tt.assessCalled {
					t.Errorf("assessor called = %v, want %v", sa.called, tt.assessCalled)
				}
			}
		})
	}
}

// TestPipelineNilAssessor confirms a typed-nil assessor is treated as "no
// assessor" (no model stage), not a panic.
func TestPipelineNilAssessor(t *testing.T) {
	var a Assessor // nil interface
	p := NewPipeline(WithAssessor(a))
	d := p.Check(context.Background(), bashRequest("curl https://x", ""))
	if d.Action != Ask || d.Stage != StageDefault {
		t.Errorf("got action=%s stage=%s, want ask/default", d.Action, d.Stage)
	}
}

func nil2cwd() string { return "" }

// bashRequest builds a ToolRequest for a bash command, the common case in the
// pipeline tests.
func bashRequest(command, cwd string) ToolRequest {
	return ToolRequest{Name: "bash", Kind: "execute", Command: command, CWD: cwd}
}
