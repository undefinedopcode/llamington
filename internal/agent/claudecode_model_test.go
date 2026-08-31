package agent

import "testing"

// TestClaudeModelSpec verifies prefix stripping for the claude code provider's
// --model flag: "claude:"/"claude-code:" prefixes are stripped, everything else
// passes through, and a bare prefix yields "" (claude's CLI default).
func TestClaudeModelSpec(t *testing.T) {
	cases := []struct{ in, want string }{
		{"claude:", ""},
		{"claude:sonnet", "sonnet"},
		{"claude:claude-opus-4-5", "claude-opus-4-5"},
		{"claude-code:", ""},
		{"claude-code:sonnet-4-5", "sonnet-4-5"},
		{"claude:opus?beta=true", "opus?beta=true"},
		{"ollama:granite", "ollama:granite"}, // no prefix: passthrough
		{"", ""},
	}
	for _, c := range cases {
		if got := ClaudeModelSpec(c.in); got != c.want {
			t.Errorf("ClaudeModelSpec(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestNewProviderClaudeModel verifies the factory routes a "claude:" spec to a
// ClaudeCodeProvider whose Model matches the spec after the prefix.
func TestNewProviderClaudeModel(t *testing.T) {
	p, err := NewProvider("claude:claude-opus-4-5", "", "")
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	ccp, ok := p.(*ClaudeCodeProvider)
	if !ok {
		t.Fatalf("NewProvider returned %T, want *ClaudeCodeProvider", p)
	}
	if got := ccp.Model(); got != "claude-opus-4-5" {
		t.Errorf("provider Model = %q, want claude-opus-4-5", got)
	}
}