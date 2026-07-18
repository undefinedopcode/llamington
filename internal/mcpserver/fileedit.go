package mcpserver

import (
	"encoding/json"
	"strings"
)

// extractFileEdit inspects a completed tool call and, if it is a file mutation,
// returns a normalized FileEdit describing the path and operation. It returns
// (zero, false) for read-only/search/execute tools and for tools whose args
// cannot be parsed.
//
// The mapping is an explicit table keyed on tool name — no guessing. Unknown
// tools produce no FileEdit.
func extractFileEdit(toolName, argsRaw, _ string, isError bool) (FileEdit, bool) {
	var args map[string]any
	if argsRaw != "" {
		if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
			return FileEdit{}, false
		}
	}

	switch toolName {
	case "edit", "str_replace_editor":
		// str_replace_editor dispatches on "command"; str_replace is an edit.
		if toolName == "str_replace_editor" {
			cmd, _ := args["command"].(string)
			if cmd != "str_replace" && cmd != "insert" {
				return FileEdit{}, false
			}
		}
		path := firstString(args, "file_path", "path")
		if path == "" {
			return FileEdit{}, false
		}
		op := "edit"
		if toolName == "str_replace_editor" {
			if cmd, _ := args["command"].(string); cmd == "insert" {
				op = "insert"
			}
		}
		if _, hasOld := args["old_string"]; hasOld {
			op = "edit"
		}
		return FileEdit{Tool: toolName, Path: path, Op: op}, true

	case "write":
		path := firstString(args, "file_path", "path")
		if path == "" {
			return FileEdit{}, false
		}
		// write creates a new file or overwrites; classify as create.
		return FileEdit{Tool: toolName, Path: path, Op: "create"}, true

	case "insert":
		path := firstString(args, "file_path", "path")
		if path == "" {
			return FileEdit{}, false
		}
		return FileEdit{Tool: toolName, Path: path, Op: "insert"}, true

	case "replace_lines":
		path := firstString(args, "file_path", "path")
		if path == "" {
			return FileEdit{}, false
		}
		return FileEdit{Tool: toolName, Path: path, Op: "replace"}, true

	case "move":
		src := firstString(args, "src", "source", "file_path", "path")
		dst := firstString(args, "dst", "destination", "dest", "new_path")
		if src == "" || dst == "" {
			return FileEdit{}, false
		}
		return FileEdit{Tool: toolName, Path: src, DestPath: dst, Op: "move"}, true

	case "copy":
		src := firstString(args, "src", "source", "file_path", "path")
		dst := firstString(args, "dst", "destination", "dest", "new_path")
		if src == "" || dst == "" {
			return FileEdit{}, false
		}
		return FileEdit{Tool: toolName, Path: src, DestPath: dst, Op: "copy"}, true

	case "delete":
		path := firstString(args, "file_path", "path")
		if path == "" {
			return FileEdit{}, false
		}
		return FileEdit{Tool: toolName, Path: path, Op: "delete"}, true

	case "undo_edit":
		path := firstString(args, "file_path", "path")
		if path == "" {
			return FileEdit{}, false
		}
		return FileEdit{Tool: toolName, Path: path, Op: "undo"}, true
	}

	return FileEdit{}, false
}

// firstString returns the first non-empty string value among the given keys in
// args.
func firstString(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := args[k].(string); ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}