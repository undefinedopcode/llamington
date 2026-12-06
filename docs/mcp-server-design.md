# Design: Llamington as a stdio MCP server

Status: design (not yet implemented).

## Goal

Add a `-mcp` flag to `llamington` that runs it as a stdio MCP server (using the
same `mark3labs/mcp-go` library as `internal/acptools`). An external MCP host —
another agent, a script, an IDE — can then drive Llamington sessions
programmatically: create a session with a restricted tool set and a chosen
model, send prompts (blocking or streaming), and inspect structured output
including a summary of tool calls and file edits.

## Decisions

| Question | Decision |
|---|---|
| Permissions | **auto** — every `PermissionRequestMsg` is granted once; `AskUserQuestionMsg` is cancelled. Matches one-shot mode. |
| Prompt semantics | **both** — `prompt` blocks until the turn completes; `prompt_stream` emits chunks via MCP progress notifications. |
| Model selection | **per session** — `create_session` takes an optional model override. |
| Sessions | **multiple concurrent** — registry holds many sessions. |

## What already exists (reused, not duplicated)

- **`internal/acptools/main.go`** — the stdio MCP server template:
  `server.NewMCPServer` + `s.AddTool(tool, handler)` + `server.ServeStdio(s)`.
  The same package backs `llamington mcp-tools`.
- **In-process engine** — `core.New(cfg)` + `transport.NewHandler` +
  `engine.Bind`, wrapped by `llamington.NewInProcessClient`. Builds the full
  agent/bridge/session stack in one process with no subprocess and no leaked
  API key.
- **One-shot mode** (`cmd/llamington/main.go:runOneShot`) — proves the non-TUI
  pattern: build a client, `Initialize`, `NewSession`, run `Prompt` in a
  goroutine, consume `teaChan` notifications (chunks, tool calls, permission
  requests), auto-grant permissions, drain, return. The MCP server generalizes
  this to multiple sessions.
- **`AllowedTools`** — threaded through `NewSessionRequest` → `Session` →
  `bridge.SetupSession`. A session can restrict its advertised tool surface.
- **`agent.AgentCallbacks`** — `OnToolCall`, `OnToolResult`, `OnChunk`,
  `OnApproval`. The bridge already wires these to `SessionUpdate` notifications.
- **`SessionUpdate` notifications** — `UpdateTypeAgentMessageChunk`,
  `UpdateTypeToolCall`/`ToolCallUpdate`, carrying `Title`, `Kind`, `Status`,
  `RawInput`, `RawOutput`, `Content`. These are the raw events we summarize.
- **`agent.ToolSummarizer`** (`internal/agent/tool_summary.go`) — one-line
  summarizers for git status/diff/log, go test/build, grep, file listings.
  Reused for per-tool-result summaries.
- **`bridge.toolKinds` / `GetToolKindFromName`** — classifies tools as
  read/search/edit/delete/execute/fetch. Used to flag file edits.
- **`config.Config.ForModel`** — produces a server config folded onto a chosen
  model. The TUI's `switchModel` already uses this to rebuild the in-process
  engine per model switch.

## Architecture

```
External MCP host (agent / IDE / script)
        │ stdio (JSON-RPC, MCP protocol)
        ▼
cmd/llamington/main.go  (-mcp)
        │
        ▼
internal/mcpserver/Server            ← new package
  │  MCP tool handlers (mcp-go)
  │
  │  owns:
  │   └─ *SessionRegistry
  │        └─ per session:
  │             ├─ *llamington.Client (in-process, one engine)  ← per-session model
  │             ├─ chan tea.Msg (teaChan)                        ← its own notification channel
  │             ├─ pump goroutine                               ← demuxes updates into recorder
  │             └─ *SessionRecorder                             ← tracks state/output
  │
  ▼ (each client: Initialize/NewSession/Prompt/Cancel)
internal/llamington.Client  →  core.Engine  →  bridge  →  agent
```

### Why one client per session

`core.New(cfg)` + `Engine.Bind` bake a single model/provider/API-key into the
bridge at construction time (`e.cfg.Model` in `engine.go:Bind`). There is no
multi-tenant single-engine path, and the TUI itself switches models by building
a fresh in-process client (`model.go:switchModel` → `cfg.ForModel(newModel)` →
`NewInProcessClient`). Per-session model selection therefore follows the same
pattern: `create_session` with a model override builds
`cfg.ForModel(model)` → `NewInProcessClient(serverCfg, teaChan)`, giving that
session its own engine, its own `teaChan`, and its own pump goroutine. A
session without a model override reuses a shared default client built once.

This is heavier than one shared client but matches the existing architecture
exactly and avoids inventing a new multi-model engine. Each client is cheap
(in-memory pipes, no subprocess); the cost is a goroutine pair per session.

## New package: `internal/mcpserver`

### `SessionRecorder`

Per-session accumulator, fed by `teaChan` notifications. This is the "track
session state / output" piece.

```go
// internal/mcpserver/recorder.go

// ToolCallRecord is one tool invocation within a session.
type ToolCallRecord struct {
    ID      string `json:"id"`
    Name    string `json:"name"`
    Kind    string `json:"kind"`     // read|search|edit|delete|execute|fetch|other
    Title   string `json:"title"`
    Args    string `json:"args"`     // raw JSON args (RawInput)
    Result  string `json:"result"`   // raw output, truncated
    Summary string `json:"summary"`  // one-line ToolSummarizer output
    IsError bool   `json:"isError"`
    Status  string `json:"status"`   // pending|completed|failed
}

// FileEdit is a normalized file mutation extracted from a tool call.
type FileEdit struct {
    Tool     string `json:"tool"`               // edit, write, insert, replace_lines, move, copy, delete, undo_edit
    Path     string `json:"path"`               // primary target
    DestPath string `json:"destPath,omitempty"` // move/copy
    Op       string `json:"op"`                 // edit|create|insert|replace|move|copy|delete|undo
    IsError  bool   `json:"isError,omitempty"`
}

// SessionRecorder accumulates events for one session.
type SessionRecorder struct {
    mu            sync.Mutex
    sessionID     string
    assistantText strings.Builder
    toolCalls     []ToolCallRecord
    fileEdits     []FileEdit
    stopReason    string
    active        bool
    createdAt     time.Time
    chunks        int
    toolCallCount int
}

func (r *SessionRecorder) RecordUpdate(u acp.SessionUpdate) { ... }
func (r *SessionRecorder) Snapshot(includeRaw bool) SessionSnapshot { ... }
```

`RecordUpdate` switches on `SessionUpdate`:

- `UpdateTypeAgentMessageChunk` → append `Content.Text` to `assistantText`,
  increment `chunks`.
- `UpdateTypeToolCall` / `UpdateTypeToolCallUpdate` → upsert a
  `ToolCallRecord` by `ToolCallID` (pending → completed). When the result
  arrives, run `ToolSummarizer.Summarize(name, output)` for `Summary`, and if
  `GetToolKindFromName(name)` is edit/delete, call `extractFileEdit(name, args,
  result)` to append a `FileEdit`.

### `extractFileEdit`

`internal/mcpserver/fileedit.go` — a small, explicit table keyed on tool name
that parses the tool's args JSON for the canonical path field
(`file_path`/`path`/`src`/`dst`/`old_string` presence → op classification). No
guessing; unknown tools produce no `FileEdit`.

### `SessionRegistry`

```go
type SessionRegistry struct {
    mu         sync.Mutex
    defaultCfg *config.Config
    sessions   map[string]*managedSession
    summarizer *agent.ToolSummarizer
}

type managedSession struct {
    acpID    string           // ACP session ID from client.NewSession
    client   *llamington.Client
    teaChan  chan tea.Msg
    recorder *SessionRecorder
    cancel   context.CancelFunc // for the pump goroutine
}
```

Each managed session owns its in-process client (when a model override is
given) or shares the default client. The registry exposes thread-safe
`Create`, `Get`, `Prompt`, `Cancel`, `Close`.

### Notification pump (per session)

```go
func (ms *managedSession) pump(ctx context.Context) {
    for {
        select {
        case <-ctx.Done():
            return
        case msg := <-ms.teaChan:
            switch m := msg.(type) {
            case llamington.SessionUpdateMsg:
                ms.recorder.RecordUpdate(m.Update)
            case llamington.PermissionRequestMsg:
                // auto mode: grant once
                _ = ms.client.RespondToRequest(m.RequestID, &acp.RequestPermissionResponse{
                    Outcome: acp.PermissionOutcome{
                        Type:     "selected",
                        OptionID: acp.PermissionAllowOnce,
                    },
                })
            case llamington.AskUserQuestionMsg:
                _ = ms.client.RespondToRequest(m.RequestID, &acp.AskUserQuestionResponse{Cancelled: true})
            case llamington.DisconnectedMsg:
                ms.recorder.SetError(m.Err)
                return
            }
        }
    }
}
```

Because each session has its own `teaChan`, demux is trivial — no session-ID
routing needed. The pump records streaming events while the synchronous `Prompt`
RPC runs concurrently; the `prompt` tool handler waits on the prompt result and
then snapshots the recorder.

## MCP tools exposed

| Tool | Input | Output | Notes |
|---|---|---|---|
| `create_session` | `cwd`, `model` (optional), `allowed_tools` (string[]), `max_turns`, `mcp_servers`, `allowed_bash_prefixes`, `auto_mode` | `{session_id}` | Builds an in-process client (per-session model override via `cfg.ForModel`, else shared default), `Initialize`, `NewSession` with `AllowedTools` set. `allowed_tools` empty = all tools. Starts the pump goroutine. |
| `prompt` | `session_id`, `text` | `{stop_reason, assistant_text, tool_calls, file_edits, summary}` | Runs `client.Prompt` in a goroutine; pump keeps recording; returns the recorder snapshot when the prompt completes. Auto-grants permissions. |
| `prompt_stream` | `session_id`, `text`, `_meta.progressToken` | `{stop_reason, assistant_text, tool_calls, file_edits, summary}` (final) | Same as `prompt`, but emits intermediate progress notifications (assistant chunks, tool-call starts/completions) keyed to the caller's MCP progress token. The final return is identical to `prompt`. |
| `get_session_state` | `session_id` | `{active, created_at, chunks, tool_call_count, file_edit_count, stop_reason}` | Lightweight status — no large payloads. |
| `get_session_output` | `session_id`, `include_raw_tool_results` (bool, default false) | `{assistant_text, tool_calls[], file_edits[], summary}` | Full output. `summary` is the human-readable digest (see below). |
| `cancel_prompt` | `session_id` | `{cancelled: bool}` | Calls `session.Cancel()`. |
| `close_session` | `session_id` | `{closed: bool}` | Cancels pump, `client.Close` (if session-owned), removes from registry. |

### `prompt_stream` progress notifications

mcp-go supports progress notifications via the `ProgressToken` in `_meta`. The
handler:

1. Extracts the progress token from the request `_meta`.
2. While the pump records events, a side-channel emits progress: one
   `notifications/progress` per assistant chunk (or batched) and one per
   tool-call status transition, each carrying `{session_id, type, ...}`.
3. When `client.Prompt` returns, emits the final structured result as the
   normal tool response.

This lets a streaming-capable host render incremental output, while a
non-streaming host simply ignores progress and gets the final result.

## The `summary` field

A compact, human-readable digest assembled by `internal/mcpserver/summary.go`
from the recorder, reusing `ToolSummarizer` for per-tool lines and a small
formatter for the file-edit roll-up. Example:

```
Ran 4 tools (2 edits, 1 search, 1 execute).
Edits: internal/foo.go (edit), cmd/bar/main.go (create).
Assistant: "I updated the foo handler and added a new entry point."
Stop reason: end_turn
```

## Wiring in `cmd/llamington/main.go`

```go
mcpMode := flag.Bool("mcp", false, "run as a stdio MCP server instead of the TUI")
...
if *mcpMode {
    os.Exit(mcpserver.Serve(cfg))
}
```

`mcpserver.Serve`:

1. Loads/normalizes the config (existing `llamington.LoadConfig` path).
2. Constructs a `SessionRegistry` with the default config.
3. Builds a default in-process client (for sessions without a model override),
   `Initialize`s it once, and starts its pump.
4. Registers the tools on `server.NewMCPServer("llamington", version)`.
5. Calls `server.ServeStdio(s)`.

`buildClient` is already a standalone helper in `main.go`; `mcpserver` either
calls it directly or calls `llamington.NewInProcessClient` with
`cfg.ForModel(model)`. No change to `main.go`'s existing paths beyond the new
flag branch.

## File layout (new files)

```
internal/mcpserver/
  server.go        // Serve(), tool definitions, mcp-go registration
  registry.go      // SessionRegistry, managedSession, pump goroutine
  recorder.go      // SessionRecorder, ToolCallRecord, FileEdit, Snapshot
  fileedit.go      // extractFileEdit() per-tool path extraction table
  summary.go       // buildSessionSummary() human-readable digest
  stream.go        // prompt_stream progress-notification wiring
  server_test.go   // end-to-end with fake provider (reuses inproc_test harness)
  recorder_test.go // unit tests for RecordUpdate / Snapshot
  fileedit_test.go // table-driven per-tool extraction
  summary_test.go  // golden digest output
  testdata/        // golden notification fixtures
```

No changes to `internal/agent`, `internal/bridge`, `internal/session`, or
`internal/acp` are required — the plumbing (AllowedTools, notifications, tool
kinds, summarizer, `ForModel`) already exists. The only touch to existing code
is the `-mcp` flag branch in `cmd/llamington/main.go` and possibly exporting
`buildClient` (or calling `NewInProcessClient` directly).

## Testing strategy

- **`recorder_test.go`**: feed canned `acp.SessionUpdate` values through
  `RecordUpdate`, assert `Snapshot()` — covers tool-call upsert, chunk
  accumulation, file-edit extraction.
- **`fileedit_test.go`**: table-driven per tool name with sample args JSON →
  expected `FileEdit`.
- **`summary_test.go`**: golden output for the digest formatter.
- **`server_test.go`**: in-process end-to-end using the fake provider from
  `internal/llamington/inproc_test.go` — create session, prompt, assert
  `get_session_output` returns the expected tool calls/edits. Reuses the
  existing test harness pattern.

## Implementation order

1. `recorder.go` + `fileedit.go` + `summary.go` with unit tests (no engine
   needed).
2. `registry.go` with a single default client and pump.
3. `server.go` with `create_session`, `prompt`, `get_session_state`,
   `get_session_output`, `cancel_prompt`, `close_session`.
4. Wire `-mcp` into `cmd/llamington/main.go`.
5. Add per-session model override in `create_session`.
6. Add `prompt_stream` + `stream.go`.
7. End-to-end `server_test.go`.