package claudetest

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestStreamJSONInitAndPrompt is the spike: it proves we can
//   1. spawn `claude -p --input-format stream-json --output-format stream-json --verbose`,
//   2. send an `initialize` control_request and receive the matching control_response,
//   3. send a user prompt and stream assistant events until the terminal `result` event,
//   4. and read real text back.
//
// It requires ANTHROPIC_API_KEY in the environment (running without --bare
// authenticates via the key or subscription login). It is skipped if the key is
// absent or if `claude` is not on PATH. It is an integration test — it shells
// out to the real CLI — so it's t.Skip-able via the CLAUDETEST_SKIP env var for
// offline CI.
func TestStreamJSONInitAndPrompt(t *testing.T) {
	if os.Getenv("CLAUDETEST_SKIP") != "" {
		t.Skip("CLAUDETEST_SKIP set")
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set (subscription/OAuth login required)")
	}
	if _, err := exec.LookPath(ClaudeBinary); err != nil {
		t.Skipf("claude binary not found on PATH: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	sess, err := Start(ctx, Options{
		Verbose: true,
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer sess.Close()

	// 1. initialize
	initResp, err := sess.Initialize(ctx, 20*time.Second)
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	t.Logf("initialize response: %s", pretty(initResp))

	// 2. send a user prompt
	const prompt = "Reply with exactly the word PONG and nothing else."
	if err := sess.SendUser(prompt); err != nil {
		t.Fatalf("send user: %v", err)
	}

	// 3. read events until the `result` event
	var (
		gotText   string
		gotResult bool
		resultEv  ResultEvent
		eventLog  []string
	)
	for {
		ev, err := sess.Next()
		if err != nil {
			t.Fatalf("read event: %v (after %d events: %s)", err, len(eventLog), strings.Join(eventLog, ", "))
		}
		eventLog = append(eventLog, ev.Type+"/"+ev.Subtype)

		switch ev.Type {
		case "system":
			// system/init etc. — informational; log it.
			t.Logf("system event: subtype=%s", ev.Subtype)
		case "assistant":
			var a AssistantEvent
			if err := json.Unmarshal(ev.Raw, &a); err != nil {
				t.Logf("assistant: parse: %v", err)
				continue
			}
			gotText = a.TextBlocks()
			t.Logf("assistant event: stop_reason=%s text=%q", a.StopReason, gotText)
		case "user":
			// tool_result events — none expected for a no-tools prompt, but tolerate.
			t.Logf("user event (tool result)")
		case "result":
			if err := json.Unmarshal(ev.Raw, &resultEv); err != nil {
				t.Fatalf("parse result: %v", err)
			}
			gotResult = true
			t.Logf("result event: subtype=%s cost=$%.6f turns=%d duration_ms=%d is_error=%v",
				resultEv.Subtype, resultEv.TotalCostUSD, resultEv.NumTurns, resultEv.DurationMS, resultEv.IsError)
		case "control_response":
			t.Logf("control_response (post-init) — ignored")
		default:
			t.Logf("other event: type=%s subtype=%s", ev.Type, ev.Subtype)
		}
		if gotResult {
			break
		}
	}

	// 4. assertions
	if !gotResult {
		t.Fatalf("no result event received")
	}
	if resultEv.IsError {
		t.Fatalf("result was an error: %s", resultEv.UnwrapResult())
	}
	if gotText == "" {
		t.Fatalf("no assistant text captured")
	}
	t.Logf("assistant text: %q", gotText)

	unwrapped := resultEv.UnwrapResult()
	t.Logf("unwrapped result: %q", unwrapped)
	if unwrapped == "" {
		t.Fatalf("result event carried empty unwrapped text")
	}

	// We asked for "PONG"; accept it case-insensitively as a smoke check. Don't
	// hard-assert the model is deterministic — it isn't — but log the mismatch.
	if !strings.Contains(strings.ToUpper(unwrapped), "PONG") {
		t.Logf("note: result did not contain PONG (got %q); model may have added text", unwrapped)
	}
}

func pretty(v json.RawMessage) string {
	var out any
	if err := json.Unmarshal(v, &out); err != nil {
		return string(v)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	return string(b)
}