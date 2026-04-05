package llamington

import (
	"testing"
)

func TestDiffLinesIdentical(t *testing.T) {
	lines := []string{"a", "b", "c"}
	ops := diffLines(lines, lines)
	if len(ops) != 3 {
		t.Fatalf("expected 3 ops, got %d", len(ops))
	}
	for i, op := range ops {
		if op.Kind != DiffEqual {
			t.Errorf("op[%d]: expected DiffEqual, got %d", i, op.Kind)
		}
		if op.Content != lines[i] {
			t.Errorf("op[%d]: expected %q, got %q", i, lines[i], op.Content)
		}
	}
}

func TestDiffLinesSingleChangeInMiddle(t *testing.T) {
	old := []string{"a", "b", "c", "d", "e"}
	new := []string{"a", "b", "X", "d", "e"}
	ops := diffLines(old, new)

	expected := []DiffOp{
		{DiffEqual, "a"},
		{DiffEqual, "b"},
		{DiffDelete, "c"},
		{DiffInsert, "X"},
		{DiffEqual, "d"},
		{DiffEqual, "e"},
	}
	if len(ops) != len(expected) {
		t.Fatalf("expected %d ops, got %d: %+v", len(expected), len(ops), ops)
	}
	for i, exp := range expected {
		if ops[i].Kind != exp.Kind || ops[i].Content != exp.Content {
			t.Errorf("op[%d]: expected {%d, %q}, got {%d, %q}", i, exp.Kind, exp.Content, ops[i].Kind, ops[i].Content)
		}
	}
}

func TestDiffLinesAllDifferent(t *testing.T) {
	old := []string{"a", "b", "c"}
	new := []string{"x", "y", "z"}
	ops := diffLines(old, new)

	// With no common lines, should be all deletes then all inserts
	deletes := 0
	inserts := 0
	for _, op := range ops {
		switch op.Kind {
		case DiffDelete:
			deletes++
		case DiffInsert:
			inserts++
		case DiffEqual:
			t.Error("unexpected DiffEqual for completely different inputs")
		}
	}
	if deletes != 3 {
		t.Errorf("expected 3 deletes, got %d", deletes)
	}
	if inserts != 3 {
		t.Errorf("expected 3 inserts, got %d", inserts)
	}
}

func TestDiffLinesInsertOnly(t *testing.T) {
	old := []string{"a", "c"}
	new := []string{"a", "b", "c"}
	ops := diffLines(old, new)

	expected := []DiffOp{
		{DiffEqual, "a"},
		{DiffInsert, "b"},
		{DiffEqual, "c"},
	}
	if len(ops) != len(expected) {
		t.Fatalf("expected %d ops, got %d: %+v", len(expected), len(ops), ops)
	}
	for i, exp := range expected {
		if ops[i].Kind != exp.Kind || ops[i].Content != exp.Content {
			t.Errorf("op[%d]: expected {%d, %q}, got {%d, %q}", i, exp.Kind, exp.Content, ops[i].Kind, ops[i].Content)
		}
	}
}

func TestDiffLinesDeleteOnly(t *testing.T) {
	old := []string{"a", "b", "c"}
	new := []string{"a", "c"}
	ops := diffLines(old, new)

	expected := []DiffOp{
		{DiffEqual, "a"},
		{DiffDelete, "b"},
		{DiffEqual, "c"},
	}
	if len(ops) != len(expected) {
		t.Fatalf("expected %d ops, got %d: %+v", len(expected), len(ops), ops)
	}
	for i, exp := range expected {
		if ops[i].Kind != exp.Kind || ops[i].Content != exp.Content {
			t.Errorf("op[%d]: expected {%d, %q}, got {%d, %q}", i, exp.Kind, exp.Content, ops[i].Kind, ops[i].Content)
		}
	}
}

func TestDiffLinesEmptyOld(t *testing.T) {
	ops := diffLines([]string{}, []string{"a", "b"})
	if len(ops) != 2 {
		t.Fatalf("expected 2 ops, got %d", len(ops))
	}
	for i, op := range ops {
		if op.Kind != DiffInsert {
			t.Errorf("op[%d]: expected DiffInsert, got %d", i, op.Kind)
		}
	}
}

func TestDiffLinesEmptyNew(t *testing.T) {
	ops := diffLines([]string{"a", "b"}, []string{})
	if len(ops) != 2 {
		t.Fatalf("expected 2 ops, got %d", len(ops))
	}
	for i, op := range ops {
		if op.Kind != DiffDelete {
			t.Errorf("op[%d]: expected DiffDelete, got %d", i, op.Kind)
		}
	}
}

func TestDiffLinesBothEmpty(t *testing.T) {
	ops := diffLines([]string{}, []string{})
	if len(ops) != 0 {
		t.Fatalf("expected 0 ops, got %d", len(ops))
	}
}
