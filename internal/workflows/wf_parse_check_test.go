package workflows

import (
	"os"
	"strings"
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
		if sync.OnEnter.Model != "glm-5.2" {
			t.Errorf("sync model = %q, want glm-5.2", sync.OnEnter.Model)
		}
		// "grok" label is a first-match override on per-card steps.
		for _, name := range []string{"triage", "implement", "review"} {
			s := w.States[name]
			if len(s.OnEnter.ModelRoutes) == 0 {
				t.Errorf("%s: expected model_routes for grok override", name)
				continue
			}
			if s.OnEnter.ModelRoutes[0].Model != "grok" {
				t.Errorf("%s first route model = %q, want grok", name, s.OnEnter.ModelRoutes[0].Model)
			}
			if s.OnEnter.ModelRoutes[0].When == "" || !strings.Contains(s.OnEnter.ModelRoutes[0].When, "grok") {
				t.Errorf("%s first route when = %q, want a grok-label condition", name, s.OnEnter.ModelRoutes[0].When)
			}
		}
	// MCP servers: not set at workflow level (nil = config default includes kandoo)
	if w.MCPServers != nil {
		t.Errorf("workflow MCPServers = %v, want nil (config default)", w.MCPServers)
	}
	t.Logf("OK: %s with %d states, preamble=%d chars", w.Name, len(w.States), len(w.Preamble))
}
