package bridge

import (
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/acp"
	"github.com/undefinedopcode/ollama-acp/internal/transport"
)

// newTestBridge returns a Bridge with the minimal wiring needed to exercise
// auto-mode storage (riskAssessors / autoModeKinds) without a network provider.
func newTestBridge() *Bridge {
	h := transport.NewHandler(transport.NewStdioTransport(nil, nil), nil)
	b := NewBridge(h, BridgeConfig{Model: "ollama:test"})
	return b
}

// TestAutoModeEnabledForDefaultBashOnly verifies that a session enabled with no
// explicit enabledKinds defaults to bash-only eligibility.
func TestAutoModeEnabledForDefaultBashOnly(t *testing.T) {
	b := newTestBridge()
	cfg := &acp.SessionAutoModeConfig{
		Enabled:       true,
		AssessorModel: "ollama:guard",
	}
	if err := b.SetAutoMode("s1", cfg, true); err != nil {
		t.Fatal(err)
	}
	if !b.AutoModeEnabledFor("s1", "bash") {
		t.Error("bash should be eligible by default")
	}
	if b.AutoModeEnabledFor("s1", "write") {
		t.Error("write should NOT be eligible when enabledKinds is empty")
	}
	if b.AutoModeEnabledFor("s1", "delete") {
		t.Error("delete should never be eligible")
	}
}

// TestAutoModeEnabledForExplicitKinds verifies enabledKinds are honored and
// destructive tools are stripped even when explicitly listed.
func TestAutoModeEnabledForExplicitKinds(t *testing.T) {
	b := newTestBridge()
	cfg := &acp.SessionAutoModeConfig{
		Enabled:       true,
		AssessorModel: "ollama:guard",
		EnabledKinds:  []string{"bash", "write", "edit", "workflow_start", "artifact_create", "delete"},
	}
	if err := b.SetAutoMode("s2", cfg, true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bash", "write", "edit", "workflow_start", "artifact_create"} {
		if !b.AutoModeEnabledFor("s2", name) {
			t.Errorf("%s should be eligible", name)
		}
	}
	if b.AutoModeEnabledFor("s2", "delete") {
		t.Error("delete must never be eligible even if listed")
	}
	if b.AutoModeEnabledFor("s2", "cron_schedule") {
		t.Error("cron_schedule should not be eligible when not listed")
	}
}

// TestAutoModeEnabledForOffSession verifies a session without auto mode never
// reports any tool eligible.
func TestAutoModeEnabledForOffSession(t *testing.T) {
	b := newTestBridge()
	if b.AutoModeEnabledFor("s3", "bash") {
		t.Error("bash should not be eligible when auto mode is off")
	}
	// Disabling after enabling clears eligibility.
	cfg := &acp.SessionAutoModeConfig{Enabled: true, AssessorModel: "ollama:guard", EnabledKinds: []string{"write"}}
	if err := b.SetAutoMode("s4", cfg, true); err != nil {
		t.Fatal(err)
	}
	if !b.AutoModeEnabledFor("s4", "write") {
		t.Error("write should be eligible while enabled")
	}
	if err := b.SetAutoMode("s4", cfg, false); err != nil {
		t.Fatal(err)
	}
	if b.AutoModeEnabledFor("s4", "write") {
		t.Error("write should no longer be eligible after disabling")
	}
}
