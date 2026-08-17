package workflows

import (
	"context"
	"testing"
)

// TestSubmitResultAcceptsObject verifies the tool accepts a structured object
// passed as the "result" argument and stores it in the slot.
func TestSubmitResultAcceptsObject(t *testing.T) {
	slot := &resultSlot{}
	tool := buildSubmitResultTool(slot, []string{"repoClean", "currentBranch", "cards", "report"})

	_, err := tool.Handler(context.Background(), map[string]any{
		"result": map[string]any{
			"repoClean":     true,
			"currentBranch": "main",
			"cards":         []any{},
			"report":        "all good",
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := slot.get()
	obj, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("slot value is %T, want map[string]any", got)
	}
	if obj["repoClean"] != true {
		t.Errorf("repoClean = %v, want true", obj["repoClean"])
	}
	if obj["currentBranch"] != "main" {
		t.Errorf("currentBranch = %v, want main", obj["currentBranch"])
	}
}

// TestSubmitResultAcceptsJSONString verifies the tool accepts a JSON-encoded
// string as the "result" argument. Many models (especially through Ollama)
// serialize complex tool arguments as strings rather than structured objects.
func TestSubmitResultAcceptsJSONString(t *testing.T) {
	slot := &resultSlot{}
	tool := buildSubmitResultTool(slot, []string{"repoClean", "currentBranch", "cards", "report"})

	// The model passes the JSON as a string value, not a structured object.
	jsonStr := `{"repoClean": true, "currentBranch": "main", "cards": [], "report": "ok"}`
	_, err := tool.Handler(context.Background(), map[string]any{
		"result": jsonStr,
	})
	if err != nil {
		t.Fatalf("unexpected error for string-encoded JSON: %v", err)
	}
	got := slot.get()
	obj, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("slot value is %T, want map[string]any (string should have been parsed)", got)
	}
	if obj["repoClean"] != true {
		t.Errorf("repoClean = %v, want true", obj["repoClean"])
	}
}

// TestSubmitResultRejectsMissingField verifies schema validation catches
// missing required fields.
func TestSubmitResultRejectsMissingField(t *testing.T) {
	slot := &resultSlot{}
	tool := buildSubmitResultTool(slot, []string{"repoClean", "currentBranch", "cards", "report"})

	_, err := tool.Handler(context.Background(), map[string]any{
		"result": map[string]any{
			"repoClean":     true,
			"currentBranch": "main",
			// missing: cards, report
		},
	})
	if err == nil {
		t.Fatal("expected error for missing fields, got nil")
	}
}