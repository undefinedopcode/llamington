# Add a new tool

Add a new MCP tool to the ollama-acp project. Ask the user what the tool should do, then follow the steps below.

## Step 1: Gather requirements

Ask the user:
- What should the tool be called? (snake_case, e.g. `tree`, `patch`, `lint`)
- What does it do? (one sentence)
- What parameters does it need? (name, type, required/optional)
- What does it return?

## Step 2: Define the tool

In `cmd/ollama-acp-tools/main.go`, add a tool definition function. Follow the existing pattern:

```go
func myTool() mcp.Tool {
    return mcp.Tool{
        Name:        "my_tool",
        Description: "One-line description of what the tool does.",
        InputSchema: mcp.ToolInputSchema{
            Type: "object",
            Properties: map[string]any{
                "param_name": map[string]any{
                    "type":        "string",
                    "description": "What this parameter is for",
                },
            },
            Required: []string{"param_name"},
        },
    }
}
```

When using the insert tool to add code to `main.go`, use `position: "before"` with the next block's opening line as the marker. Do NOT use `position: "after"` with any line that opens a block (func, if, for, switch, struct, etc.) — that inserts inside the block body.

## Step 3: Implement the handler

In the same file, add the handler function. All handlers follow this signature:

```go
func handleMyTool(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
    args, ok := req.Params.Arguments.(map[string]any)
    if !ok {
        return errorResult("invalid arguments"), nil
    }

    // Extract required params — use paramError() for missing ones
    param, _ := args["param_name"].(string)
    if param == "" {
        return paramError("param_name", args,
            []string{"param_name"},       // required
            []string{"optional_param"},   // optional
            `{"param_name": "example"}`), // example usage
            nil
    }

    // Do the work...

    return textResult("result"), nil
}
```

Key helpers available:
- `textResult(s string)` — success response with text content
- `errorResult(s string)` — error response (sets `IsError: true`, prefixes `[ERROR]`)
- `paramError(...)` — detailed missing-parameter error with example usage

## Step 4: Register the tool

In `main()` in the same file, add:

```go
s.AddTool(myTool(), handleMyTool)
```

Place it alongside the existing `s.AddTool()` calls.

## Step 5: Classify the tool kind

In `internal/bridge/bridge.go`, in `GetToolKindFromName()`, add a case for the new tool. Choose the appropriate kind:

| Kind | Use for |
|------|---------|
| `ToolKindRead` | Reading files or data without modification |
| `ToolKindEdit` | Creating or modifying files |
| `ToolKindDelete` | Removing files |
| `ToolKindExecute` | Running commands or subprocesses |
| `ToolKindSearch` | Searching or querying content |
| `ToolKindFetch` | Fetching external/network data |

```go
if name == "acp-tools__my_tool" {
    return acp.ToolKindSearch // or appropriate kind
}
```

## Step 6: Add UI display name

In `internal/llamington/model.go`, in `shortenToolName()`, add a case so the tool gets a clean display name in the TUI:

```go
case strings.Contains(name, "my_tool"):
    return "MyTool"
```

Optionally, add a new case in `getToolSummary()` if the tool has a useful field to show inline (like how Bash shows the command, or Read shows the file path). **Do not replace or remove existing cases** — add the new case alongside them.

## Step 7: Verify

1. `go build ./...` — must compile
2. `go test ./...` — must pass
3. Confirm all touched files are consistent:
   - The tool name in the definition matches the handler registration in `main()`
   - The `acp-tools__<name>` string in `GetToolKindFromName()` matches the tool name
   - The `shortenToolName()` pattern matches the tool name
4. Report what was added and which files were changed. Do NOT attempt to run llamington or test the tool interactively — that is done manually by the user.

## Tip: Use `symbols` for file structure

Before using the `insert` tool, consider using the `symbols` tool to get a structural outline of the file. This shows where functions, classes, and structs start and end, making it easier to choose the correct insertion point.

## Checklist

- [ ] Tool definition function in `cmd/ollama-acp-tools/main.go`
- [ ] Handler function in `cmd/ollama-acp-tools/main.go`
- [ ] Registered with `s.AddTool()` in `main()`
- [ ] Tool kind classified in `internal/bridge/bridge.go`
- [ ] Display name added in `internal/llamington/model.go`
- [ ] Builds and tests pass
- [ ] No existing code was accidentally removed or replaced
