package workflows

import "testing"

func TestEncodeParseRestartDirective(t *testing.T) {
	d := RestartDirective{Definition: "board-dev-loop", Inputs: map[string]any{"maxCardsPerRun": float64(1)}, CWD: "/proj"}
	encoded, err := EncodeRestartDirective(d)
	if err != nil {
		t.Fatalf("EncodeRestartDirective: %v", err)
	}
	got, ok, err := ParseRestartDirective(encoded)
	if err != nil {
		t.Fatalf("ParseRestartDirective error: %v", err)
	}
	if !ok {
		t.Fatalf("ParseRestartDirective: ok = false, want true")
	}
	if got.Definition != "board-dev-loop" {
		t.Errorf("Definition = %q, want board-dev-loop", got.Definition)
	}
	if got.CWD != "/proj" {
		t.Errorf("CWD = %q, want /proj", got.CWD)
	}
	if got.Inputs["maxCardsPerRun"] != float64(1) {
		t.Errorf("Inputs[maxCardsPerRun] not carried")
	}
}

func TestParseRestartDirectiveRejectsOrdinaryPrompt(t *testing.T) {
	got, ok, err := ParseRestartDirective("hello world, do some work")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ok {
		t.Fatalf("ok = true for ordinary prompt, want false")
	}
	if got != nil {
		t.Errorf("got non-nil directive for ordinary prompt")
	}
}

func TestEncodeRestartDirectiveRequiresDefinition(t *testing.T) {
	_, err := EncodeRestartDirective(RestartDirective{})
	if err == nil {
		t.Fatalf("expected error for empty definition")
	}
}
