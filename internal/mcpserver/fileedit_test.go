package mcpserver

import "testing"

func TestExtractFileEditEdit(t *testing.T) {
	fe, ok := extractFileEdit("edit", `{"file_path":"internal/foo.go","old_string":"a","new_string":"b"}`, "", false)
	if !ok {
		t.Fatal("expected ok")
	}
	if fe.Path != "internal/foo.go" || fe.Op != "edit" {
		t.Fatalf("got %+v", fe)
	}
}

func TestExtractFileEditWrite(t *testing.T) {
	fe, ok := extractFileEdit("write", `{"file_path":"cmd/bar/main.go","content":"x"}`, "", false)
	if !ok {
		t.Fatal("expected ok")
	}
	if fe.Path != "cmd/bar/main.go" || fe.Op != "create" {
		t.Fatalf("got %+v", fe)
	}
}

func TestExtractFileEditInsert(t *testing.T) {
	fe, ok := extractFileEdit("insert", `{"file_path":"a.go","line":10,"content":"x"}`, "", false)
	if !ok {
		t.Fatal("expected ok")
	}
	if fe.Path != "a.go" || fe.Op != "insert" {
		t.Fatalf("got %+v", fe)
	}
}

func TestExtractFileEditReplaceLines(t *testing.T) {
	fe, ok := extractFileEdit("replace_lines", `{"file_path":"a.go","start_line":1,"end_line":3,"new_content":"x"}`, "", false)
	if !ok {
		t.Fatal("expected ok")
	}
	if fe.Path != "a.go" || fe.Op != "replace" {
		t.Fatalf("got %+v", fe)
	}
}

func TestExtractFileEditMove(t *testing.T) {
	fe, ok := extractFileEdit("move", `{"src":"a.go","dst":"b.go"}`, "", false)
	if !ok {
		t.Fatal("expected ok")
	}
	if fe.Path != "a.go" || fe.DestPath != "b.go" || fe.Op != "move" {
		t.Fatalf("got %+v", fe)
	}
}

func TestExtractFileEditCopy(t *testing.T) {
	fe, ok := extractFileEdit("copy", `{"src":"a.go","dst":"b.go"}`, "", false)
	if !ok {
		t.Fatal("expected ok")
	}
	if fe.Path != "a.go" || fe.DestPath != "b.go" || fe.Op != "copy" {
		t.Fatalf("got %+v", fe)
	}
}

func TestExtractFileEditDelete(t *testing.T) {
	fe, ok := extractFileEdit("delete", `{"file_path":"a.go"}`, "", false)
	if !ok {
		t.Fatal("expected ok")
	}
	if fe.Path != "a.go" || fe.Op != "delete" {
		t.Fatalf("got %+v", fe)
	}
}

func TestExtractFileEditUndo(t *testing.T) {
	fe, ok := extractFileEdit("undo_edit", `{"file_path":"a.go"}`, "", false)
	if !ok {
		t.Fatal("expected ok")
	}
	if fe.Path != "a.go" || fe.Op != "undo" {
		t.Fatalf("got %+v", fe)
	}
}

func TestExtractFileEditStrReplaceEditor(t *testing.T) {
	fe, ok := extractFileEdit("str_replace_editor", `{"command":"str_replace","file_path":"a.go","old_str":"x","new_str":"y"}`, "", false)
	if !ok {
		t.Fatal("expected ok")
	}
	if fe.Path != "a.go" || fe.Op != "edit" {
		t.Fatalf("got %+v", fe)
	}
}

func TestExtractFileEditStrReplaceEditorInsert(t *testing.T) {
	fe, ok := extractFileEdit("str_replace_editor", `{"command":"insert","file_path":"a.go","insert_line":5,"new_str":"y"}`, "", false)
	if !ok {
		t.Fatal("expected ok")
	}
	if fe.Path != "a.go" || fe.Op != "insert" {
		t.Fatalf("got %+v", fe)
	}
}

func TestExtractFileEditStrReplaceEditorViewRejected(t *testing.T) {
	if _, ok := extractFileEdit("str_replace_editor", `{"command":"view","file_path":"a.go"}`, "", false); ok {
		t.Fatal("view command should not produce a file edit")
	}
}

func TestExtractFileEditReadOnlyTool(t *testing.T) {
	if _, ok := extractFileEdit("read", `{"file_path":"a.go"}`, "", false); ok {
		t.Fatal("read tool should not produce a file edit")
	}
	if _, ok := extractFileEdit("grep", `{"pattern":"x"}`, "", false); ok {
		t.Fatal("grep tool should not produce a file edit")
	}
}

func TestExtractFileEditBadJSON(t *testing.T) {
	if _, ok := extractFileEdit("edit", `{not json`, "", false); ok {
		t.Fatal("bad JSON should not produce a file edit")
	}
}

func TestExtractFileEditMissingPath(t *testing.T) {
	if _, ok := extractFileEdit("edit", `{"old_string":"a"}`, "", false); ok {
		t.Fatal("missing path should not produce a file edit")
	}
}

func TestExtractFileEditMoveMissingDst(t *testing.T) {
	if _, ok := extractFileEdit("move", `{"src":"a.go"}`, "", false); ok {
		t.Fatal("move without dst should not produce a file edit")
	}
}

func TestExtractFileEditUnknownTool(t *testing.T) {
	if _, ok := extractFileEdit("bash", `{"command":"rm -rf x"}`, "", false); ok {
		t.Fatal("unknown tool should not produce a file edit")
	}
}