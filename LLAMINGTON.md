## About project ollama-acp

- Exposes Ollama (and OpenAI / Anthropic compatible APIs) to any Agent Client Protocol (ACP) client via a JSON-RPC over stdio server, then drives an LLM agent loop with tool calling, RAG context, permission gating, and conversation compaction.
- Provides a polished Terminal User Interface ("Llamington") as a chat client that speaks ACP over stdio and renders streaming responses, tool calls with diffs, permission dialogs, and slash commands.
- Bundles an MCP tools server ("ollama-acp-tools") that exposes file/shell/web tools to the agent. The agent can also call terminal, task, fs, and "ask_user_question" capabilities on the ACP client itself.
- Built in Go with Bubble Tea for the TUI, mark3labs/mcp-go for MCP, chromem-go for embeddings, and the Charmbracelet stack (lipgloss, glamour, bubbles) for styling.

### Features

- **ACP server (`ollama-acp`)**: line-delimited JSON-RPC 2.0 over stdio; methods include `initialize`, `session/new`, `session/load_context`, `session/prompt`, `session/cancel`, `session/get_system_prompt`, `session/set_system_prompt`, `session/list_permissions`, `session/clear_permissions` (server side) and `session/update`, `session/request_permission`, `fs/read_text_file`, `fs/write_text_file`, `terminal/{create,output,wait_for_exit,kill,release}`, `task/{start,list,stop,logs,read,input,release}`, `session/ask_user_question` (client side).
- **TUI client (`llamington`)**: Bubble Tea TUI with markdown rendering via glamour, syntax-highlighted diff blocks, command palette, permission dialog, question dialog, model picker, session picker, task picker, persistent input history, multiple themes (light, dracula, solarized, solarized-light, monokai, nord, gruvbox, tokyonight, catppuccin, onedark, github-dark, shadesofpurple, seoul256, seoul256-light, turbo, gelato).
- **MCP tools server (`ollama-acp-tools`)**: exposes `glob`, `grep`, `read`, `edit`, `write`, `insert`, `symbols`, `replace_lines`, `tree`, `stat`, `diff`, `undo`, `str_replace_editor`, `web_fetch`, `web_search`, plus optional `todo_*` helpers. Automatic post-edit syntax validation for Go, Python, JS, TS, JSON, YAML.
- **Multi-provider LLM**: Ollama native, OpenAI-compatible (LM Studio, vLLM, etc.), Anthropic (with prompt caching), Mistral, xAI Grok. Model chosen by `provider:model` prefix (e.g. `ollama:granite4:latest`, `openai:gpt-4o`, `anthropic:claude-3-5-sonnet-latest`, `xai:grok-4.6`).
- **RAG context**: fragments loaded from `LLAMINGTON.md` and `~/.llamington/knowledge/default.md`, embedded via Ollama (`nomic-embed-text` default), retrieved per prompt and injected as `<context>...</context>` prefix to the user message. Project fragments get a 1.20x score boost.
- **Permission system**: category-based rules (read auto-approve, write/bash ask user); server-side bash authorization pipeline — denylist → prefix allowlist → LLM assessor → ask — with a conservative shell-metacharacter guard (`internal/authz`).
- **Slash commands**: `/help`, `/clear`, `/compact`, `/context`, `/cache`, `/model`, `/models`, `/time`, `/rag [reload|search]`, plus user-defined custom commands from `.llamington/commands/*.md`.
- **Conversation management**: context truncation, summarization-driven auto-compact, session restore via `session/load_context`.
- **Transcript logging**: per-session JSONL logs of every message in/out, written under `TranscriptDir`.

## Language

- Go (1.25.6) — module `github.com/undefinedopcode/ollama-acp`.
- One external JS-style config format (JSON for TUI settings), YAML for server config.
- Markdown fragment files (`.llamington/commands/*.md`, `LLAMINGTON.md`) drive custom slash commands and RAG knowledge.

## Folder structure

```
ollama-acp/
├── cmd/
│   ├── llamington/         # Bubble Tea TUI client entry point (cmd/llamington/main.go)
│   ├── ollama-acp/         # ACP server entry point (cmd/ollama-acp/main.go)
│   └── ollama-acp-tools/   # MCP tools server entry point (main.go + validate.go)
├── internal/
│   ├── acp/                # ACP protocol types and method name constants
│   ├── agent/              # LLM agent loop, providers (Ollama, OpenAI, Anthropic), context mgmt
│   ├── authz/              # Bash authorization pipeline (denylist + prefix allowlist + LLM assessor)
│   ├── bridge/             # Glue: client capabilities (fs, terminal, task) ↔ agent + MCP tools
│   ├── config/             # Server YAML config + .env loader + API key resolution
│   ├── llamington/         # TUI: model, handlers, styles, themes, commands, client, diff
│   ├── planner/            # In-session plan tracking for multi-step tasks
│   ├── rag/                # Chromem-backed retrieval-augmented generation manager
│   ├── session/            # Session lifecycle (per-session MCPHost + agent)
│   ├── symbolextractor/    # Language-specific symbol trees (Go, Python, JS, TS, HCL, Markdown, Makefile)
│   ├── transcript/         # JSONL transcript logger
│   ├── transport/          # Stdio JSON-RPC transport + method dispatcher
│   └── vterm/              # Pseudo-terminal emulator (cell buffer + ANSI parser) for ACP terminal support
├── pkg/
│   ├── jsonrpc/            # Generic JSON-RPC 2.0 request/response/error types
│   └── web/                # URL fetch + DuckDuckGo search with caching
├── .claude/                # Local claude settings
├── .github/workflows/      # schema_check.yml
├── .llamington/            # Project-local slash command .md files and RAG defaults
├── CLAUDE.md               # Compact AI assistant instructions
├── LLAMINGTON.md           # This file (also RAG knowledge source)
├── Makefile                # build / test / clean / tidy / install / fmt / lint / check
├── README.md               # End-user README (Llamington TUI focus)
├── go.mod, go.sum          # Go module deps
└── *.go binaries (after build)
```

## How to build

**Build command**: `make` (or `make build`)
**Clean command**: `make clean`

The Makefile produces three binaries in the repo root:

```makefile
build:
    go build -o ollama-acp ./cmd/ollama-acp
    go build -o ollama-acp-tools ./cmd/ollama-acp-tools
    go build -o llamington ./cmd/llamington
```

Individual binaries can be built directly: `go build -o ollama-acp ./cmd/ollama-acp`.

Other useful Makefile targets: `make tidy` (go mod tidy), `make install` (go install all three cmds), `make fmt` (go fmt ./...), `make lint` (golangci-lint run), `make check` (fmt + test + lint).

## How to test

**Test command**: `make test` (or `go test ./...`)

The project uses Go's built-in `testing` package. Test files live alongside the package they exercise (e.g. `internal/llamington/*_test.go`, `cmd/ollama-acp-tools/validate_test.go`). The runner binary is plain `go test`.

## Required tools

**Needed tools**:
- Go 1.25.6+ (toolchain declared in `go.mod`)
- A running Ollama daemon for default model + embeddings (`ollama:granite4:latest`, `nomic-embed-text`)
- `golangci-lint` (only for `make lint`)
- Optional validators that `ollama-acp-tools` will detect and use post-edit: `python3` (for `.py`), `node` (for `.js`), `tsc` (for `.ts`), built-in for `.go` (`go vet`) and `.json`/`yaml` (Go stdlib parsers).

## Entry point

- ACP server: `cmd/ollama-acp/main.go` — `package main`, `func main()` builds config, transcript logger, stdio transport, bridge, session manager, and registers ACP method handlers. Version `0.1.1`, writes debug log to `/tmp/ollama-acp-debug.log`.
- TUI client: `cmd/llamington/main.go` — `package main`, `func main()` loads config, finds the `ollama-acp` binary (same dir → PATH), spawns it, opens a JSON-RPC client, registers handlers, and runs `tea.NewProgram(model, tea.WithAltScreen(), tea.WithMouseCellMotion())`.
- MCP tools server: `cmd/ollama-acp-tools/main.go` — `package main`, `func main()` builds `server.NewMCPServer` with all tools and calls `server.ServeStdio(s)`.

## Packages: github.com/undefinedopcode/ollama-acp

### `cmd/ollama-acp` — ACP server
- `main.go` — entrypoint; `Server` struct holds handler/sessionMgr/bridge/logger; `registerHandlers` wires ACP method names to handlers; `handleInitialize`, `handleSessionNew`, `handleSessionLoadContext`, `handleSessionPrompt`, `handleSessionCancel`, `handleListPermissions`, `handleClearPermissions`, `handleSlashCommand` (`/help`, `/clear`, `/compact`, `/context`, `/cache`, `/model`, `/models`, `/time`, `/rag`, `/rag reload`, `/rag search <query>`).

### `cmd/ollama-acp-tools` — MCP tools server
- `main.go` — registers tools: `glob`, `grep`, `read`, `edit`, `write`, `insert`, `symbols`, `replace_lines`, `tree`, `stat`, `diff`, `undo`, `str_replace_editor` (alias for `edit`), `web_fetch`, `web_search`. Todo tools are present in source but commented out.
- `validate.go` — `validators` map keyed by extension; `validateGo` runs `go vet .` (falls back to per-file vet outside modules); `validatePython` uses `py_compile`; `validateJS` uses `node --check`; `validateTS` tries `tsc --noEmit` then falls back to `node`; `validateJSON` uses Go's `json.Unmarshal`; `validateYAML` uses `yaml.v3`. Helpers `extractLineNumber`, `formatValidationError`, `getErrorContext` add friendly error reporting.
- `edit_test.go`, `validate_test.go` — Go tests for edit/validate behaviour.

### `cmd/llamington` — TUI client
- `main.go` — flags (`-config`, `-cwd`, `-acp`), loads `.env`, finds `ollama-acp` binary, creates `llamington.NewClient`, registers handlers, constructs `llamington.NewModel`, starts the read loop in a goroutine, and runs Bubble Tea with alt-screen + mouse.

### `pkg/jsonrpc`
- `types.go` — JSON-RPC 2.0 envelope. `Request{JSONRPC, ID, Method, Params}`, `Response{JSONRPC, ID, Result, Error}`, `Error{Code, Message, Data}`, `Message` (union). `RequestID` handles both string and integer IDs.

### `pkg/web`
- `web.go` — `URLCache` (in-memory TTL cache), `FetchURL(opts)` HTML→Markdown with offset/limit truncation, `Search` via DuckDuckGo HTML scrape, `SearchToMarkdown`, `ParseOffset`/`ParseLimit` helpers, `ConvertHTMLToMarkdown`, `cleanMarkdown`.

### `internal/acp`
- `types.go` — ACP protocol types: `ProtocolVersion`, `FlexibleVersion/Command/Env`, `Implementation`, `InitializeRequest/Response`, `ClientCapabilities{FS, Terminal}`, `AgentCapabilities{LoadSession, MCPCapabilities, PromptCapabilities, Commands []SlashCommand}`, `MCPServer` (with `FullCommand()`), `SessionMode/State`, `PromptRequest/Response`, `ContextMessage`, `ContentBlock`, `StopReason` constants, `SessionUpdateNotification`, `ToolCallInfo/Update/Content`, `PermissionRequest/Option/Outcome/RuleInfo`, `ListPermissionsResponse`, `ClearPermissionsResponse`, `Read/WriteTextFileRequest/Response`, `Terminal*Request/Response`, `Task*Request/Response`, `AskUserQuestionRequest/Response`, `UserQuestion`, `UserQuestionOption`.
- `methods.go` — string constants for both server-side and client-side ACP method names.
- `errors.go` — ACP error codes and helpers.

### `internal/transport`
- `stdio.go` — `StdioTransport` reads newline-delimited JSON from a `*bufio.Reader`, writes JSON lines to an `io.Writer` under a mutex.
- `handler.go` — `Handler` keeps `map[string]MethodHandler`, dispatches requests to handlers, correlates responses by ID via `pending map[string]chan *jsonrpc.Response`, supports `Call(ctx, method, params)` and `Notify(...)`. Backed by `MessageLogger` interface (used by `transcript.Logger`).

### `internal/session`
- `manager.go` — `Manager` holds `sessions map[string]*Session` plus client capabilities. `NewSession(req)` creates a session (UUID), `GetSession`, `CloseSession`, `CloseAll`.
- `session.go` — `Session` carries CWD, allowed bash prefixes, agent, transcript, MCPHost. Exposes `Prompt(ctx, text, PromptCallbacks)`, `Cancel()`, `Agent()`, `SetSystemPrompt`, etc. `PromptCallbacks{OnToolApproval, OnToolCall, OnToolResult, OnChunk, OnCompacted}`.

### `internal/agent`
- `types.go` — `Role` enum (`system`, `user`, `assistant`, `tool`), `Message`, `ToolCall`, `Tool`, `ToolHandler`, `ChatRequest`, `ChatResponse`, `Usage`, `StreamCallback`, `StreamChunk`, `Provider` interface (`Chat`, `ChatStream`), `AgentCallbacks{OnToolCall, OnToolResult, OnChunk, OnApproval, OnContextTruncated, OnCompacted}`.
- `agent.go` — `Agent` struct (provider, model, system prompt, tools, messages, maxTurns, numCtx, contextManager, maxToolResult, ragQuery, cacheStats). `RunStreaming` is the main agent loop: RAG lookup → truncate via `ContextManager` → inject `<context>` → `provider.ChatStream` → handle tool calls → auto-compact → repeat. Also: `CompactHistory`, `CompactWithLLM`, `CompactHistoryWithContext`, `findKeepBoundary`, `buildCompactionPrompt`, `RestoreHistory`, `ClearMessages`, `ContextInfo`, `shouldAutoCompact`, `CacheStats`, `Close`.
- `context.go` — `ContextManager` for token-based truncation, message summarization, and per-tool result compression.
- `ollama.go` — `OllamaProvider` (`baseURL`, `client`, `Chat`, `ChatStream`, `buildRequest`, `parseResponse`, `GetModelContextSize`). Streaming NDJSON, `nomic-embed-text` for context size detection on cloud models, `cloudDefaultContext = 128000`.
- `openai.go` — `OpenAIProvider` for OpenAI-compatible APIs (LM Studio, vLLM, Mistral, xAI Grok). `normalizeToolParameters` rewrites Anthropic-style schemas for OpenAI.
- `anthropic.go` — `AnthropicProvider` with prompt-cache support (`CacheControl: {"type": "ephemeral"}`), retry with backoff (`anthropicMaxRetries`, `isRetryableStatus`, `parseRetryAfter`, `sleepWithContext`), SSE event parsing, `mergeConsecutiveMessages`, `toContentBlocks`, `mapAnthropicStopReason`, `logAnthropicUsage`.
- `mcp.go` — `MCPHost` for spinning up per-session MCP servers and translating between agent tool calls and MCP requests.
- `tool_summary.go` — human-readable summaries for tool results shown in the TUI.
- `*_test.go` — Go tests.

### `internal/bridge`
- `bridge.go` — `BridgeConfig{Model, ProviderURL, APIKey, ContextSize, ModelContextSizes}`, `Bridge` struct (handler, permManager, model, providerURL, apiKey, contextSize, modelContextSizes, ragConfig, ragManagers map[string]*rag.Manager, planner). `SetupSession` wires the per-session MCPHost (including `ollama-acp-tools`), wraps tools with permission checks, exposes system prompt, registers in-process tools (`recall`, `bash`, `task_*`, `ask_user_question`). `ListModels`/`listOllamaModels`/`listOpenAIModels`/`listAnthropicModels`. `buildSystemPrompt` constructs the static system prompt, `filterHiddenTools` strips user-hidden tools, `supportedTransports` tracks which transports a server can speak.
- `permissions.go` — `PermissionRule{Kind, MatchType, Pattern, Allowed}`, `PermissionManager` (`CheckPermission`, `findMatchingRule`, `requestPermission`, `cacheRule`, `SetSessionCWD`, `ListRules`, `ClearRules`, `ClearSession`). Helpers: `normalizePath`, `isUnderFolder`, `buildOptions`, `extractCommand`, `extractPath`, `normalizeCommand`.
- `permissions_test.go` — Go tests.

### `internal/rag`
- `rag.go` — `Config{Enabled, EmbeddingModel, EmbeddingURL, MaxFragments, MinSimilarity, ChunkSize}`, `Manager` wrapping a `chromem.DB`. `Load`, `Query`, `Search`, `Reload`, `Enabled`, `Status`. `Fragment{ID, Content, Source, Section}`. `SearchResult`, `Status`, `projectBoost = 1.20`, `DefaultConfig`, `DefaultChunkSize = 2000`, `runtime()` (build info).
- `loader.go` — `LoadMarkdownFile` (splits by `## ` headers), `SplitOversizedFragments`, `splitContent`, `splitByLines`, `LoadTextFile`, `LoadDocDir`, `ParseMarkdownString`.
- `defaults.go` — built-in fragments (effective Go, etc.).
- `rag_test.go` — Go tests.

### `internal/authz`
- Single package that decides whether a bash command runs. `Pipeline.Check(ctx, command, cwd)` returns a `Decision{Action, Reason, Stage}` and encodes the SEC-4 waterfall: **denylist → prefix allowlist → LLM assessor → ask**.
- `allowlist.go` — `shellMetaChars` and `IsCommandAllowed(cmd, prefixes)`. Conservative matching: token-boundary prefix match, rejects any command containing `; | & > \` $ ( ) { } newline` or other shell metacharacters.
- `denylist.go` — `CheckDenylist`/`AssessDenylist` plus the built-in irreversible-command patterns (`rm -rf`, `dd if=`, `mkfs`, `git push --force`, pipe-to-shell, ...) and `Verdict`/`Assessment` types.
- `assessor.go` — `Assessor` interface, `LLMAssessor` (fail-closed model classifier with confidence threshold, timeout, extra deny patterns) and `NoopAssessor`.
- `authz.go` — `Pipeline`, `Action` (Allow/Deny/Ask), `Stage`, and the `Check` waterfall. A denylist hit can never be auto-allowed; an assessor is consulted only for commands that neither hit the denylist nor match an allowed prefix.

### `internal/planner`
- `planner.go` — `Planner` (per-session multi-step plans). `SetPlan`, `GetPlan`, `UpdateStep`, `RemoveSession`, `FormatBrief`, `FormatPlan`.
- `types.go` — `Plan`, `Step` types.
- `tools.go` — `createTaskStartTool`, `createTaskListTool`, `createTaskStopTool`, `createTaskLogsTool`, `createTaskReadTool`, `createTaskInputTool`, `createTaskReleaseTool` (in-process task tools that bridge to ACP client task APIs).
- `planner_test.go` — Go tests.

### `internal/transcript`
- `logger.go` — `Logger` writes per-session JSONL files (`StartSession`, `LogIncoming`, `LogOutgoing`, `Close`).
- `logger_test.go` — Go tests.

### `internal/symbolextractor`
- `common.go` — `LanguageID`, `Symbol{SymbolType, Language, Position, EndPos, Children, Parent, Receiver, DataType, TypeInfo, DocString, Decorators, Modifiers, IsStatic, IsClass, IsAsync, SetLanguage, Icon, String, formatDefault/Go/Python/JavaScript/TypeScript/HCL/Markdown/Makefile}`, `SymbolType` constants, `BuildSymbolTree`.
- `golang.go` — `BuildGolangSymbolTree` using `go/ast` and `go/parser`. Extracts gen decls, func decls, struct fields, interface methods.
- `python.go`, `javascript.go`, `typescript.go`, `hcl.go`, `markdown.go`, `makefile.go` — language-specific symbol extractors.

### `internal/vterm`
- `vterm.go` — `VTerm` (cell buffer + ANSI parser + pty). `WithSize`, `WithCWD`, `WithEnv`, `WithDebugLogger`. `readPTY`, `Snapshot`, `Write`, `Resize`, `Kill`, `Close`, `IsRunning`, `ExitCode`, `Done`.
- `cell.go` — `Cell` and `CellBuffer` (grid of cells with fg/bg colours and attributes).
- `ansi_parser.go` — `ANSIParserCells` translating ANSI escape sequences into cell writes.
- `vterm_test.go` — Go tests.

### `internal/config`
- `config.go` — `RAGConfig{Enabled, EmbeddingModel, EmbeddingURL, MaxFragments, MinSimilarity, ChunkSize}`, `Config{Model, ProviderURL, APIKey, ContextSize, ModelContextSizes, TranscriptDir, RAG}`, `DefaultConfig`, `Load`, `DefaultConfigPath = ~/.ollama-acp/config.yaml`, `ResolveAPIKey(model, current)` (auto-detects `ANTHROPIC_API_KEY`/`MISTRAL_API_KEY`/`OPENAI_API_KEY` from model prefix).
- `env.go` — `.env` file parser (`LoadEnvFile`).
- `config_test.go` — Go tests.

### `internal/llamington` — TUI core
- `client.go` — `Client` runs `ollama-acp` as a child process and speaks JSON-RPC 2.0 over stdio (mirrors `internal/transport` but with a TUI consumer). `ClientOptions{Model, ProviderURL, APIKey, ContextSize}`. Methods: `Run`, `Call`, `Notify`, `Initialize`, `NewSession`, `Prompt`, `Cancel`, `GetSystemPrompt`, `SetSystemPrompt`, `ListPermissions`, `ClearPermissions`, `LoadContext`, `RespondToRequest`, `RespondWithError`. Tracks pending requests by ID and dispatches incoming requests to registered handlers.
- `model.go` — `Model` is the Bubble Tea `tea.Model`. Holds `client`, `handlers`, `sessionID`, `cwd`, `config`, `teaChan`, `viewport`, `textarea`, `spinner`, `styles`, dialogs (`PermissionDialog`, `ModelDialog`, `CommandDialog`, `PromptDialog`, `SessionDialog`, `TaskDialog`, `QuestionDialog`), `messages []ChatMessage`, `toolCalls map[string]*ToolCallState`, `history *History`, `mdRenderer`. Implements `Init`, `Update`, `View`, `listenForMessages`, `initializeConnection`, `sendPrompt`, `handleClientCommand`, `handlePermissionsCommand`, `toggleLastToolExpansion`, `toggleAllToolExpansion`, `handleToolClick`, `updateMarkdownRenderer`, `renderMarkdown`, `updatePermissionDialog`, `updateQuestionDialog`, `advanceQuestion`, `updateModelDialog`, `showCommandDialog`/`updateCommandDialog`/`filterCommands`, `showPromptEditor`/`updatePromptDialog`, `showSessionDialog`/`updateSessionDialog`/`loadSession`, `showTaskDialog`/`refreshTaskDialog`/`updateTaskDialog`/`renderTaskDialog`, `saveSystemPrompt`, `switchModel`, `handleSessionUpdate`, `overlayDialog`, `renderChat`, `renderStreamingBlock`, `formatConnectionError`, `renderBanner`, `renderToolCall`, `renderToolDetails`, `renderStatus`, `renderPermissionDialog`/`preparePermissionContent`, `renderQuestionDialog`, `renderModelDialog`, `renderCommandDialog`, `renderPromptDialog`, `renderSessionDialog`. Helper utilities: `highlightLine`, `highlightDiffLine`, `hexToAnsiForeground`, `highlightLineWithBackground`, `hexToAnsiBackground`, `parseHexColor`, `injectBackgroundAfterResets`, `expandTabs`, `ansiVisibleLen`, `stopReasonNote`, `shortenToolName`, `getToolSummary`, `extractJSONField`, `extractJSONNumber`, `extractExitCode`, `extractMCPText`, `extractStartLine`, `unescapeJSON`, `shortPath`, `truncateLines`, `getGitBranch`. Messages: `PromptLoadedMsg`, `SessionsLoadedMsg`, `SessionLoadedMsg`, `PromptSavedMsg`.
- `handlers.go` — `Handlers` owns `terminals map[string]*terminal` (each `*vterm.VTerm`) and `tasks map[string]*taskMeta`. `RegisterHandlers(client)` subscribes to `fs/read_text_file`, `fs/write_text_file`, `terminal/{create,output,wait_for_exit,kill,release}`, `task/{start,list,stop,logs,read,input,release}`. Exposes `Tasks`, `TaskCount`, `StopTask`, `ReleaseTask`, `TaskLogs`, `TaskInput`.
- `messages.go` — Bubble Tea message types (`ConnectedMsg`, `DisconnectedMsg`, `SessionUpdateMsg`, `PromptDoneMsg`, `PermissionRequestMsg`, `FSReadRequestMsg`, `FSWriteRequestMsg`, `TerminalRequestMsg`, `AskUserQuestionMsg`, `ErrorMsg`, `PromptSendingMsg`, `StreamTickMsg`, `ModelSwitchedMsg`, `ModelSwitchErrorMsg`).
- `commands.go` — `CustomCommand{Name, Description, Args, Content}`, `LoadCommands` (merges global `~/.llamington/commands/*.md` with project `.llamington/commands/*.md`, project overrides), `loadCommandsFromDir`, `parseCommandMeta`, `extractHeading`.
- `config.go` — `ModelConfig`, `RAGConfig`, `Config{Models, Model, ProviderURL, MCPServers, AllowedBashPrefixes, Theme, RAG, HiddenTools, MaxTurns}`. `ResolveAPIKey`, `ActiveModel`, `SetActiveModel`, `SelectedIndex`, `DefaultConfig`, `LoadConfig`, `Save`, `SetTheme`, `DefaultConfigPath = ~/.llamington/settings.json`. `History` (input history with `Up`/`Down`/`Reset`/`Save`/`Load`/`Add`).
- `diff.go` — LCS-based line diff (`diffLines`) and `renderDiffBlock` for colour-highlighted diff output.
- `styles.go` — `Styles` struct (lipgloss styles for every UI surface) + theme functions: `defaultTheme`, `lightTheme`, `draculaTheme`, `solarizedTheme`, `solarizedLightTheme`, `monokaiTheme`, `nordTheme`, `gruvboxTheme`, `tokyonightTheme`, `catppuccinTheme`, `onedarkTheme`, `githubDarkTheme`, `shadesOfPurpleTheme`, `seoul256Theme`, `seoul256LightTheme`, `turboTheme`, `gelatoTheme`. `ThemeNames`, `IsLightTheme`, `GetTheme(themeName)`.
- `chroma_styles.go` — registers the chroma syntax styles for themes chroma ships no match for (`shades-of-purple`, `seoul256`, `seoul256-light`, `turbo`, `gelato-pastello`). Each is built from its own `Theme`, so the surface/gutter/error colors can't drift from the palette; only the syntax-specific hues are declared separately.
- `surface.go` — `paintFrame`, the single pass that paints the theme's `Surface` (Fg/Bg) over every cell of the composed frame at the end of `View()`.
- `*_test.go` — Go tests for config, diff, commands, handlers.

## Documentation

- `README.md` — user-facing README oriented around the Llamington TUI.
- `CLAUDE.md` — terse AI-assistant instructions: build with `make`, test with `go test ./...`, project structure, "how to add a slash command", "how to add a new MCP tool to ollama-acp-tools" with the rule that all tools live in `cmd/ollama-acp-tools/main.go`, configuration file locations, API-key resolution order, agent-loop summary, permission categories, RAG overview, and how-to-edit / how-to-commit guidance.
- `LLAMINGTON.md` (this file) — dual-purpose: AI assistant knowledge + RAG fragment source. The RAG loader treats `##` headings as fragment delimiters and ignores `#` (single) titles.
- `.llamington/commands/*.md` — three project-level custom slash commands: `add-tool.md`, `plan.md`, `review-pending-changes.md`. Each is a free-form Markdown instruction loaded as a `CustomCommand` and invoked via `/add-tool`, `/plan`, `/review-pending-changes` in the TUI.
- `.llamington/RAG/effective_go.md` — built-in RAG content (Effective Go summary).
- `.github/workflows/schema_check.yml` — CI workflow that runs `cfn-lint` against a schema file (env var `SCHEMA_FILE`).

## Code Patterns

- **Stdio JSON-RPC 2.0**: every ACP interaction is one JSON object per line on stdin/stdout. `pkg/jsonrpc` defines envelopes, `internal/transport/stdio.go` handles I/O, `internal/transport/handler.go` dispatches `MethodHandler`s keyed by method name with a `pending map[string]chan *jsonrpc.Response` for correlation.
- **Method handler registration**: a `Handler` exposes `Register(method string, h MethodHandler)`. Server handlers are wired in `cmd/ollama-acp/main.go:registerHandlers`; client handlers are wired in `internal/llamington/client.go:Register` and processed by `internal/llamington/handlers.go:RegisterHandlers`. Mirrors in the TUI use Bubble Tea messages instead of channels.
- **Per-session state**: `internal/session/manager.go` keeps `sessions map[string]*Session`. Each `Session` owns its own agent, MCP host, transcript, allowed bash prefixes. `CleanupSession` is called on close.
- **Tool wrapping pipeline**: `Bridge.wrapToolsWithPermissions` wraps every tool with `PermissionManager.CheckPermission`. Categories come from `toolKinds` and `GetToolKindFromName`. Auto-allow for `read`; ask user for `write` and `bash`; bash commands are routed through the `internal/authz` pipeline (denylist → prefix allowlist → LLM assessor → ask), with prefixes coming from config + per-session settings.
- **Agent loop with callbacks**: `Agent.RunStreaming` is a `for { }` loop calling `provider.ChatStream` then iterating `resp.ToolCalls` with three phases per tool — `OnApproval` (sends pending + permission prompt), `OnToolCall` (sends in-progress), then `executeTool` + `OnToolResult` (sends completed/failed). Uses `OnChunk` to forward streaming text and `OnCompacted` after auto-summarisation.
- **Context injection via RAG**: when a RAG manager is configured, `ragQuery(ctx, prompt, k)` runs before the chat call. If `ragContext != ""` it is prepended as `<context>\n...\n</context>\n\n` to the *last user message* in a copy of `messagesToSend`, leaving the stored history unchanged.
- **Slash command dispatch**: `/`-prefixed prompts route to `handleSlashCommand` in `cmd/ollama-acp/main.go`. Each case is a top-level `if/else` branch (e.g. `/help`, `/clear`, `/compact`, `/context`, `/cache`, `/model [name]`, `/models`, `/time`, `/rag [reload|search]`). TUI side exposes them as a filterable command palette (`/Commands` / `:`).
- **Custom slash commands from Markdown**: `internal/llamington/commands.go:LoadCommands` reads `~/.llamington/commands/*.md` and project `.llamington/commands/*.md` (project overrides global on name collision). Each `.md` file becomes a `CustomCommand{Name, Description, Args, Content}`; when invoked, the body is sent as the user message.
- **MCP tools server pattern**: tools are added in `cmd/ollama-acp-tools/main.go` only — `toolFunc() mcp.Tool` defines schema, `handleXxx(ctx, req) (*mcp.CallToolResult, error)` runs the work, and `s.AddTool(tool, handler)` wires them. Helper `paramError`, `errorResult`, `textResult`, `textResultWithTodoReminder` keep responses consistent.
- **Param aliasing**: `str_replace_editor` is an alias for `edit` — it accepts both `path` and `file_path`, `old_str` and `old_string`, `new_str` and `new_string`, then delegates.
- **Post-edit syntax validation**: a `validators` map keyed by file extension dispatches to `validateGo`/`validatePython`/`validateJS`/`validateTS`/`validateJSON`/`validateYAML`. Errors carry file path, parsed line number, and a 5-line context window.
- **TUI model**: standard Bubble Tea `tea.Model` (`Init`/`Update`/`View`). Streaming text uses a `StreamTickMsg` to throttle re-renders. The viewport holds chat history; a textarea collects input. Dialogs are rendered in `overlayDialog` above the chat. Theme is applied via `Styles` lookup in `styles.go`.
- **LCS-based line diff**: `internal/llamington/diff.go:diffLines` builds an O(n*m) LCS table then backtracks to emit `DiffEqual`/`DiffDelete`/`DiffInsert` ops; `renderDiffBlock` colours them with lipgloss backgrounds and line numbers from `highlightDiffLine`.
- **ANSI-aware terminal display**: `internal/vterm` keeps a `Cell` grid fed by an `ANSIParserCells` so ACP `terminal/output` notifications can be snapshotted into the TUI as plain text with colour information.
- **Per-session transcript logging**: `internal/transcript/logger.go:Logger` opens `<TranscriptDir>/<session-id>.jsonl`, writes one JSON-encoded `Message` per inbound and outbound message via `LogIncoming`/`LogOutgoing`.
- **Multi-provider LLM abstraction**: `Provider` interface in `internal/agent/types.go` with `Chat(ctx, req)` and `ChatStream(ctx, req, cb)`. Concrete: `OllamaProvider` (NDJSON streaming, `GetModelContextSize`), `OpenAIProvider` (SSE, `normalizeToolParameters`), `AnthropicProvider` (SSE, prompt cache, retry/backoff, `mergeConsecutiveMessages`). Selection by `provider:model` prefix; `Bridge.SetupSession` chooses based on prefix.
- **Strict bash allowlist**: `internal/authz.IsCommandAllowed` rejects any command containing a shell metacharacter even if a prefix matches, so `allowedBashPrefixes: ["git status"]` cannot be widened by `git status; rm -rf /`. The `authz` denylist (`authz.CheckDenylist`) runs **before** the prefix allowlist as defense-in-depth, so a denylisted command (`rm -rf`, `git push -f`, ...) is never auto-approved even when its prefix is allowed. **Warning:** prefixes should be full command stems, not bare binaries — the metacharacter guard cannot stop an allowed binary executing code via its own arguments, so `git`/`find`/`xargs`/`tar`/`npm` entries effectively allow arbitrary code execution (`git -c core.pager=... log`, `find -exec`, `tar --checkpoint-action=exec=...`). Prefer `git status` over `git`.
- **Anthropic prompt caching**: `AnthropicProvider` adds `CacheControl: {"type": "ephemeral"}` to system + tool definitions, tracks `cache_creation_input_tokens` / `cache_read_input_tokens` in `Agent.cacheStats`, exposed via `/cache`.

## Code State

### Missing features / not-yet-implemented

- Todo MCP tools (`todo_start`, `todo_done`, `todo_skip`, `todo_list`) are defined in `cmd/ollama-acp-tools/main.go` but the `s.AddTool(...)` calls are commented out — comment says "reasoning models have their own planning".
- `cmd/ollama-acp/main.go.backup` exists alongside `main.go` — leftover from a refactor that should probably be removed (it's already in `.gitignore` for binaries but not for `.backup`).
- `modelContextSizes` is loaded from server config but only `cloudDefaultContext = 128000` is set as fallback in `internal/agent/ollama.go`. Other models fall back to a hard-coded default.
- Dynamic intent RAG (client-side intent detection + on-demand RAG lookup in the TUI) has been **removed** (was disabled as "too noisy"). The `RAGConfig.DynamicReasoning` config field is now unread and is a deprecation candidate. RAG retrieval runs server-side per prompt; `/rag` is handled entirely by the server.

### Observed bugs / rough edges

- `LLAMINGTON.md` is used both as AI-assistant project knowledge and as a RAG fragment source. The loader (`internal/rag/loader.go`) ignores top-level `#` titles and splits on `##` headers, so every section in this file becomes a retrievable fragment — reformatting can change RAG retrieval results.
- `internal/llamington/model.go` is ~4,000 lines and mixes UI rendering, command parsing, and streaming state; this makes it hard to test individual concerns. There is no `model_test.go`.
- The shell-command helper `textResultWithTodoReminder` references a "todo reminder" but the todo tools are disabled, so it just emits text.
- `/model <name>` switching uses positional parsing inside `handleSlashCommand`; if a model name contains spaces the model is treated as multi-token and fails the `Models` lookup, falling back to legacy fields.
- Session restore (`session/load_context`) synthesises `restored_<n>` tool call IDs; downstream providers that depend on monotonic IDs (Anthropic) may reject repeated restorations within the same session.
- `internal/bridge/bridge.go` builds the system prompt once in `buildSystemPrompt`; runtime tool additions (e.g. via custom commands) won't be reflected without recreating the session.
- `internal/transport/handler.go:handleRequest` invokes handlers synchronously; long-running handlers (e.g. streaming) block other RPC dispatch on the same goroutine.

### Areas for improvement

- **Tests**: `cmd/ollama-acp-tools/main.go` (2,215 lines) has tests only for `edit` and `validate`; the rest (glob, grep, read, write, insert, symbols, tree, stat, web_fetch, web_search) are uncovered. `internal/agent/agent.go` has no `agent_test.go`. `internal/llamington/model.go` and `handlers.go` have minimal tests (only task handlers). Add coverage for: tool result truncation, permission flow, RAG query path, slash-command dispatch, ACP session restore.
- **Error handling**: many internal helpers (`loadCommandsFromDir`, `LoadTextFile`) silently swallow errors and continue. Add a `slog.Debug` or a structured error surface for observability.
- **Code structure**: split `internal/llamington/model.go` into smaller files (e.g. `model_render.go`, `model_dialogs.go`, `model_stream.go`) and extract reusable styles into `internal/llamington/styles.go`. Same for `cmd/ollama-acp-tools/main.go` — split each tool into its own file.
- **Concurrency**: `internal/llamington/handlers.go` uses `sync.RWMutex` for terminals and tasks, but `internal/llamington/client.go` uses separate mutexes for `pending`, `handlers`, and `writeMu`. Audit for deadlocks on concurrent `Notify` + `Call`.
- **Performance**: `internal/llamington/diff.go:diffLines` is O(n*m). For large file edits (>5k lines) consider Myers diff or `github.com/sergi/go-diff`.
- **Observability**: `cmd/ollama-acp/main.go` writes a debug log to `/tmp/ollama-acp-debug.log` but there is no structured per-request logging on the client side. Consider adding slog to `internal/llamington/client.go` behind a verbose flag.
- **Configuration validation**: `internal/config/config.go:Load` reads YAML with no schema validation; malformed config produces an opaque error. Add `jsonschema`-style validation for `~/.ollama-acp/config.yaml`.
- **RAG**: `internal/rag/loader.go:LoadMarkdownFile` is order-sensitive (it accumulates into the current section only when `currentSection != ""`). Sections at the very top of a file before any `##` are silently dropped — surface a warning.
- **Tool listing**: `Bridge.ListModels` already supports `listOllamaModels`/`listOpenAIModels`/`listAnthropicModels` but the TUI model picker only knows what is in `Config.Models`; consider auto-refreshing from the provider.
- **Permissions UX**: `internal/bridge/permissions.go:requestPermission` sends the request to the client and blocks; consider adding a default-deny timeout that auto-rejects after N seconds.
- **Slash command help**: `/help` is hard-coded in `handleInitialize.AgentCapabilities.Commands`. When a custom command is added to `~/.llamington/commands/*.md`, it should appear in `/help` output — currently it only appears in the TUI command palette, not in the server-advertised slash command list.
- **Removed file**: `cmd/ollama-acp/main.go.backup` should be deleted (or moved to a `history/` directory) before the next release.
- **CI**: `.github/workflows/schema_check.yml` references `SCHEMA_FILE` env var but no workflow file sets it, so the job never runs. Either remove the workflow or wire it to the relevant schema.
- **Lint baseline**: add a `.golangci.yml` so `make lint` produces deterministic output across contributors.
- **Dependency pinning**: `go.mod` mixes `v0`/`v1`/`beta` packages. Consider running `go mod tidy -compat=1.25` and pinning direct deps via `go.sum`-only check.
