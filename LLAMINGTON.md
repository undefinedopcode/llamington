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

## Configuration files
- Server config: `~/.ollama-acp/config.yaml` (internal/config/config.go)
- TUI config: `~/.llamington/settings.json` (internal/llamington/config.go)
- RAG knowledge: `LLAMINGTON.md` in project root, or `~/.llamington/knowledge/default.md`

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

## How to commit changes
1. Use `acp-tools__bash` to run `git status` and `git diff`
2. Create a concise commit message describing the change
3. Use `acp-tools__bash` to run `git add <specific files>` then `git commit`
4. Never use `git add .` or `git add -A` - always add specific files
