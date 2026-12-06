package acptools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

// resetJournal clears the process-global edit journal so tests don't leak
// snapshots into one another.
func resetJournal(t *testing.T) {
	t.Helper()
	editJournal.Lock()
	editJournal.m = make(map[string]*journalEntry)
	editJournal.order = nil
	editJournal.Unlock()
}

// TestJournalNewFileClassifiedAsAbsent verifies a non-existent path is recorded
// as existed=false (so a restore deletes the freshly-created file).
func TestJournalNewFileClassifiedAsAbsent(t *testing.T) {
	resetJournal(t)
	dir := t.TempDir()
	p := filepath.Join(dir, "new.txt")

	snapshotBeforeEdit(p)
	entry, ok := popSnapshot(p)
	if !ok {
		t.Fatal("expected a journal entry")
	}
	if entry.existed {
		t.Errorf("existed = true, want false for a non-existent file")
	}
	if entry.unreadable {
		t.Errorf("unreadable = true, want false for a genuinely-absent file")
	}
}

// TestRestoreDeletesNewFile verifies restore removes a file that did not exist
// before the edit (existed=false sentinel).
func TestRestoreDeletesNewFile(t *testing.T) {
	resetJournal(t)
	dir := t.TempDir()
	withCWD(t, dir)
	p := filepath.Join(dir, "created.txt")

	// Snapshot before the file exists, then create it (simulating a write).
	snapshotBeforeEdit(p)
	if err := os.WriteFile(p, []byte("brand new"), 0644); err != nil {
		t.Fatal(err)
	}

	res, err := handleUndoEdit(context.Background(), mkReq(map[string]any{"file_path": "created.txt"}))
	if err != nil {
		t.Fatalf("restore err: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error: %q", resultText(t, res))
	}
	if _, err := os.Lstat(p); !os.IsNotExist(err) {
		t.Errorf("expected file to be deleted, stat err = %v", err)
	}
}

// TestJournalExistingUnreadableFileNotClassifiedAsAbsent is the core TOOL-4(a)
// fix: an existing-but-unreadable file must NOT get the "did not exist"
// sentinel, so a later restore does not DELETE it.
func TestJournalExistingUnreadableFileNotClassifiedAsAbsent(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: chmod 000 is still readable")
	}
	resetJournal(t)
	dir := t.TempDir()
	withCWD(t, dir)
	p := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(p, []byte("important data"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(p, 0644) })

	snapshotBeforeEdit(p)

	editJournal.Lock()
	entry := editJournal.m[p]
	editJournal.Unlock()
	if entry == nil {
		t.Fatal("expected a journal entry")
	}
	if !entry.existed {
		t.Errorf("existed = false, want true (file exists, just unreadable)")
	}
	if !entry.unreadable {
		t.Errorf("unreadable = false, want true")
	}

	// Restore must NOT delete the real file. With no git repo the unreadable
	// branch falls back to git-undo (which fails), but the file survives.
	_, _ = handleUndoEdit(context.Background(), mkReq(map[string]any{"file_path": "secret.txt"}))
	if _, err := os.Lstat(p); err != nil {
		t.Errorf("existing file was destroyed by restore: %v", err)
	}
}

// TestUndoClearsJournalThenRestoreDoesNotResurrect is the TOOL-4(b) fix:
// after `undo` git-reverts a file, a subsequent restore_last_edit must not
// write stale pre-edit journal content over the git-restored version.
func TestUndoClearsJournalThenRestoreDoesNotResurrect(t *testing.T) {
	resetJournal(t)
	dir := t.TempDir()
	withCWD(t, dir)

	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init")
	run("config", "user.email", "t@example.com")
	run("config", "user.name", "t")

	p := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(p, []byte("committed\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("commit", "-m", "init")

	// Uncommitted baseline present BEFORE the agent session — this is the
	// content the journal will capture, and it differs from HEAD.
	if err := os.WriteFile(p, []byte("uncommitted-baseline\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Agent edit: snapshot the pre-edit (uncommitted) content, then overwrite.
	snapshotBeforeEdit(p)
	if err := os.WriteFile(p, []byte("agent-edit\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Undo via git → file returns to HEAD ("committed") and journal is cleared.
	res, err := handleUndo(context.Background(), mkReq(map[string]any{"file_path": "a.txt"}))
	if err != nil {
		t.Fatalf("undo err: %v", err)
	}
	if res.IsError {
		t.Fatalf("undo failed: %q", resultText(t, res))
	}
	if got := content(t, p); got != "committed\n" {
		t.Fatalf("after undo, file = %q, want committed", got)
	}

	// Journal must have been cleared by undo.
	editJournal.Lock()
	_, still := editJournal.m[p]
	editJournal.Unlock()
	if still {
		t.Errorf("journal entry not cleared by undo")
	}

	// Restore-after-undo must NOT resurrect "uncommitted-baseline". With the
	// journal cleared it falls back to git-undo, keeping "committed".
	res, err = handleUndoEdit(context.Background(), mkReq(map[string]any{"file_path": "a.txt"}))
	if err != nil {
		t.Fatalf("restore err: %v", err)
	}
	if res.IsError {
		t.Fatalf("restore failed: %q", resultText(t, res))
	}
	if got := content(t, p); got == "uncommitted-baseline\n" {
		t.Errorf("restore resurrected stale journal content over git-restored version")
	}
	if got := content(t, p); got != "committed\n" {
		t.Errorf("file = %q, want committed", got)
	}
}

// TestUndoEditToolName pins the merged tool's advertised name so the bridge's
// toolKinds/toolDescriptions entries and any model-facing docs stay in sync.
func TestUndoEditToolName(t *testing.T) {
	if got := undoEditTool().Name; got != "undo_edit" {
		t.Errorf("undo_edit tool name = %q, want undo_edit", got)
	}
}

// TestUndoEditJournalFirst verifies undo_edit prefers the journal snapshot over
// git: in a git repo where HEAD and the pre-edit working copy differ, restoring
// must recover the pre-edit working copy (journal) — not the committed version
// (git). This is the merged tool's core "journal-first, git-fallback" contract.
func TestUndoEditJournalFirst(t *testing.T) {
	resetJournal(t)
	dir := t.TempDir()
	withCWD(t, dir)

	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init")
	run("config", "user.email", "t@example.com")
	run("config", "user.name", "t")

	p := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(p, []byte("committed\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("commit", "-m", "init")

	// Pre-edit working copy differs from HEAD; this is what the journal captures.
	if err := os.WriteFile(p, []byte("working-copy\n"), 0644); err != nil {
		t.Fatal(err)
	}
	snapshotBeforeEdit(p)
	if err := os.WriteFile(p, []byte("agent-edit\n"), 0644); err != nil {
		t.Fatal(err)
	}

	res, err := handleUndoEdit(context.Background(), mkReq(map[string]any{"file_path": "a.txt"}))
	if err != nil {
		t.Fatalf("undo_edit err: %v", err)
	}
	if res.IsError {
		t.Fatalf("undo_edit failed: %q", resultText(t, res))
	}
	if got := content(t, p); got != "working-copy\n" {
		t.Errorf("undo_edit restored %q, want the journal (working-copy) not git HEAD", got)
	}
}

// TestJournalLRUEviction verifies the journal caps entry count and evicts the
// least-recently-snapshotted paths.
func TestJournalLRUEviction(t *testing.T) {
	resetJournal(t)
	dir := t.TempDir()

	total := journalMaxEntries + 10
	var paths []string
	for i := 0; i < total; i++ {
		p := filepath.Join(dir, "f"+strconv.Itoa(i)+".txt")
		if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
		snapshotBeforeEdit(p)
	}

	editJournal.Lock()
	n := len(editJournal.m)
	orderN := len(editJournal.order)
	editJournal.Unlock()
	if n > journalMaxEntries {
		t.Errorf("journal holds %d entries, want <= %d", n, journalMaxEntries)
	}
	if orderN != n {
		t.Errorf("order slice (%d) out of sync with map (%d)", orderN, n)
	}

	// The earliest paths should have been evicted; the most recent retained.
	if _, ok := popSnapshot(paths[0]); ok {
		t.Errorf("oldest snapshot should have been evicted")
	}
	if _, ok := popSnapshot(paths[total-1]); !ok {
		t.Errorf("most recent snapshot should be retained")
	}
}
