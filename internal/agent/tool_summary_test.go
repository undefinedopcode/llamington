package agent

import (
	"strings"
	"testing"
)

func TestToolSummarizerGitStatus(t *testing.T) {
	ts := NewToolSummarizer()

	output := `On branch feature/agent-loop
Your branch is ahead of 'origin/main' by 3 commits.
  (use "git push" to publish your local commits)

Changes to be committed:
  (use "git restore --staged <file>..." to unstage)
        new file:   internal/agent/agent.go
        new file:   internal/agent/context.go
        new file:   internal/agent/mcp.go
        modified:   internal/bridge/bridge.go

Changes not staged for commit:
  (use "git add <file>..." to update what will be committed)
        modified:   internal/agent/ollama.go

Untracked files:
  (use "git add <file>..." to include in what will be committed)
        internal/agent/context_test.go
        docs/
`

	summary, kind, ok := ts.Summarize("bash", output)
	if !ok {
		t.Fatal("expected git status to be detected")
	}
	if kind != summaryKindReport {
		t.Errorf("git status should be report kind, got %q", kind)
	}

	t.Logf("Summary: %s", summary)

	// Should contain key info
	if !strings.Contains(summary, "feature/agent-loop") {
		t.Error("should contain branch name")
	}
	if !strings.Contains(summary, "ahead") {
		t.Error("should mention ahead status")
	}
	if !strings.Contains(summary, "staged") {
		t.Error("should mention staged files")
	}
}

func TestToolSummarizerGitDiff(t *testing.T) {
	ts := NewToolSummarizer()

	output := `diff --git a/internal/agent/agent.go b/internal/agent/agent.go
index 1234567..abcdefg 100644
--- a/internal/agent/agent.go
+++ b/internal/agent/agent.go
@@ -1,5 +1,10 @@
 package agent

+import "context"
+
+// Agent handles the loop
+type Agent struct {
+    provider Provider
+}
-// old comment
`

	summary, _, ok := ts.Summarize("bash", output)
	if !ok {
		t.Fatal("expected git diff to be detected")
	}

	t.Logf("Summary: %s", summary)

	if !strings.Contains(summary, "agent.go") {
		t.Error("should contain filename")
	}
	if !strings.Contains(summary, "+") && !strings.Contains(summary, "-") {
		t.Error("should contain line counts")
	}
}

func TestToolSummarizerFileList(t *testing.T) {
	ts := NewToolSummarizer()

	output := `./cmd/ollama-acp/main.go
./cmd/ollama-acp-tools/main.go
./internal/agent/agent.go
./internal/agent/context.go
./internal/agent/mcp.go
./internal/agent/ollama.go
./internal/agent/openai.go
./internal/agent/types.go
./internal/bridge/bridge.go
./internal/bridge/permissions.go
`

	summary, kind, ok := ts.Summarize("bash", output)
	if !ok {
		t.Fatal("expected file list to be detected")
	}
	if kind != summaryKindListing {
		t.Errorf("file list should be listing kind, got %q", kind)
	}

	t.Logf("Summary: %s", summary)

	if !strings.Contains(summary, "10 files") {
		t.Error("should contain file count")
	}
	if !strings.Contains(summary, ".go") {
		t.Error("should mention .go extension")
	}
}

func TestToolSummarizerGoTest(t *testing.T) {
	ts := NewToolSummarizer()

	output := `=== RUN   TestAgentBasicPrompt
--- PASS: TestAgentBasicPrompt (0.00s)
=== RUN   TestAgentWithToolCall
--- PASS: TestAgentWithToolCall (0.00s)
=== RUN   TestContextManager
--- PASS: TestContextManager (0.00s)
=== RUN   TestFailing
--- FAIL: TestFailing (0.01s)
FAIL
`

	summary, _, ok := ts.Summarize("bash", output)
	if !ok {
		t.Fatal("expected go test to be detected")
	}

	t.Logf("Summary: %s", summary)

	if !strings.Contains(summary, "3 passed") {
		t.Error("should show passed count")
	}
	if !strings.Contains(summary, "1 failed") {
		t.Error("should show failed count")
	}
}

func TestToolSummarizerGrep(t *testing.T) {
	ts := NewToolSummarizer()

	output := `internal/agent/agent.go:15:type Agent struct {
internal/agent/agent.go:45:func NewAgent() *Agent {
internal/agent/context.go:10:// ContextManager handles
internal/bridge/bridge.go:20:type Bridge struct {
`

	summary, kind, ok := ts.Summarize("bash", output)
	if !ok {
		t.Fatal("expected grep to be detected")
	}
	if kind != summaryKindListing {
		t.Errorf("grep should be listing kind, got %q", kind)
	}

	t.Logf("Summary: %s", summary)

	if !strings.Contains(summary, "4 matches") {
		t.Error("should show match count")
	}
	if !strings.Contains(summary, "3 files") {
		t.Error("should show file count")
	}
}

func TestToolSummarizerGoBuild(t *testing.T) {
	ts := NewToolSummarizer()

	// Success case
	summary, _, ok := ts.Summarize("bash", "")
	if ok && strings.Contains(summary, "succeeded") {
		t.Logf("Empty output: %s", summary)
	}

	// Failure case
	output := `# github.com/example/pkg
./main.go:10:5: undefined: foo
./main.go:15:10: cannot use x (type int) as string
`
	summary, _, ok = ts.Summarize("bash", output)
	if !ok {
		t.Fatal("expected go build error to be detected")
	}

	t.Logf("Summary: %s", summary)

	if !strings.Contains(summary, "failed") {
		t.Error("should indicate failure")
	}
	if !strings.Contains(summary, "2 errors") {
		t.Error("should show error count")
	}
}

// TestToolSummarizerDoesNotMisdetectFind is a regression test for the old
// detectFind heuristic, which fired on ANY bash output whose first character was
// '/' or './'. That destroyed results like `cat /etc/hosts`, `which cat`, and
// `pwd` by replacing them with a bogus "[Summarized] N files" line.
func TestToolSummarizerDoesNotMisdetectFind(t *testing.T) {
	ts := NewToolSummarizer()

	cases := []struct {
		name   string
		output string
	}{
		{
			name: "cat /etc/hosts contents",
			output: "/etc/hosts\n" +
				"127.0.0.1 localhost\n" +
				"::1 localhost ip6-localhost\n" +
				"192.168.1.10 devbox\n",
		},
		{
			name:   "which output (single path)",
			output: "/usr/bin/cat\n",
		},
		{
			name:   "pwd output",
			output: "/home/user/projects/ollama-acp\n",
		},
		{
			name: "absolute-path find output (spaces would break, but these are paths)",
			// Even a plausible listing of absolute paths is not summarized via the
			// generic bash heuristic — only "./"-prefixed uniform output is.
			output: "/home/user/a.go\n/home/user/b.go\n/home/user/c.go\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if detectFind("bash", tc.output) {
				t.Errorf("detectFind must not fire on %q", tc.output)
			}
			summary, kind, ok := ts.Summarize("bash", tc.output)
			if ok && kind == summaryKindListing && strings.Contains(summary, "files") {
				t.Errorf("output was wrongly summarized as a file listing: %q", summary)
			}
		})
	}
}

// TestToolSummarizerFindByToolName verifies that a genuine find/glob tool name is
// still treated as a file listing even without the strict "./" output shape.
func TestToolSummarizerFindByToolName(t *testing.T) {
	if !detectFind("find", "/home/user/a.go\n/home/user/b.go\n") {
		t.Error("explicit find tool should be detected as a file listing")
	}
	if !detectFind("glob", "src/main.go\nsrc/util.go\n") {
		t.Error("explicit glob tool should be detected as a file listing")
	}
}
