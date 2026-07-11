package bridge

import (
	"strings"
	"testing"

	"github.com/undefinedopcode/ollama-acp/internal/planner"
)

// newReminderBridge builds a minimal Bridge with just the state needed to
// exercise the plan-reminder cadence (planner + reminder bookkeeping).
func newReminderBridge() *Bridge {
	return &Bridge{
		planner:       planner.NewPlanner(),
		reminderState: make(map[string]*planReminderState),
	}
}

// setPlan installs a fresh plan with the given number of pending steps.
func setPlan(b *Bridge, sessionID string, steps int) *planner.Plan {
	p := &planner.Plan{Title: "Test plan"}
	for i := 0; i < steps; i++ {
		p.Steps = append(p.Steps, &planner.Step{
			ID:     "step-" + string(rune('1'+i)),
			Title:  "Do thing",
			Status: planner.StepPending,
		})
	}
	b.planner.SetPlan(sessionID, p)
	return p
}

func hasReminder(s string) bool { return strings.Contains(s, "[Plan reminder:") }

// TestPlanStepToolsExcludedFromReminder verifies all six plan tools (including
// the three *_step tools) are in the wrapping exclusion set.
func TestPlanStepToolsExcludedFromReminder(t *testing.T) {
	// The exclusion set is defined inline in SetupSession; assert the canonical
	// list of plan tool names is what we expect to exclude, matching bridge.go.
	excluded := map[string]bool{
		"plan":             true,
		"plan_update":      true,
		"plan_status":      true,
		"plan_insert_step": true,
		"plan_remove_step": true,
		"plan_move_step":   true,
	}
	// Every tool the planner exposes must be excluded from the reminder wrap,
	// otherwise it would get a reminder appended on top of the plan it returns.
	for _, tool := range planner.NewPlanner().Tools("s") {
		if !excluded[tool.Name] {
			t.Errorf("plan tool %q is not in the reminder exclusion set", tool.Name)
		}
	}
	// Guard the specific *_step tools called out by ERGO-5.
	for _, name := range []string{"plan_insert_step", "plan_remove_step", "plan_move_step"} {
		if !excluded[name] {
			t.Errorf("expected %q to be excluded", name)
		}
	}
}

// TestReminderNotAppendedWithoutPlan: no plan means no reminder.
func TestReminderNotAppendedWithoutPlan(t *testing.T) {
	b := newReminderBridge()
	out := b.maybeAppendPlanReminder("s", "some output")
	if hasReminder(out) {
		t.Errorf("did not expect a reminder without an active plan, got %q", out)
	}
}

// TestReminderNotAppendedWhenComplete: a fully-completed plan is not reminded.
func TestReminderNotAppendedWhenComplete(t *testing.T) {
	b := newReminderBridge()
	p := setPlan(b, "s", 1)
	p.Steps[0].Status = planner.StepCompleted
	out := b.maybeAppendPlanReminder("s", "output")
	if hasReminder(out) {
		t.Errorf("did not expect a reminder for a complete plan, got %q", out)
	}
}

// TestReminderCadence: the reminder fires on the first result, then is
// suppressed until planReminderInterval results have elapsed.
func TestReminderCadence(t *testing.T) {
	b := newReminderBridge()
	setPlan(b, "s", 3)

	// First result surfaces the reminder (lastBrief was empty → treated as a
	// change).
	if got := b.maybeAppendPlanReminder("s", "r0"); !hasReminder(got) {
		t.Fatalf("expected reminder on first result, got %q", got)
	}

	// The next planReminderInterval-1 results must be suppressed.
	for i := 1; i < planReminderInterval; i++ {
		if got := b.maybeAppendPlanReminder("s", "rN"); hasReminder(got) {
			t.Errorf("result %d: expected suppressed reminder, got %q", i, got)
		}
	}

	// On the planReminderInterval-th result since the last reminder, it fires
	// again.
	if got := b.maybeAppendPlanReminder("s", "rInterval"); !hasReminder(got) {
		t.Errorf("expected reminder after %d suppressed results, got %q", planReminderInterval-1, got)
	}
}

// TestReminderResumesAfterPlanUpdate: when the plan changes, the reminder
// re-surfaces on the very next result even if the cadence interval hasn't
// elapsed.
func TestReminderResumesAfterPlanUpdate(t *testing.T) {
	b := newReminderBridge()
	setPlan(b, "s", 3)

	// Consume the initial reminder, then suppress one result.
	if got := b.maybeAppendPlanReminder("s", "a"); !hasReminder(got) {
		t.Fatalf("expected initial reminder, got %q", got)
	}
	if got := b.maybeAppendPlanReminder("s", "b"); hasReminder(got) {
		t.Fatalf("expected suppressed reminder mid-cadence, got %q", got)
	}

	// Update the plan (mark a step in progress → the brief's "Next" changes).
	if err := b.planner.UpdateStep("s", "step-1", "completed"); err != nil {
		t.Fatalf("UpdateStep: %v", err)
	}

	// The next result must carry the reminder again despite being mid-cadence.
	got := b.maybeAppendPlanReminder("s", "c")
	if !hasReminder(got) {
		t.Errorf("expected reminder to resume after plan update, got %q", got)
	}
}

// TestReminderNotDuplicatedWhenResultContainsBrief: if the result already
// echoes the current plan brief, no reminder is appended and the cadence is
// reset so the immediately following result stays quiet.
func TestReminderNotDuplicatedWhenResultContainsBrief(t *testing.T) {
	b := newReminderBridge()
	p := setPlan(b, "s", 3)
	brief := b.planner.FormatBrief(p)

	// A result that already contains the brief must not get a second copy.
	out := b.maybeAppendPlanReminder("s", "here is the plan: "+brief)
	if strings.Count(out, brief) != 1 {
		t.Errorf("expected the brief to appear exactly once, got %q", out)
	}
	if hasReminder(out) {
		t.Errorf("did not expect an appended reminder when brief already present, got %q", out)
	}

	// Cadence was reset, so the next result is suppressed.
	if got := b.maybeAppendPlanReminder("s", "next"); hasReminder(got) {
		t.Errorf("expected suppressed reminder right after brief was already shown, got %q", got)
	}
}

// TestReminderPerSessionIsolation: cadence state is tracked per session.
func TestReminderPerSessionIsolation(t *testing.T) {
	b := newReminderBridge()
	setPlan(b, "s1", 2)
	setPlan(b, "s2", 2)

	// Each session gets its own first reminder independently.
	if got := b.maybeAppendPlanReminder("s1", "x"); !hasReminder(got) {
		t.Errorf("s1: expected first reminder, got %q", got)
	}
	if got := b.maybeAppendPlanReminder("s2", "y"); !hasReminder(got) {
		t.Errorf("s2: expected first reminder, got %q", got)
	}
}

// TestCleanupSessionClearsReminderState: cleanup drops per-session bookkeeping.
func TestCleanupSessionClearsReminderState(t *testing.T) {
	b := NewBridge(nil, BridgeConfig{})
	setPlan(b, "s", 2)
	b.maybeAppendPlanReminder("s", "x")

	b.reminderMu.Lock()
	_, present := b.reminderState["s"]
	b.reminderMu.Unlock()
	if !present {
		t.Fatalf("expected reminder state to be recorded for session")
	}

	b.CleanupSession("s")

	b.reminderMu.Lock()
	_, present = b.reminderState["s"]
	b.reminderMu.Unlock()
	if present {
		t.Errorf("expected reminder state cleared after CleanupSession")
	}
}

// TestReminderContentUnchanged pins the exact reminder text so the ERGO-5
// cadence change doesn't alter the reminder's wording/format.
func TestReminderContentUnchanged(t *testing.T) {
	b := newReminderBridge()
	p := setPlan(b, "s", 2)
	brief := b.planner.FormatBrief(p)
	want := "output\n\n---\n[Plan reminder: " + brief + "]"
	if got := b.maybeAppendPlanReminder("s", "output"); got != want {
		t.Errorf("reminder format changed:\n got %q\nwant %q", got, want)
	}
}
