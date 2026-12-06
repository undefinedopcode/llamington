# Llamington

An agent frontend and coding agent for Ollama. Llamington turns local or
cloud models into a tool-using coding agent with a RAG knowledge base,
persistent memory, slash commands, and subagent delegation — usable from
either a terminal TUI or a browser-based web UI. It ships as one binary.

## Features

- **TUI and Web UI**: Run interactively in the terminal (`./llamington`)
  or as a web server (`./llamington -webui`) with a browser frontend
  (Vite/TypeScript, embeddable into the binary).
- **Tool-using agent**: The agent can read/edit/write files, search with
  `grep`/`glob`, run shell commands, inspect project structure, and
  more, with the server-side authorization pipeline gating each call.
- **Subagent delegation**: A built-in `subagent` tool lets the agent
  spawn isolated child sessions to work on focused sub-tasks, keeping
  the parent's context clean. Nesting depth is capped by
  `maxSubagentDepth` (default 3; 0 disables).
- **Vision proxy**: Non-vision models still "see" images — a captioning
  model describes image content as text. Configurable via
  `visionProxy` in the server config.
- **RAG system**: Retrieve project knowledge fragments from
  `LLAMINGTON.md` and `~/.llamington/knowledge/`, embedded with
  `nomic-embed-text` by default. Project fragments get a 1.20x boost.
- **Persistent memory**: The agent remembers facts, decisions, and
  preferences across sessions via `internal/memory`, so reusable
  knowledge survives compaction and restarts.
- **Desktop notifications**: OS-level notifications on turn-end,
  questions, and permission requests (`internal/notify`).
- **Slash commands**: `/help`, `/clear`, `/compact`, `/context`,
  `/cache`, `/model`, `/models`, `/time`, `/rag [reload|search]`, plus
  user-defined custom commands from `~/.llamington/commands/*.md`.
- **MCP server mode**: Run Llamington as a stdio MCP server exposing
  agent-session tools (`./llamington -mcp`).
- **Transcript logging**: Per-session JSONL transcripts under
  `TranscriptDir` (default `~/.ollama-acp/transcripts`).
- **Configuration management**: One unified config file with legacy
  migration and environment files for API keys.

## Building

`make build` produces the single `llamington` binary and the embedded web UI
frontend (the frontend requires `npm`):

```bash
make build      # builds llamington + web UI
make            # alias for `make build`
make webui      # build only the web UI frontend
make test       # go test ./...
make fmt-check  # gofmt check
make lint       # golangci-lint run
make check      # fmt-check + test + lint
make install    # install llamington to GOPATH/bin
```

The engine, MCP tool server, and Claude Code permission bridge all live in
the same binary:

1. **llamington** — the TUI / web UI / MCP frontend and in-process engine.
2. **llamington mcp-tools** — the MCP tool-server role (spawned internally
   for a session, or usable as a standalone stdio MCP server).
3. **llamington ccperm** — the Claude Code permission-prompt bridge role
   (spawned internally by the `claude:` provider).

## Usage

### TUI

```bash
./llamington
```

### Web UI

```bash
./llamington -webui                       # random port on localhost
./llamington -webui -webui-addr 127.0.0.1:8080   # fixed address
./llamington -webui -webui-dev ./internal/webui/frontend/dist  # dev frontend
```

### One-shot (non-interactive)

```bash
./llamington -p "Summarize this project" [-max-turns N] [-allowed-tools "read,grep"]
```

### MCP server

```bash
./llamington -mcp
```

### Helper roles

`llamington` re-executes itself for two internal roles. These are normally
spawned automatically; run them directly only for debugging or to expose the
standalone tool surface to another MCP host:

```bash
./llamington mcp-tools   # stdio MCP server for file/search/web tools
./llamington ccperm      # Claude Code permission-prompt MCP server
```

## Configuration Files

### User Configuration
- **Location**: `~/.llamington/config.json`
- **Purpose**: Unified model/provider and engine configuration (legacy
  `~/.llamington/settings.json` and `~/.ollama-acp/config.yaml` are still
  migrated on load).
- **Code reference**: `internal/config/config.go`, `internal/llamington/config.go`

### Environment
- **Location**: `~/.llamington/.env` (legacy `~/.ollama-acp/.env` is also read)
- **Purpose**: Store API keys for services like ANTHROPIC, MISTRAL, and OPENAI.

### RAG Knowledge
- **Location**: `LLAMINGTON.md` in the project root, or `~/.llamington/knowledge/default.md`
- **Purpose**: Store knowledge fragments for the RAG system (delimited by `##` headers).

### Notable config fields (`~/.llamington/config.json`)

- `transcriptDir` — directory for session transcripts (default `~/.ollama-acp/transcripts`).
- `maxSubagentDepth` — max nesting depth of the `subagent` tool (default 3; 0 disables).
- `visionProxy` — image-captioning fallback for non-vision models.
- `notifications` — desktop notification toggles (turn-end, questions, permission requests).
- `browser` — the agentic browser subsystem (the `browser_*` tools). Set
  `browser.headed: true` to run the browser in a real, user-visible window
  instead of headlessly (requires a display server; great for watching the
  agent drive a live browser). `BROWSER_HEADED=1` forces headed mode regardless
  of config, and `BROWSER_CHROME_PATH` overrides the Chrome executable.
  `browser.enabled: false` hides the tools and launches no Chrome. Otherwise
  Chrome is launched **lazily** — only when an agent first invokes a
  `browser_*` tool, not at startup — so registering the tools never spawns a
  process or grabs the display on its own.

## Bash Auto-Approval (`allowedBashPrefixes`)

- **Purpose**: A list of command-prefix stems whose bash commands are
  auto-approved without prompting (see `internal/authz`).
- **Matching**: A prefix matches only at a token boundary, and any command
  containing a shell metacharacter (`; | & < > ` `` ` `` `( )`) is never
  auto-approved. An `authz` denylist (`rm -rf`, `dd if=`, `mkfs`,
  `git push --force`, pipe-to-shell, ...) is evaluated **before** the prefix
  allowlist, so a denylisted command is never auto-approved even if its prefix
  is listed.
- **⚠️ Warning**: Prefixes should be **full command stems**, not bare binary
  names. The metacharacter guard cannot stop an allowed binary from executing
  arbitrary code via its own **arguments**. Entries like `git`, `find`, `xargs`,
  `tar`, and `npm` effectively grant arbitrary code execution
  (`git -c core.pager='...' log`, `find . -exec ...`, `tar --checkpoint-action=exec=...`,
  `npm run <arbitrary-script>`). Prefer specific stems such as `git status`,
  `git log`, or `npm ci` over `git` or `npm`.

## RAG System

- **Fragments**: Loaded from `LLAMINGTON.md` (delimited by `##` headers).
- **Embeddings**: Generated via Ollama using the `nomic-embed-text` model by default.
- **Boosting**: Project fragments receive a 1.20x boost over built-in fragments.
- **Similarity threshold**: Minimum similarity threshold is 0.4.

### RAG Commands

- `/rag`: Display RAG system information.
- `/rag reload`: Reload RAG fragments.
- `/rag search <query>`: Search RAG fragments for debugging.

## Development

### Project Structure

- `cmd/llamington/` — the single binary's entry point; also dispatches the
  `mcp-tools` and `ccperm` helper roles.
- `cmd/ollama-acp-tools/`, `cmd/ccperm/` — deprecated buildable wrappers
  around the same helper packages; `make` no longer builds them.
- `internal/acp/` — ACP protocol / message handling.
- `internal/agent/` — agent loop, subagent depth tracking, vision proxy.
- `internal/authz/` — server-side bash authorization pipeline.
- `internal/bridge/` — tool surface construction, subagent runner, vision proxy wiring.
- `internal/config/` — server configuration management.
- `internal/llamington/` — TUI frontend code.
- `internal/memory/` — persistent cross-session memory store.
- `internal/notify/` — desktop notifications.
- `internal/rag/`, `internal/embedstore/` — RAG retrieval and embedding storage.
- `internal/webui/` — web UI server and embedded frontend (Vite/TS in `frontend/`).
- `internal/mcpserver/` — MCP server mode.
- `internal/acptools/` — standalone/bridge MCP tool-server implementation
  behind `llamington mcp-tools`.
- `internal/selfcmd/` — resolves self-exec helper commands.
- `internal/session/`, `internal/transcript/` — session state and JSONL transcripts.
- `internal/transport/`, `pkg/jsonrpc/` — transport / JSON-RPC plumbing.
- `internal/vterm/`, `internal/symbolextractor/`, `internal/planner/` — supporting tooling.
- `LLAMINGTON.md` — RAG knowledge fragments.

### Adding Knowledge Fragments

To add knowledge fragments for the RAG system, edit `LLAMINGTON.md` in the
project root or `~/.llamington/knowledge/default.md`. Use `##` headers to
delimit fragments.

### Debugging RAG

Use these commands within the TUI to debug the RAG system:

- `/rag`: Display RAG system information.
- `/rag reload`: Reload RAG fragments.
- `/rag search <query>`: Search RAG fragments.

## License

This project is licensed under the MIT License. See the LICENSE file for details.

## Support

For support, please open an issue on the project's GitHub repository or contact the maintainers directly.
