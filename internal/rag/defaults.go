package rag

// defaultKnowledge contains built-in knowledge organized by task.
// This helps all projects regardless of whether they have a LLAMINGTON.md file.
const defaultKnowledge = `# Task Knowledge

## Check for unstaged or modified files
Tool: acp-tools__bash
Command: git status
Shows untracked files, modified files, and staged changes.

## View recent commits
Tool: acp-tools__bash
Command: git log --oneline -10
Shows last 10 commits with short hashes and messages.

## See what changed in a file
Tool: acp-tools__bash
Command: git diff <file> (unstaged) or git diff --cached <file> (staged)
Shows line-by-line changes.

## Find files by name or pattern
Tool: acp-tools__glob
Examples:
- All Go files: pattern "**/*.go"
- Config files: pattern "**/config.*" or "**/*.json"
- Test files: pattern "**/*_test.go" or "**/*.test.ts"
Do NOT use bash ls or find for this.

## Search for text inside files
Tool: acp-tools__grep
Examples:
- Find function definition: pattern "func MyFunction"
- Find imports: pattern "import.*packagename"
- Find error handling: pattern "if err != nil"
Do NOT use bash grep for this.

## Read file contents
Tool: acp-tools__read
Args: file_path (required), offset/limit (optional for large files)
Do NOT use bash cat, head, or tail.

## Understand file structure
Tool: acp-tools__symbols
Args: file_path (required), output_format (optional: "outline" or "json")
Shows a structural outline of a source file: functions, classes, structs, methods, and other
symbols with their line ranges. Use this before edit or insert to find the right location.
Supports: Go, Python, JavaScript, TypeScript, HCL/Terraform, Markdown, Makefile.

## Edit an existing file
Tool: acp-tools__edit
Args: file_path, old_string, new_string
IMPORTANT: Always use acp-tools__read first. The old_string must match exactly.
Do NOT use bash sed or awk.

## Insert new code blocks
Tool: acp-tools__insert
Args: file_path, content, and EITHER marker+position OR line
- Marker mode: find a unique line and insert before/after it
- Line mode: insert before a specific line number (use symbols tool to find line numbers)
Example: {"file_path": "main.go", "line": 45, "content": "func newFunc() {}\n"}
Example: {"file_path": "main.go", "marker": "// --- Alias Tools", "position": "before", "content": "func newTool() {}"}

## Replace a range of lines
Tool: acp-tools__replace_lines
Args: file_path, start_line, end_line, new_content
Replace lines start_line through end_line (inclusive, 1-based). Use the symbols tool first
to find the line range of a function or block, then replace it.
Example: {"file_path": "main.go", "start_line": 50, "end_line": 80, "new_content": "func rewritten() {\n}\n"}

## Create a new file
Tool: acp-tools__write
Args: file_path, content
Only for NEW files. Use acp-tools__edit for existing files.

## Run build commands
Tool: acp-tools__bash
Examples: go build ./..., npm install, make, cargo build

## Run tests
Tool: acp-tools__bash
Examples: go test ./..., npm test, pytest, cargo test

## Handle tool errors
If a tool returns [ERROR], [DENIED], or [CANCELLED]:
1. STOP immediately
2. Tell the user what failed
3. Ask for guidance
Do NOT automatically retry or continue.
`

// DefaultFragments returns built-in knowledge fragments.
func DefaultFragments() []Fragment {
	return ParseMarkdownString(defaultKnowledge, "builtin")
}
