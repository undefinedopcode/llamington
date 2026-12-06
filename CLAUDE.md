# Llamington

Go application: a single-binary coding agent for Ollama and other providers.
The engine runs in-process; the MCP tool server and Claude Code permission
bridge are re-exec'd subcommands of the same binary.

## Build

```bash
make build
# or:
go build -o llamington ./cmd/llamington
```

`llamington mcp-tools` and `llamington ccperm` are internal helper roles. The
`cmd/ollama-acp-tools` and `cmd/ccperm` directories are deprecated buildable
wrappers and are not part of the normal build.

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
- `internal/acptools/` - MCP tool-server implementation (`llamington mcp-tools`)
- `internal/selfcmd/` - Self-exec command resolution for helper roles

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
