package workflows

import (
	"os"
	"testing"
)

func TestParseBoardDevLoopYAML(t *testing.T) {
	data, err := os.ReadFile("../../.llamington/workflows/board-dev-loop.yaml")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	w, err := Parse(data)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if w.Name != "board-dev-loop" {
		t.Errorf("name = %q", w.Name)
	}
	if w.Preamble == "" {
		t.Error("preamble should be set")
	}
	if w.StartState != "start" {
		t.Errorf("start = %q", w.StartState)
	}
	// Check foreach states
	triage := w.States["triage"]
	if triage.OnEnter.Kind != ActionForeach {
		t.Errorf("triage kind = %q, want foreach", triage.OnEnter.Kind)
	}
	if triage.OnEnter.Foreach == nil || !triage.OnEnter.Foreach.Parallel {
		t.Error("triage should be parallel foreach")
	}
	implement := w.States["implement"]
	if implement.OnEnter.Kind != ActionForeach {
		t.Errorf("implement kind = %q, want foreach", implement.OnEnter.Kind)
	}
	if implement.OnEnter.Foreach == nil || implement.OnEnter.Foreach.Parallel {
		t.Error("implement should be serial foreach")
	}
	if implement.OnEnter.Foreach.Filter == "" {
		t.Error("implement should have a filter")
	}
	// Check schema validation
	sync := w.States["sync"]
	if sync.OnEnter.Capture == nil || len(sync.OnEnter.Capture.Schema) == 0 {
		t.Error("sync should have schema validation")
	}
	// Check per-step model
	if sync.OnEnter.Model != "granite4" {
		t.Errorf("sync model = %q, want granite4", sync.OnEnter.Model)
	}
	// MCP servers: not set at workflow level (nil = config default includes kandoo)
	if w.MCPServers != nil {
		t.Errorf("workflow MCPServers = %v, want nil (config default)", w.MCPServers)
	}
	t.Logf("OK: %s with %d states, preamble=%d chars", w.Name, len(w.States), len(w.Preamble))
}
