package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/undefinedopcode/ollama-acp/internal/agent"
)

// ToolSubmitResult is the name of the submit_result tool.
const ToolSubmitResult = "submit_result"

// resultSlot is a thread-safe holder for the validated result submitted by the
// agent via the submit_result tool during a step's child session. The tool
// handler writes to it; the engine reads it after the run completes. It is
// per-step (one slot per runAction/runForeach iteration), not per-session.
type resultSlot struct {
	mu     sync.Mutex
	result any
}

// set stores the validated result. Called by the submit_result tool handler.
func (s *resultSlot) set(val any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.result = val
}

// get returns the stored result, or nil if submit_result was never called.
func (s *resultSlot) get() any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.result
}

// buildSubmitResultTool creates the submit_result agent.Tool for a workflow
// step. The tool takes a "result" argument (any JSON value), validates it
// against the schema (required top-level fields when the value is an object),
// and on success stores it in slot. On failure it returns an error so the
// agent sees "Error: …" inside its own turn and can retry. The tool is
// workflow-only — it is never exposed to interactive agents (injected via the
// ExtraTools side channel, bypassing the allowlist).
//
// schema is the list of required top-level field names (same lightweight
// validation as setContextPath's schema check). When nil or empty, any JSON
// value is accepted.
func buildSubmitResultTool(slot *resultSlot, schema []string) agent.Tool {
	desc := "Submit your structured result for this workflow step. " +
		"Call this tool with your JSON answer instead of returning it as text. " +
		"Pass the result as a JSON object (not a JSON string). " +
		"The tool validates the JSON and required fields; if it returns an error, " +
		"fix your response and call it again. Do not return the JSON as plain text."
	if len(schema) > 0 {
		desc += fmt.Sprintf(" Required fields: %v.", schema)
	}
	return agent.Tool{
		Name:        ToolSubmitResult,
		Description: desc,
		Parameters: []byte(`{
  "type": "object",
  "properties": {
    "result": {
      "description": "Your structured result as a JSON value (object or array). Must include all required fields."
    }
  },
  "required": ["result"]
}`),
		Handler: func(ctx context.Context, args map[string]any) (string, error) {
			resultVal, ok := args["result"]
			if !ok {
				return "", fmt.Errorf("submit_result: missing required 'result' argument")
			}
			// Models often pass the result as a JSON-encoded string rather than a
			// structured object (e.g. {"result": "{\"repoClean\":true,...}"} instead
			// of {"result": {"repoClean": true, ...}}). When the value is a string,
			// try to parse it as JSON first; if that succeeds, use the parsed value.
			// If it's a string that isn't valid JSON, treat it as a plain string.
			if s, isStr := resultVal.(string); isStr {
				var parsed any
				if err := json.Unmarshal([]byte(s), &parsed); err == nil {
					resultVal = parsed
				}
			}
			// Re-marshal and re-parse to normalize (the args map may have
			// numbers as float64, etc. — we want a clean JSON value).
			raw, err := json.Marshal(resultVal)
			if err != nil {
				return "", fmt.Errorf("submit_result: could not marshal result: %w", err)
			}
			var parsed any
			if err := json.Unmarshal(raw, &parsed); err != nil {
				return "", fmt.Errorf("submit_result: invalid JSON: %w", err)
			}
			// Schema validation: if the value is an object, check required fields.
			if len(schema) > 0 {
				if obj, ok := parsed.(map[string]any); ok {
					var missing []string
					for _, field := range schema {
						if _, present := obj[field]; !present {
							missing = append(missing, field)
						}
					}
					if len(missing) > 0 {
						return "", fmt.Errorf("submit_result: missing required field(s): %v", missing)
					}
				} else {
					return "", fmt.Errorf("submit_result: expected a JSON object with fields %v, got %T", schema, parsed)
				}
			}
			slot.set(parsed)
			return "Result accepted.", nil
		},
	}
}

// extraToolsForCapture builds the extra tools slice for a step that has a JSON
// capture with a schema. When the capture doesn't warrant a submit_result
// tool (no schema, or text mode), it returns nil.
func extraToolsForCapture(cap *CaptureSpec, slot *resultSlot) []agent.Tool {
	if cap == nil || cap.Parse != CaptureJSON {
		return nil
	}
	// Only inject submit_result when there's a schema to validate against.
	// Text captures and schemaless JSON captures fall back to the legacy
	// parse-the-assistant-text path.
	if len(cap.Schema) == 0 {
		return nil
	}
	return []agent.Tool{buildSubmitResultTool(slot, cap.Schema)}
}

// appendSubmitPrompt wraps the rendered prompt with instructions to call
// submit_result. The instruction appears at BOTH the top (as a heads-up before
// the agent starts working) and the bottom (as a final reminder when the agent
// is done and ready to respond). The top instruction is prepended so it's the
// first thing the agent reads; the bottom reminder is a short nudge that
// re-activates the instruction after all the action steps. Both are added only
// when the submit_result tool was injected (JSON capture with a schema).
func appendSubmitPrompt(prompt string, schema []string) string {
	top := "## IMPORTANT: How to return your result\n\n" +
		"After completing the work below, you MUST call the submit_result " +
		"tool with your answer. The tool takes one argument: \"result\" — a JSON " +
		"object with these required fields: " +
		fmt.Sprintf("%v", schema) + ". " +
		"The tool validates your JSON and required fields. If it returns an " +
		"error, fix your response and call it again. " +
		"Do NOT return the JSON as plain text in your final message — the " +
		"submit_result tool is the ONLY way to submit your answer.\n\n---\n\n"
	bottom := "\n\n---\n\n## Reminder: submit your result\n\n" +
		"You are done with the work. Call the submit_result tool now with your " +
		"JSON result (required fields: " + fmt.Sprintf("%v", schema) + "). " +
		"Do NOT write the JSON as text — call the tool."
	return top + prompt + bottom
}