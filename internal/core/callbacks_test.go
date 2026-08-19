package core

import "testing"

// TestCanonicalToolKeyNormalizesSerialization is the regression guard for the
// duplicated-ToolCallID bug with the claude code provider: the approval path
// re-marshals the tool input (Go sorts object keys) while OnToolCall carries
// the tool_use block's raw bytes in the provider's original key order. Both
// serializations of the same arguments must map to the same key, or the
// Pending update is minted under an ID that never receives a terminal status
// (the TUI's "running Edit, Edit, Edit..." accumulation).
func TestCanonicalToolKeyNormalizesSerialization(t *testing.T) {
	// Same Edit args, different key order and whitespace.
	providerOrder := `{"file_path":"/tmp/a.go","old_string":"foo","new_string":"bar"}`
	goMarshalOrder := `{"file_path":"/tmp/a.go","new_string":"bar","old_string":"foo"}`
	spaced := `{ "old_string": "foo", "file_path": "/tmp/a.go", "new_string": "bar" }`

	k1 := canonicalToolKey("Edit", providerOrder)
	k2 := canonicalToolKey("Edit", goMarshalOrder)
	k3 := canonicalToolKey("Edit", spaced)
	if k1 != k2 || k1 != k3 {
		t.Errorf("equivalent args produced different keys:\n k1=%q\n k2=%q\n k3=%q", k1, k2, k3)
	}
}

// TestCanonicalToolKeyDistinguishes ensures canonicalization does not collapse
// genuinely different calls: different args, and different tool names with
// identical args, must keep distinct keys.
func TestCanonicalToolKeyDistinguishes(t *testing.T) {
	if canonicalToolKey("Edit", `{"a":1}`) == canonicalToolKey("Edit", `{"a":2}`) {
		t.Error("different args collapsed to the same key")
	}
	if canonicalToolKey("Edit", `{"a":1}`) == canonicalToolKey("Write", `{"a":1}`) {
		t.Error("different tool names collapsed to the same key")
	}
}

// TestCanonicalToolKeyNonJSONFallback ensures non-JSON args fall back to the
// raw string (preserving the pre-canonicalization behaviour).
func TestCanonicalToolKeyNonJSONFallback(t *testing.T) {
	if got := canonicalToolKey("bash", "not json"); got != "bash"+"not json" {
		t.Errorf("non-JSON fallback = %q, want raw concatenation", got)
	}
}
