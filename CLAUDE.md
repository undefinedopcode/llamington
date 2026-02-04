# Ollama ACP

Go application that exposes Ollama via the Agent Client Protocol (ACP).

## Build

```bash
go build -o ollama-acp ./cmd/ollama-acp
```

## Test

```bash
go test ./...
```

## Architecture

- `pkg/jsonrpc/` - Generic JSON-RPC 2.0 types
- `internal/acp/` - ACP protocol types and constants
- `internal/transport/` - Stdio transport and message dispatch
- `internal/session/` - Session lifecycle management
- `internal/bridge/` - Client capabilities to MCP bridge
- `internal/transcript/` - JSON message logging
- `internal/config/` - Configuration loading

## Key Patterns

- All JSON-RPC messages use line-delimited JSON over stdio
- Client capabilities (fs, terminal) are exposed as MCP tools to MCPHost
- Permission checks use category-based rules (read=auto, write=ask)
- Each session gets its own MCPHost instance and transcript file

## Optional Validation Tools

Syntax validation runs automatically after edit/write operations.
Install these for full coverage (validators are skipped if tools aren't found):

- **Python**: `python3` for `.py` files
- **Node.js**: `node` for `.js` files
- **TypeScript**: `tsc` for `.ts` files (falls back to `node`)
