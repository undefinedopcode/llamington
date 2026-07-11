package llamington

import (
	"fmt"
	"strings"
)

// DiffOpKind represents the type of a diff operation.
type DiffOpKind int

const (
	DiffEqual  DiffOpKind = iota // Line is unchanged
	DiffDelete                   // Line was removed
	DiffInsert                   // Line was added
)

// DiffOp represents a single diff operation on one line.
type DiffOp struct {
	Kind    DiffOpKind
	Content string
}

// diffLines computes line-level diff operations between old and new line slices
// using the longest common subsequence (LCS) algorithm with O(n*m) dynamic
// programming and backtracking.
func diffLines(oldLines, newLines []string) []DiffOp {
	n := len(oldLines)
	m := len(newLines)

	// Build LCS table
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := 1; i <= n; i++ {
		for j := 1; j <= m; j++ {
			if oldLines[i-1] == newLines[j-1] {
				lcs[i][j] = lcs[i-1][j-1] + 1
			} else if lcs[i-1][j] >= lcs[i][j-1] {
				lcs[i][j] = lcs[i-1][j]
			} else {
				lcs[i][j] = lcs[i][j-1]
			}
		}
	}

	// Backtrack to produce diff ops
	var ops []DiffOp
	i, j := n, m
	for i > 0 || j > 0 {
		if i > 0 && j > 0 && oldLines[i-1] == newLines[j-1] {
			ops = append(ops, DiffOp{Kind: DiffEqual, Content: oldLines[i-1]})
			i--
			j--
		} else if j > 0 && (i == 0 || lcs[i][j-1] >= lcs[i-1][j]) {
			ops = append(ops, DiffOp{Kind: DiffInsert, Content: newLines[j-1]})
			j--
		} else {
			ops = append(ops, DiffOp{Kind: DiffDelete, Content: oldLines[i-1]})
			i--
		}
	}

	// Reverse since we built it backwards
	for left, right := 0, len(ops)-1; left < right; left, right = left+1, right-1 {
		ops[left], ops[right] = ops[right], ops[left]
	}

	return ops
}

// renderDiffBlock renders a granular line-level diff of oldStr vs newStr into
// the string builder, using syntax highlighting and colored backgrounds.
// It compares lines individually so that unchanged lines appear as neutral
// context rather than being colored as removed+added.
func (m Model) renderDiffBlock(b *strings.Builder, oldStr, newStr, filePath, indent string, startLine, diffWidth int) {
	oldLines := strings.Split(oldStr, "\n")
	newLines := strings.Split(newStr, "\n")

	// Calculate gutter width for line numbers
	gutterWidth := 0
	if startLine > 0 {
		// We need to figure out the maximum line number that could appear.
		// Equal and Delete lines consume old line numbers; Insert lines consume new line numbers.
		// The maximum is the larger of (startLine + len(oldLines) - 1) and (startLine + len(newLines) - 1).
		maxLineNum := startLine + len(oldLines) - 1
		endNew := startLine + len(newLines) - 1
		if endNew > maxLineNum {
			maxLineNum = endNew
		}
		gutterWidth = len(fmt.Sprintf("%d", maxLineNum))
	}

	ops := diffLines(oldLines, newLines)

	oldLineNum := startLine
	newLineNum := startLine

	for _, op := range ops {
		lineNum := 0
		switch op.Kind {
		case DiffEqual:
			if startLine > 0 {
				lineNum = oldLineNum
			}
			highlighted := highlightDiffLine(lineNum, gutterWidth, op.Content, " ", filePath, m.styles.ChromaStyle, "", m.styles.ToolDiffContextLineNum, diffWidth)
			b.WriteString(indent)
			b.WriteString(highlighted)
			b.WriteString("\n")
			oldLineNum++
			newLineNum++

		case DiffDelete:
			if startLine > 0 {
				lineNum = oldLineNum
			}
			highlighted := highlightDiffLine(lineNum, gutterWidth, op.Content, "-", filePath, m.styles.ChromaStyle, m.styles.ToolDiffRemoveBg, m.styles.ToolDiffRemoveLineNum, diffWidth)
			b.WriteString(indent)
			b.WriteString(highlighted)
			b.WriteString("\n")
			oldLineNum++

		case DiffInsert:
			if startLine > 0 {
				lineNum = newLineNum
			}
			highlighted := highlightDiffLine(lineNum, gutterWidth, op.Content, "+", filePath, m.styles.ChromaStyle, m.styles.ToolDiffAddBg, m.styles.ToolDiffAddLineNum, diffWidth)
			b.WriteString(indent)
			b.WriteString(highlighted)
			b.WriteString("\n")
			newLineNum++
		}
	}
}
