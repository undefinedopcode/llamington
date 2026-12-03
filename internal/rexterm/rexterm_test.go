package rexterm

import (
	"encoding/base64"
	"os"
	"strings"
	"testing"
)

func decodePairs(t *testing.T, seq string) map[string]string {
	t.Helper()
	if !strings.HasPrefix(seq, "\x1b]7501;") || !strings.HasSuffix(seq, "\x1b\\") {
		t.Fatalf("not an OSC 7501 report: %q", seq)
	}
	body := strings.TrimSuffix(strings.TrimPrefix(seq, "\x1b]7501;"), "\x1b\\")
	out := map[string]string{}
	for _, p := range strings.Split(body, ":") {
		k, v, ok := strings.Cut(p, "=")
		if !ok {
			t.Fatalf("malformed pair %q in %q", p, seq)
		}
		for _, r := range v {
			if !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_.,+/=-", r) {
				t.Fatalf("value %q has %q outside the value set", v, r)
			}
		}
		out[k] = v
	}
	return out
}

func b64(t *testing.T, s string) string {
	t.Helper()
	d, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("bad base64 %q: %v", s, err)
	}
	return string(d)
}

func TestSequenceBlocked(t *testing.T) {
	seq := Status{State: StateBlocked, Kind: KindPermission, App: "llamington",
		Title: "my session", Msg: "Allow bash:\n go test", Progress: -1}.Sequence()
	p := decodePairs(t, seq)
	if p["state"] != "blocked" || p["kind"] != "permission" || p["app"] != "llamington" {
		t.Fatalf("pairs = %v", p)
	}
	if _, ok := p["progress"]; ok {
		t.Fatalf("indeterminate progress must be absent: %v", p)
	}
	if got := b64(t, p["msg"]); got != "Allow bash: go test" {
		t.Fatalf("msg = %q", got)
	}
	if got := b64(t, p["title"]); got != "my session" {
		t.Fatalf("title = %q", got)
	}
}

func TestSequenceKindOnlyWhenBlocked(t *testing.T) {
	p := decodePairs(t, Status{State: StateWorking, Kind: KindQuestion, Progress: 40}.Sequence())
	if _, ok := p["kind"]; ok {
		t.Fatalf("kind sent with working: %v", p)
	}
	if p["progress"] != "40" {
		t.Fatalf("progress = %q", p["progress"])
	}
	p = decodePairs(t, Status{State: StateDone, Progress: 40}.Sequence())
	if _, ok := p["progress"]; ok {
		t.Fatalf("progress sent with done: %v", p)
	}
}

func TestSequenceClearCarriesNoText(t *testing.T) {
	seq := Status{State: StateClear, App: "x", Msg: "bye"}.Sequence()
	if seq != "\x1b]7501;state=clear\x1b\\" {
		t.Fatalf("seq = %q", seq)
	}
}

func TestCleanLineControlAndTruncate(t *testing.T) {
	if got := cleanLine("a\tb\x1b[31m\u0085c", 100); got != "a b [31m c" {
		t.Fatalf("got %q", got)
	}
	long := strings.Repeat("é", 50) // 100 bytes
	got := cleanLine(long, 21)
	if len(got) > 21 || !strings.HasSuffix(got, "…") {
		t.Fatalf("got %q (%d bytes)", got, len(got))
	}
	for _, r := range got {
		if r == 0xFFFD {
			t.Fatalf("cut mid-rune: %q", got)
		}
	}
}

func TestTakeResumeToken(t *testing.T) {
	t.Setenv(ResumeTokenEnv, "abcdefghijklmnopqrstuvwxyz")
	TakeResumeToken()
	if _, ok := os.LookupEnv(ResumeTokenEnv); ok {
		t.Fatal("token still in the environment")
	}
	if ResumeToken() != "abcdefghijklmnopqrstuvwxyz" {
		t.Fatalf("token = %q", ResumeToken())
	}
}

func TestClipboardSequence(t *testing.T) {
	if got := ClipboardSequence("héllo\n"); got != "\x1b]52;c;aMOpbGxvCg==\x1b\\" {
		t.Fatalf("got %q", got)
	}
}
