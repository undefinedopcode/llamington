# ollama-acp Project Knowledge

## How to build ollama-acp
Use `acp-tools__bash` to execute `make`
This builds three binaries: ollama-acp, ollama-acp-tools, llamington

## How to run tests
Use `acp-tools__bash` to execute `go test ./...`

## Project structure
- `cmd/ollama-acp/` - ACP server, handles JSON-RPC over stdio
- `cmd/ollama-acp-tools/` - MCP tools server (bash, read, write, edit, glob, grep)
- `cmd/llamington/` - TUI chat client using Bubble Tea
- `internal/agent/` - LLM orchestration, providers (Ollama, OpenAI), context management
- `internal/bridge/` - Connects ACP client capabilities to Agent, permission checks
- `internal/rag/` - RAG context enhancement using chromem-go
- `internal/llamington/` - TUI model, views, config, styles
- `internal/session/` - Session lifecycle management
- `internal/acp/` - ACP protocol types and constants
- `internal/config/` - Server configuration (YAML)
- `pkg/jsonrpc/` - Generic JSON-RPC 2.0 types

## Adding a new slash command
1. Add to Commands slice in `cmd/ollama-acp/main.go` initialize handler
2. Add case in `handleSlashCommand` function in same file
3. Update /help case to document it

## Adding a new MCP tool to ollama-acp-tools

Location: `cmd/ollama-acp-tools/main.go`

**Do NOT create a new file.** All tools go in main.go following this pattern:

1. Add tool definition function returning `mcp.Tool`:
```go
func pingTool() mcp.Tool {
    return mcp.Tool{
        Name:        "ping",
        Description: "Returns pong",
        InputSchema: mcp.ToolInputSchema{
            Type:       "object",
            Properties: map[string]any{},
        },
    }
}
```

2. Add handler function:
```go
func handlePing(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
    return textResult("pong"), nil
}
```

3. Register in main() alongside other tools:
```go
s.AddTool(pingTool(), handlePing)
```

Look at existing tools like `bashTool()`/`handleBash()` for examples with parameters.

**Tip:** Use `acp-tools__symbols` to find line numbers, then `acp-tools__insert` to add new code:
```json
{"file_path": "cmd/ollama-acp-tools/main.go", "line": 1567, "content": "func pingTool() mcp.Tool {...}\n\nfunc handlePing(...) {...}\n"}
```

## Configuration files
- Server config: `~/.ollama-acp/config.yaml` (internal/config/config.go)
- Server .env: `~/.ollama-acp/.env` (for API keys: ANTHROPIC_API_KEY, MISTRAL_API_KEY, OPENAI_API_KEY)
- TUI config: `~/.llamington/settings.json` (internal/llamington/config.go)
- TUI .env: `~/.llamington/.env` (for API keys)
- RAG knowledge: `LLAMINGTON.md` in project root, or `~/.llamington/knowledge/default.md`

### API Key Resolution
API keys are resolved in this order:
1. Command-line flag: `-api-key=<key>`
2. Config file: `apiKey:` field in YAML/JSON
3. Environment variable (auto-detected by model prefix):
   - `anthropic:*` → `ANTHROPIC_API_KEY`
   - `mistral:*` → `MISTRAL_API_KEY`
   - `openai:*` → `OPENAI_API_KEY`
4. .env file: Loaded automatically from `~/.ollama-acp/.env` or `~/.llamington/.env`

## How the agent loop works
1. User prompt added to messages (internal/agent/agent.go RunStreaming)
2. RAG context injected as prefix to user message with <context> tags
3. Context manager truncates if needed, summarizes old messages
4. Request sent to provider (Ollama or OpenAI compatible)
5. If tool calls returned, execute via MCP and loop
6. If no tool calls, return final response

## Tool permission system
- Permissions checked in internal/bridge/permissions.go
- Categories: read (auto-approve), write (ask user), bash (ask user)
- AllowedBashPrefixes in config can auto-approve specific commands

## Adding a new provider
1. Implement Provider interface in internal/agent/types.go
2. Add Chat and ChatStream methods
3. Wire up in internal/bridge/bridge.go SetupSession

## RAG system
- Fragments loaded from LLAMINGTON.md (## headers delimit fragments)
- Embeddings via Ollama (nomic-embed-text default)
- Project fragments get 1.20x boost over builtins
- MinSimilarity threshold is 0.4
- /rag, /rag reload, /rag search commands for debugging

## How to make code changes
1. **Understand the request**: Read the user's request carefully. Identify what needs to change.
2. **Find relevant files**: Use `acp-tools__glob` to find files by name pattern, or `acp-tools__grep` to search for specific code.
3. **Read the code**: Use `acp-tools__read` to read the files you need to modify. Always read before editing.
4. **Plan the change**: Think about what lines need to change and why.
5. **Make the edit**: Use `acp-tools__edit` with the exact `old_string` to match and `new_string` to replace it with.
6. **Verify**: Run `make` to check the code compiles, then `go test ./...` to run tests.
7. **Commit if requested**: Only commit when the user asks. See "How to commit changes" below.

### Tips for editing
- The `old_string` must match exactly, including whitespace and indentation
- If the edit fails, re-read the file to see the current content
- Make small, focused changes rather than rewriting large sections
- Keep the same code style as the surrounding code

## How to commit changes
1. Use `acp-tools__bash` to run `git status` and `git diff`
2. Create a concise commit message describing the change
3. Use `acp-tools__bash` to run `git add <specific files>` then `git commit`
4. Never use `git add .` or `git add -A` - always add specific files
