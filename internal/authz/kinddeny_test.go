package authz

import (
	"context"
	"testing"
)

// TestNormalizeEnabledKinds verifies the enabled-kinds normalization: empty
// input defaults to bash-only, destructive tools are stripped out, and bash is
// always covered.
func TestNormalizeEnabledKinds(t *testing.T) {
	t.Run("empty defaults to bash", func(t *testing.T) {
		kinds := NormalizeEnabledKinds(nil)
		if len(kinds) != 1 || !kinds["bash"] {
			t.Fatalf("expected {bash}, got %v", kinds)
		}
	})

	t.Run("explicit kinds kept", func(t *testing.T) {
		kinds := NormalizeEnabledKinds([]string{"bash", "write", "edit", "workflow_start"})
		for _, want := range []string{"bash", "write", "edit", "workflow_start"} {
			if !kinds[want] {
				t.Errorf("missing enabled kind %q in %v", want, kinds)
			}
		}
	})

	t.Run("destructive tools stripped", func(t *testing.T) {
		kinds := NormalizeEnabledKinds([]string{"bash", "delete", "artifact_delete", "memory_forget", "write"})
		if kinds["delete"] {
			t.Error("delete must never be enabled")
		}
		if kinds["artifact_delete"] {
			t.Error("artifact_delete must never be enabled")
		}
		if kinds["memory_forget"] {
			t.Error("memory_forget must never be enabled")
		}
		if !kinds["bash"] || !kinds["write"] {
			t.Errorf("bash/write should remain enabled, got %v", kinds)
		}
	})

	t.Run("only destructive input still covers bash", func(t *testing.T) {
		kinds := NormalizeEnabledKinds([]string{"delete"})
		if len(kinds) != 1 || !kinds["bash"] {
			t.Fatalf("expected {bash}, got %v", kinds)
		}
	})
}

// TestAssessKindDenyDestructive verifies destructive tool names are always
// denied regardless of arguments.
func TestAssessKindDenyDestructive(t *testing.T) {
	for _, name := range []string{"delete", "memory_forget", "undo_edit", "artifact_delete", "cron_delete"} {
		ass := AssessKindDeny(ToolRequest{Name: name, Kind: "edit", Args: map[string]any{"file_path": "src/foo.go"}})
		if ass.Verdict != VerdictDeny {
			t.Errorf("%s: expected Deny, got %s", name, ass.Verdict)
		}
	}
}

// TestAssessKindDenySensitivePath verifies a write/read tool targeting a
// sensitive path (secrets/credentials) is denied.
func TestAssessKindDenySensitivePath(t *testing.T) {
	for _, path := range []string{
		".env",
		"config/.env",
		"/home/user/.ssh/id_rsa",
		"secrets/prod",
		"src/.env",
		"id_ed25519",
	} {
		ass := AssessKindDeny(ToolRequest{Name: "write", Kind: "edit", Args: map[string]any{"file_path": path}})
		if ass.Verdict != VerdictDeny {
			t.Errorf("path %q: expected Deny, got %s", path, ass.Verdict)
		}
	}
}

// TestAssessKindDenyAllowsBenign verifies benign file paths do not trip the
// kind deny stage (returning the zero Assessment, i.e. no hard deny).
func TestAssessKindDenyAllowsBenign(t *testing.T) {
	for _, path := range []string{
		"src/foo.go",
		"/home/user/project/src/foo.go",
		"docs/guide.md",
		"internal/authz/authz.go",
	} {
		ass := AssessKindDeny(ToolRequest{Name: "write", Kind: "edit", Args: map[string]any{"file_path": path}})
		if ass.Verdict == VerdictDeny {
			t.Errorf("path %q: unexpected Deny for a benign path", path)
		}
	}
}

// TestPipelineNonBashRouting verifies the kind-aware pipeline: non-bash tools
// that are destructive are denied before the assessor; benign non-bash tools
// reach the assessor; and without an assessor a non-destructive non-bash tool
// resolves to Ask.
func TestPipelineNonBashRouting(t *testing.T) {
	t.Run("destructive tool denied even with allow-all assessor", func(t *testing.T) {
		p := NewPipeline(WithAssessor(&stubAssessor{ass: Assessment{Verdict: VerdictAllow, Confidence: 1.0}}))
		d := p.Check(context.Background(), ToolRequest{
			Name: "delete", Kind: "delete", Args: map[string]any{"file_path": "x"},
		})
		if d.Action != Deny || d.Stage != StageDenylist {
			t.Fatalf("got action=%s stage=%s, want deny/denylist", d.Action, d.Stage)
		}
	})

	t.Run("sensitive-path write denied", func(t *testing.T) {
		p := NewPipeline(WithAssessor(&stubAssessor{ass: Assessment{Verdict: VerdictAllow, Confidence: 1.0}}))
		d := p.Check(context.Background(), ToolRequest{
			Name: "write", Kind: "edit", Args: map[string]any{"file_path": ".env"},
		})
		if d.Action != Deny || d.Stage != StageDenylist {
			t.Fatalf("got action=%s stage=%s, want deny/denylist", d.Action, d.Stage)
		}
	})

	t.Run("benign non-bash reaches assessor allow", func(t *testing.T) {
		sa := &stubAssessor{ass: Assessment{Verdict: VerdictAllow, Confidence: 1.0}}
		p := NewPipeline(WithAssessor(sa))
		d := p.Check(context.Background(), ToolRequest{
			Name: "workflow_start", Kind: "edit", Args: map[string]any{"name": "build"},
		})
		if d.Action != Allow || d.Stage != StageAssessor {
			t.Fatalf("got action=%s stage=%s, want allow/assessor", d.Action, d.Stage)
		}
		if !sa.called {
			t.Fatal("assessor should have been consulted")
		}
	})

	t.Run("benign non-bash without assessor falls to ask", func(t *testing.T) {
		p := NewPipeline()
		d := p.Check(context.Background(), ToolRequest{
			Name: "write", Kind: "edit", Args: map[string]any{"file_path": "src/foo.go"},
		})
		if d.Action != Ask || d.Stage != StageDefault {
			t.Fatalf("got action=%s stage=%s, want ask/default", d.Action, d.Stage)
		}
	})
}
