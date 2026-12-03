package rexterm

import (
	"errors"
	"strings"
	"testing"
)

const specToken = "dummy-token-replace-me"

// The expected sequences are the spec's own examples, whose macs are real
// hashes for this token.
func TestResumeSequenceMatchesSpecExamples(t *testing.T) {
	cases := []struct {
		name string
		r    ResumeReport
		want string
	}{
		{"argv", ResumeReport{PID: 74877, Time: 1795543200, Argv: []string{"nvim", "-S", "/home/user/.local/state/nvim/sessions/8f2c1d.vim"}},
			"pid=74877:time=1795543200:argv=bnZpbQ==,LVM=,L2hvbWUvdXNlci8ubG9jYWwvc3RhdGUvbnZpbS9zZXNzaW9ucy84ZjJjMWQudmlt:mac=9dbb99bfb856749a87563839d7ce9062818d78cf25909db93f309e0cd3b1909b"},
		{"clear", ResumeReport{PID: 74877, Time: 1795543200, Clear: true},
			"pid=74877:time=1795543200:clear=1:mac=c30603369f98fef581a4098be889175b0c74f0641e49f8b25f4326cb38f97c93"},
		{"cwd", ResumeReport{PID: 74877, Time: 1795543200, Argv: []string{"lazygit"}, Cwd: "/home/user/src/project"},
			"pid=74877:time=1795543200:argv=bGF6eWdpdA==:cwd=L2hvbWUvdXNlci9zcmMvcHJvamVjdA==:mac=35cb909805c380336efd3689a125acc774a9dec8422a1d21492ebec06ca758e1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := c.r.Sequence(specToken)
			if err != nil {
				t.Fatal(err)
			}
			if want := "\x1b]7577;" + c.want + "\x1b\\"; got != want {
				t.Fatalf("got  %q\nwant %q", got, want)
			}
		})
	}
}

func TestResumeSequenceRejects(t *testing.T) {
	bad := []ResumeReport{
		{PID: 1, Time: 1, Argv: []string{"./rel"}},
		{PID: 1, Time: 1, Argv: []string{"-flag"}},
		{PID: 1, Time: 1, Argv: []string{"prog", "line\nbreak"}},
		{PID: 1, Time: 1, Argv: []string{"prog"}, Cwd: "relative/dir"},
		{PID: 1, Time: 1},
		{PID: 1, Time: 1, Argv: []string{"prog", strings.Repeat("x", 2000)}},
	}
	for i, r := range bad {
		if _, err := r.Sequence(specToken); !errors.Is(err, ErrResumeUnreportable) {
			t.Errorf("case %d: err = %v, want ErrResumeUnreportable", i, err)
		}
	}
	if _, err := (ResumeReport{PID: 1, Time: 1, Clear: true}).Sequence(""); err == nil {
		t.Error("no token: want an error")
	}
}
