package agent

import (
	"os"
	"testing"
)

// TestMain lets the test binary double as the fake claude CLI: when the
// provider spawns it with FAKE_CLAUDE_MODE=1 (see fakeClaudeBinary), the
// binary runs fakeClaudeMain instead of the tests. This is the standard Go
// test-binary self-exec pattern for faking subprocesses.
func TestMain(m *testing.M) {
	os.Exit(maybeFakeClaude(m))
}
