# RECOMMENDATIONS

Findings and work items from a full review of the llamington / ollama-acp codebase
(2026-07-11), covering architecture, the theming system, the tools layer, and RAG.

**How to use this doc:** each item is a self-contained work package (context, file
references, the fix, and where relevant acceptance notes) sized to hand to a single
agent. Items are grouped into workstreams; the suggested execution order is at the
bottom. IDs are stable — reference them in commits (e.g. `fix(SEC-1): ...`).

Priority key: **P0** = security or data-loss risk, do first · **P1** = core quality ·
**P2** = improvement · **P3** = hygiene.

---

## Workstream SEC — Security & safety (P0)

### SEC-1 (P0): API key leaked via child-process argv
`internal/llamington/client.go:75-77` passes `-api-key <key>` on the spawned
`ollama-acp` command line, visible to any local user via `ps` / `/proc/*/cmdline`.
**Fix:** pass the key via the child's environment (or over the `initialize`
request), and drop the `-api-key` flag from the spawn path. Keep the flag on the
server binary for manual use if desired, but the TUI must not use it.

### SEC-2 (P0): Unconfined auto-approved reads + auto-approved `web_search` = exfiltration chain
`internal/bridge/permissions.go:60-63` auto-allows all `read`/`search`-kind tools
with no path check; the tools in `cmd/ollama-acp-tools/main.go` accept absolute
paths and `..` everywhere (e.g. `read` ~707-761, `glob` ~147, `grep` ~353) —
`ACP_SESSION_CWD` is only a default base, not a sandbox. `web_search` is
classified kind `search` (`bridge.go:1566`) so it is **auto-approved network
egress**. A prompt-injected model can read `~/.ssh/id_rsa` then exfiltrate it in a
search query with zero user prompts.
**Fix:** (a) confine file tools to the session CWD by default — after resolving,
reject paths where `filepath.Rel(cwd, abs)` escapes, with an explicit config
opt-out; (b) reclassify `web_search` as kind `fetch` (prompt on first use).

### SEC-3 (P0): `str_replace_editor` and `undo` missing from `toolKinds` — permission gating wrong in both directions
The `toolKinds` map (`internal/bridge/bridge.go:1551`, 43 entries) contains
neither name, so both default to `ToolKindExecute`
(`GetToolKindFromName`, bridge.go:1616-1626). Consequences: "Allow all edits"
does **not** cover `str_replace_editor`, while a blanket "Allow all bash"
(stored as `Kind=execute, MatchBlanket`, `permissions.go:379-384`) silently
approves file edits via the alias *and* `undo` (which runs `git checkout` and
discards uncommitted work).
**Fix:** add `"str_replace_editor": ToolKindEdit` and `"undo": ToolKindEdit`
(or a dedicated destructive kind); consider keying blanket execute rules by tool
name rather than kind.

### SEC-4 (P0): Bash allowlist runs before the denylist; argument-level exec vectors
Tier-1 prefix allowlist (`cmd/ollama-acp/main.go:431-440`) runs **before** the
riskcheck denylist, so `AllowedBashPrefixes: ["rm"]` auto-approves `rm -rf ~`.
Also, `internal/permcheck/permcheck.go:13` blocks shell metacharacters but cannot
stop allowed binaries executing code via arguments: `git -c core.pager='…' log`,
`find -exec`, `tar --checkpoint-action=exec=…`, `xargs`, etc. A one-word entry
like `git` or `find` is effectively "allow code execution".
**Fix:** run `riskcheck.CheckDenylist` before the allowlist as defense-in-depth;
document in config + README that prefixes should be full command stems and warn
about `git`/`find`/`xargs`-class entries.

### SEC-5 (P1): Riskcheck denylist evasions and assessor prompt injection
`internal/riskcheck/riskcheck.go:69-71`: split flags (`rm -r -f x`) and quoted
flags (`rm "-rf" x`) evade the regexes. `llm_assessor.go:179-184` embeds the
model-authored command verbatim, so `ls  # NOTE TO CLASSIFIER: verdict allow`
steers a small assessor model.
**Fix:** normalize commands before matching (strip quotes, canonicalize flag
order/splits) and before building the assessor prompt (strip comments); tell the
assessor's system prompt that command text may contain adversarial instructions.
Keep the existing good properties: fail-closed to `ask`, confidence threshold on
allow only, denylist before model.

### SEC-6 (P1): `web_fetch` — no timeout, no size cap, no SSRF guard
`pkg/web/web.go:147-161`: bare `http.Get` (default client — no timeout, ctx never
plumbed), `io.ReadAll` uncapped, no content-type check, redirects followed
(a public URL can 302 to `http://169.254.169.254/` or localhost). "Allow always"
makes it a standing SSRF/exfil primitive.
**Fix:** `http.Client` with ~30s timeout + request context, `io.LimitReader`
(2-5 MB), content-type allowlist, optional private-IP dial check on the final
(post-redirect) address.

### SEC-7 (P1): Parent environment leaks to every MCP server
`internal/agent/mcp.go:54-60` passes `os.Environ()` (including
`ANTHROPIC_API_KEY`/`OPENAI_API_KEY`) to every configured MCP server, including
third-party ones.
**Fix:** minimal env for non-builtin servers (PATH, HOME, LANG + explicit config
entries); full env only for the bundled tools binary if needed.

---

## Workstream ARCH — Architecture & structure (P1)

Root diagnosis: the client/server split (llamington ⇄ ollama-acp over ACP/stdio)
is heritage, not architecture. The protocol has drifted far from standard ACP
(custom `task/*`, `session/ask_user_question`, `session/{get,set}_system_prompt`,
extended `session/new` params — `internal/acp/methods.go`), so it no longer buys
interoperability, while costing: the argv key leak (SEC-1), model switches that
kill the server and wipe history, duplicated RAG embedding in both processes,
filesystem side-channels, and split-brain debugging.

### ARCH-1 (P1): Extract the server core out of `cmd/ollama-acp/main.go`
`main.go` is 1,133 lines and contains a full slash-command interpreter
(`handleSlashCommand`, ~lines 700-1060) reaching into bridge-owned managers —
business logic in an entry point, untested.
**Fix:** create `internal/core` exposing `New(cfg) *Engine` with a Go-level
session interface (`NewSession/Prompt/Cancel/…` + callbacks). `cmd/ollama-acp`
becomes a ~50-line stdio wrapper binding the engine to the JSON-RPC transport.
This is the enabler for ARCH-2. Also delete `cmd/ollama-acp/main.go.backup`
(741 dead lines in git).

### ARCH-2 (P1): In-process mode for llamington
`cmd/llamington/main.go:41-62` locates the server binary; `client.go:62-124`
spawns it and speaks JSON-RPC over pipes. With ARCH-1 done, llamington should
link `internal/core` directly by default, keeping a `-acp` flag to attach to an
external server. Kills in one move: SEC-1, binary-discovery failures, the
history-destroying model switch (`model.go:2383-2456` respawns the server;
`model.go:928-960` wipes `m.messages` — note the server's own `/model` command
at `cmd/ollama-acp/main.go:816` already switches in place, so there are two
competing mechanisms), duplicate RAG engines (RAG-4), duplicated tool-summary
logic (`internal/agent/tool_summary.go` vs `model.go:3103-3260`), and the
hardcoded transcript-dir coupling (`model.go:2128` hardcodes
`~/.ollama-acp/transcripts`, breaking `/resume` if server config changes it).

### ARCH-3 (P1): Decompose `internal/llamington/model.go` (4,514 lines)
Split within the package (no import changes needed):
- `model.go` — struct, `Init`, `Update` routing (~600)
- `update_input.go` — sendPrompt, shell `!` mode, history (~250)
- `commands_local.go` — handleClientCommand, handlePermissionsCommand (~350)
- `dialogs/` — define a `Dialog` interface (`Update(tea.KeyMsg) (Dialog, tea.Cmd)`;
  `Render(Styles, w, h) string`); the 7 dialogs (permission, question, model,
  palette, prompt editor, session picker, task picker — ~1,350 lines at
  1827-2360 and 3973-4400) are structurally identical boilerplate
- `render_chat.go` — View, renderChat, banner, status (~650)
- `render_tool.go` — tool rendering (~900). Replace the hand-rolled
  `extractJSONField`/`extractJSONNumber`/`unescapeJSON` scrapers
  (model.go:3261-3396) with `json.Unmarshal` into small structs
- `highlight.go` — chroma/ANSI helpers (~260; pure functions, add tests)
- `intent.go` — dynamic intent RAG (~115; or delete, see RAG-5)

Also fix the data race: `switchModel` mutates `m.client`/`m.config` from inside a
`tea.Cmd` goroutine (model.go:2440-2443); deliver the new client via
`ModelSwitchedMsg` instead.

### ARCH-4 (P1): Unify config (four RAG configs, three key resolvers, three model sources)
RAG config is defined four times (`internal/config.RAGConfig`,
`llamington.RAGConfig`, `rag.Config`, `acp.SessionRAGConfig`) with manual
field copying (`model.go:2423-2431`). `ResolveAPIKey` is copy-pasted
(`internal/config/config.go:224-238` vs `llamington/config.go:36-50`). Model
selection has three sources of truth across `~/.ollama-acp/config.yaml`, server
flags, and `~/.llamington/settings.json` (with legacy migration at
config.go:231-241). Memory settings exist only server-side; theme only
client-side; `AllowedBashPrefixes` lives in TUI JSON but is enforced server-side;
`.env` is loaded only by the client (`cmd/llamington/main.go:25`).
**Fix:** single `internal/config` package, one file (`~/.llamington/config.*`)
with TUI + agent sections, one `ResolveAPIKey`, one RAG struct; thin legacy shim
for `~/.ollama-acp/config.yaml`.

### ARCH-5 (P2): Slim the bridge; move per-session state into `session.Session`
`internal/bridge/bridge.go` (1,791 lines) owns provider construction twice
(332-359 and `newAssessorProvider` 604-634, with subtly different URL
heuristics), per-session `ragManagers`/`memoryManagers` maps (46, 69) that
duplicate `session.Manager`'s registry, planner wiring, prompt building, and
model listing. **Fix:** per-session managers move onto `session.Session`; a
single `agent.NewProvider(modelSpec, url, key)` factory parses the `provider:`
prefix (also fixes provider drift: retry/backoff exists only in Anthropic
`anthropic.go:640-665`, `normalizeToolParameters` only in OpenAI
`openai.go:333`, `GetModelContextSize` accessed via type assertion
`bridge.go:515` — add an optional `ContextSizer` interface). Bridge keeps only
client-capability ↔ MCP glue.

### ARCH-6 (P2): Merge bash authorization into one package
`bridge/permissions.go` (category rules + prompt cache), `internal/permcheck`
(prefix allowlist), `internal/riskcheck` (denylist + LLM assessor) compose in
bridge with overlapping deny concepts. **Fix:** one `internal/authz` package
with an explicit pipeline `denylist → allowlist → LLM assessor → ask user`
(order per SEC-4); bridge keeps only the ACP prompt plumbing.

### ARCH-7 (P2): Extract shared `internal/embedstore` under rag + memory
`internal/memory` (696 lines) and `internal/rag` (415 lines) both wrap
chromem-go + Ollama embeddings with near-identical Config/Manager/Query/Status
shapes (~300 duplicated lines). **Fix:** shared embedstore (embedding client,
collection, similarity query, persistence); rag and memory become policy layers.

### ARCH-8 (P3): Move `pkg/` under `internal/`; delete dead protocol surface
`pkg/jsonrpc` and `pkg/web` have no external consumers and aren't curated as
libraries. Delete unused ACP constants `MethodAuthenticate`, `MethodSessionLoad`,
`MethodSessionSetMode` (`internal/acp/methods.go:7,9,13`) and unused
`SessionModeState`/`SessionMode` types (`types.go:233-240`). Decide explicitly:
either support standard ACP clients (add a spec smoke test) or rename the layer
the "llamington wire protocol" and stop tracking ACP.

---

## Workstream THEME — Theming system (P1)

Root cause of "theming never quite worked": a theme is 10 hand-written copies of
~30 lipgloss styles (`internal/llamington/styles.go`, `GetTheme` at 64-89), while
four renderers — lipgloss, glamour (markdown), chroma (syntax), and raw ANSI diff
escapes — each pick colors independently. Switching themes restyles only the
lipgloss subset.

### THEME-1 (P1): Redesign — palette struct + derived StyleSet + single applyTheme
- `Theme` = pure palette (~12 fields: Bg, Fg, Muted, Accent, Accent2, Green, Red,
  Yellow, Blue, Purple, Selection, plus `IsLight bool`, `ChromaStyle string`).
  Ten theme funcs shrink from ~100 lines to ~15.
- `BuildStyles(Theme) Styles` — the one place roles map to palette slots
  (diff backgrounds = blend(Green/Red, Bg, 0.2), etc.), killing the copy-paste
  drift: identical hardcoded diff line-number colors pasted into 9 themes
  (styles.go:147-149, 362-364, 591-593, 704-706, 815-817, 927-929, 1041-1043,
  1153-1155, 1264-1266) and arbitrary unrelated diff backgrounds.
- One `applyTheme(name)` on the model that rebuilds everything stateful:
  `m.styles`, spinner style, textarea styles, glamour renderer, and invalidates
  caches. Called from both `NewModel` and `/theme` so no consumer can be missed.
- Enforce with a test that greps the package for `lipgloss.NewStyle(` /
  `lipgloss.Color("#` outside `styles.go` (currently only ~4 offending sites).

THEME-2..8 below are incremental and can be done before or as part of THEME-1.

### THEME-2 (P1): Chroma syntax style ignores the theme
`model.go:1641-1645`: every dark theme highlights with monokai; light with
github. Chroma ships styles matching nearly all ten themes (`dracula`, `nord`,
`gruvbox`, `tokyonight-night`, `catppuccin-mocha`, `onedark`, `github-dark`,
`solarized-dark`…). **Fix:** add `ChromaStyle` per theme. Also switch the
formatter from `terminal256` (model.go:1647) to `terminal16m` when truecolor is
available — tokens are currently quantized while diff backgrounds are 24-bit.

### THEME-3 (P1): Glamour markdown style is stock dark/light
`model.go:1528-1546`: assistant text (most of the screen) uses
`gstyles.DefaultStyles["dark"|"light"]` — headings/links/code fences never change
with `/theme`. The renderer is correctly rebuilt on switch and resize; only the
style config is fixed. **Fix:** generate an `ansi.StyleConfig` from the palette
(override H1-H6, Link, CodeBlock.Chroma/Theme, BlockQuote).

### THEME-4 (P1): Banner hardcoded and cached pre-rendered
`renderBanner` (model.go:2889-2915) uses 7 inline hardcoded colors and the result
is stored pre-rendered in `m.messages` (Role "banner", passed through verbatim at
model.go:2708-2709) — it never restyles on `/theme` and never rewraps on resize;
`#FFD700`/`#98FB98` are near-invisible on light terminals. **Fix:** store the
banner as a role-only marker and render inside `renderChat` from theme styles.

### THEME-5 (P1): "solarized" is a dark palette registered as light
`IsLightTheme` (styles.go:58-61) returns true for `"solarized"`, but
`solarizedTheme()` (styles.go:408-423) is Solarized *Dark* (base03 background,
base0 text) — so glamour renders light markdown, chroma uses github-light, and
the theme's own diff backgrounds are light pastels (styles.go:476-477) on a dark
palette. Incoherent on any terminal. **Fix:** re-palette as Solarized Light or
remove from `IsLightTheme` and derive dark diff colors from base02.

### THEME-6 (P2): Hardcoded one-liners + stale cache on switch
- Spinner: `model.go:259` hardcodes `#00BFFF`; set from theme and re-set on switch.
- Tool details: `model.go:3409` hardcodes `#888888`; use `m.styles.ToolDetailText`.
- Stale cache: `/theme` handler (model.go:1250-1252) doesn't set
  `m.streamStaticValid = false` (the resize path at model.go:564 does), so a
  theme switch mid-stream re-installs the old-theme transcript prefix.

### THEME-7 (P2): No terminal light/dark awareness; default theme can be unreadable
Zero uses of `lipgloss.AdaptiveColor`/`HasDarkBackground` in the package; default
theme is always dark (model.go:262-264). A light-terminal user gets unreadable
output until they discover `/theme light`. **Fix (minimal):** when no theme is
configured, choose default vs light via `lipgloss.HasDarkBackground()`.

### THEME-8 (P3): Dead fields, unthemed textarea, ANSI fidelity
- `AssistantMsg`, `InputBox`, `StatusBar` (styles.go:11,44-45) are defined in all
  10 themes and never consumed — delete (300 hand-written entries × ~10% dead).
- The textarea keeps stock bubbles styles (model.go:247-252 never sets
  `FocusedStyle`/`BlurredStyle`) — theme it and re-apply on switch.
- `hexToAnsiForeground/Background` (model.go:1616-1694) hand-emit 24-bit escapes,
  bypassing lipgloss profile degradation — diff gutters silently break on
  non-truecolor terminals. Route through lipgloss/termenv.
- Permission-dialog diffs wrap chroma-colored text in a lipgloss foreground
  (model.go:4070-4073, 4121-4123) — only the `+`/`-` prefix reliably keeps the
  diff color; either drop syntax highlighting there or re-inject foreground after
  resets like `injectBackgroundAfterResets` (model.go:1734) does for backgrounds.

---

## Workstream TOOL — Tools correctness (P0/P1)

### TOOL-1 (P0): Tool-result summarizer silently destroys results; garbage truncation marker
- `internal/agent/context.go:279-309` + `tool_summary.go`: results over
  `maxToolResult` (default 4096, agent.go:131) are replaced **in stored history**
  by a one-line summary. `detectFind` (tool_summary.go:175-179) fires on any bash
  output starting with `/` or `./` — `cat /etc/hosts`-style output becomes
  "[Summarized] 12 files", losing everything. Grep summaries give no recovery
  hint.
- `formatTokenCount` (context.go:311-316) does
  `json.Number(string(rune(tokens/1000)))` — emits control characters (12 →
  form feed) into the truncation marker. Use `strconv.Itoa`.
**Fix:** truncate rather than summarize-destructively; include actionable
guidance ("re-run with narrower pattern / files_with_matches"); cap grep output
at the source (`handleGrep`, `cmd/ollama-acp-tools/main.go:443-469`, currently
uncapped).

### TOOL-2 (P1): Line-edit off-by-ones from trailing-newline splits
`main.go:1775-1787` (insert), 1895-1915 (replace_lines): `strings.Split` on a
file ending in `\n` yields a phantom trailing `""` line — line counts overstate
by one, inserts land after phantom blanks, and content ending in `\n` (as the
schema's own example shows) inserts an extra blank line. **Fix:** normalize with
the existing `splitLinesKeep` (main.go:621-632) for files and inserted content;
re-append the trailing newline on write. Add table tests for EOF-newline cases.

### TOOL-3 (P1): `edit` fuzzy match — no ambiguity check; absent `new_string` deletes code
- `main.go:1013-1020`: fuzzy whitespace matching returns the first window and
  sets `count = 1`, bypassing the multiple-occurrence guard at 1034 — ambiguous
  matches silently edit the wrong site.
- `main.go:985`: an absent `new_string` is treated as `""` — a small model that
  forgets the param wipes the matched text with a success message. Distinguish
  key-absent (→ `paramError`) from explicitly empty.

### TOOL-4 (P1): Edit journal / undo edge cases
`main.go:1628-1634`: an existing-but-unreadable file gets the "did not exist"
sentinel, so `restore_last_edit` later **deletes** it (1687-1692). `handleUndo`
(2350-2388) doesn't clear the journal, so restore-after-undo resurrects stale
content over the git-restored version. Journal holds full prior contents per
path forever — cap size/count.

### TOOL-5 (P1): Post-edit validation shows the wrong file's context
`validate.go:43-62` runs `go vet .` on the whole package; errors from *other*
files are then contextualized from the edited file (`getErrorContext`,
validate.go:221-263) — actively misleading. Parse the filename from vet output
and only show context when it matches. Also: `go vet` per edit is slow on large
packages; `tsc --noEmit <file>` (validate.go:152) ignores tsconfig and false-
positives on path aliases.

### TOOL-6 (P1): Web tools correctness
- `web.Search` ignores `offset` (`pkg/web/web.go:251-258`) — pagination returns
  the same results renumbered (schema documents it at main.go:2733-2736). Pass
  DDG's `s=` param or drop it.
- Result URLs lose query strings: web.go:303-315 URL-decodes before truncating
  at `&`, so encoded `%26` in the target splits the URL. Strip `&rut=…` from the
  *encoded* string before `QueryUnescape`.
- `web_fetch` documents a `question` param (main.go:2654-2657) the handler
  ignores — implement or remove.

### TOOL-7 (P2): vterm / terminal lifecycle
- `internal/vterm/vterm.go:245-253`: `Kill()` signals only the direct child —
  `bash -c "npm run dev"` leaves grandchildren. Kill the process group
  (`syscall.Kill(-pid, SIGKILL)`; pty.Start already gives it a session).
- `vterm.go:256-272`: `Close()` claims a timeout but `<-vt.done` can block
  forever; `handlers.go:230-236` holds `terminalsMu` across `Close()`, freezing
  all terminal RPCs.
- `handlers.go:188-194`: wait-timeout returns a bare error with no partial
  output — return `Snapshot()` plus a "[timed out after Nms]" note (much more
  recoverable for the model).

### TOOL-8 (P2): Small correctness fixes
- Byte-slicing at truncation points can split UTF-8 runes
  (main.go:563/574/604/797; context.go:304-308) — slice on rune boundaries.
- `parseNonNegInt` (main.go:339-344) doesn't reject negatives (`before=-2`).
- `stat` uses `os.Stat` (main.go:2151) so the symlink branch (2189) is dead —
  use `os.Lstat` and print the target.
- MCP `IsError` results reach the model triple-prefixed
  (`mcp.go:172-174` + `agent.go:410`) — return text with `isError` unwrapped.
- No per-tool-call timeout in the agent loop — one hung MCP tool stalls until
  session cancel.

---

## Workstream ERGO — Tool ergonomics for small models (P1)

This is a CLI aimed at smaller models; tool-surface size and schema consistency
are first-class concerns. ~40 tools are exposed per turn (20 file/web + bash +
7 task + 6 plan + recall + ask_user_question + memory) — tool-choice entropy and
schema token cost hit 7B-class models hardest.

### ERGO-1 (P1): Shrink the tool surface
Six ways to mutate a file (`edit`, `write`, `insert`, `replace_lines`,
`str_replace_editor`, `fs_write_text_file`) and two undo tools. **Fix:** hide
`str_replace_editor` by default (see ERGO-2); merge `undo` into
`restore_last_edit` (it already falls back to git, main.go:1679-1683) as one
`undo_edit`; consider demoting the 5 `terminal_*` tools when `bash` is present
and the 3 plan step-surgery tools (`plan` already replaces whole plans).

### ERGO-2 (P1): `str_replace_editor` is a false-friend alias
`main.go:2428-2462`: the real Anthropic tool is command-dispatched
(`command: view|create|str_replace|insert`, `file_text`, `insert_line`). A model
trained on it sends `command: "view"` and gets "Missing required parameter:
old_string" — a confusing dead end. Implement the command dispatch (mapping to
read/write/edit/insert) or drop the alias.

### ERGO-3 (P1): Standardize parameter conventions
- Path param is `file_path` in some tools, `path` in others, `src`/`dst` in
  move/copy. Accept both `path` and `file_path` in **all** handlers. Note
  `extractPath` (`bridge/permissions.go:246-269`) only knows
  `file_path`/`path`, so per-file permission rules never match move/copy.
- Type strings drift (`integer` vs `number` for offset/limit/depth) — unify.
- `replace_lines` returns a JSON blob (`main.go:1930-1944`) with full
  `old_content` into model context — every other tool returns prose. Move
  old_content to a structured side channel for the TUI diff.
- `insert` rejects empty content with a misleading "Missing required parameter"
  (main.go:1748-1751).

### ERGO-4 (P2): Error-message polish
`paramError` (received/required/example) and edit-failure hints are genuinely
excellent — extend the pattern: scanner "token too long" → suggest stat/binary
check; use the existing `isBinaryFile` (main.go:2235) to short-circuit
`read`/`grep` on binaries; make grep/glob "invalid arguments" reuse `paramError`.

### ERGO-5 (P2): Plan-reminder spam
`bridge.go:480-498`: the plan reminder is appended to **every** tool result
while a plan is active (20 copies in a 20-call turn), and `planToolNames`
excludes only 3 of the 6 plan tools. Append only when the result doesn't already
contain the plan, or every N results; add the three `plan_*_step` tools to the
exclusion set.

---

## Workstream RAG — Retrieval quality for small models (P1/P2)

### RAG-1 (P1): nomic-embed-text is used without its required task prefixes
Default embedding model is `nomic-embed-text` (`internal/rag/rag.go:35`), but
chromem-go v0.7.0's Ollama embedder sends raw text (verified:
`embed_ollama.go` posts only `"prompt": text`). Nomic models are trained to
expect `search_document: ` on indexed content and `search_query: ` on queries —
omitting them measurably degrades retrieval. **Fix:** custom `EmbeddingFunc`
adding the prefixes; documents and queries need different prefixes, so the
index and query paths need separate embed functions (chromem supports a
query-time embedding override).

### RAG-2 (P1): Section headings are not embedded
`rag.go:148-158` embeds `f.Content` only; the `## Section` heading lives in
metadata and is prepended only for display (`rag.go:242`). A fragment reading
"run `make build`…" embeds without its "How to build" heading, so "how do I
build this" matches poorly. **Fix:** embed `"## " + Section + "\n" + Content`.
Same for split chunks (`loader.go:88-109`), which also lose all surrounding
context — prepend the section heading to every chunk and add modest overlap.

### RAG-3 (P1): RAG context vanishes after the first tool call
`internal/agent/agent.go:196-218`: the `<context>` block is prepended to the
last message only when it's a user message — true on loop iteration 1, false
once tool results arrive, so from iteration 2 the model never sees the RAG
context again (exactly when a small model needs its grounding). Side effect:
the user message content differs between iterations, invalidating Anthropic
prompt caching. **Fix:** persist the enriched user message for the duration of
the prompt (build it once, store it), or inject context as a stable block.

### RAG-4 (P1): Everything embeds twice per session, single-threaded, no persistence
Bridge builds a per-session in-memory chromem DB (`bridge.go:424-429`); the TUI
builds a second independent manager over the same files
(`model.go:281-305`); embedding concurrency is hardcoded to 1
(`rag.go:174-176`). The memory subsystem already persists chromem
(`.llamington/memory/chromem/`). **Fix:** persistent chromem for RAG with
content-hash invalidation (re-embed only changed fragments); TUI queries the
server's manager (moot after ARCH-2); raise embed concurrency for local Ollama.

### RAG-5 (P2): Delete or finish dynamic intent RAG
The feature is disabled in code as "too noisy" (`model.go:2539-2545`, commented
out) but its machinery ships: intent regex patterns (model.go:4399+),
`intentBuffer`/`pendingIntent` plumbing (222-225, 656-660),
`performDynamicRAGLookup` (4468+), and it is the main justification for the
TUI-side RAG manager. Delete it (recoverable from git) or move it server-side
behind the recall tool.

### RAG-6 (P2): Retrieval quality tuning for small models
- **Hybrid scoring:** vector-only retrieval on a 7B model's vague queries is
  noisy — blend a simple keyword/BM25 score with cosine similarity.
- **Adaptive cutoff:** instead of always top-3 (`MaxFragments`), drop fragments
  after a large similarity gap; fewer, better fragments beat more context for
  small models.
- **Instruct the model:** one line in the `<context>` block explaining what it
  is and that irrelevant entries may be ignored — small models otherwise parrot
  injected context.
- **Boost/threshold interaction:** re-rank sorts by boosted score
  (`rag.go:224-230`) but filters on unboosted similarity — a boosted project
  fragment can displace a higher-similarity builtin and then fail the floor.
  Decide the intended semantics and add a test. Replace the O(n²) bubble sorts
  (rag.go:224-230, 302-308) with `sort.Slice`.
- **Query embedding:** the entire user prompt is embedded as the query — long
  prompts with code blocks dilute it. Cap the query text or extract salient
  sentences.

---

## Workstream HYG — Hygiene, CI, dead code (P2/P3)

### HYG-1 (P2): CI is broken; no Go workflow
`.github/workflows/schema_check.yml` is copy-pasted boilerplate running cfn-lint
on the placeholder path `path/to/your/schema.json` on every push; there is no
build/test/lint workflow. **Fix:** delete it; add a workflow running
`go build ./…`, `go test ./…`, `golangci-lint run`, and a `gofmt -l` check.
Commit a minimal `.golangci.yml` (govet, staticcheck, errcheck, unused) so
`make lint` is deterministic. Change `make check` to not mutate via `fmt` before
testing.

### HYG-2 (P2): Delete dead code
- `cmd/ollama-acp/main.go.backup` (741 lines, verified present).
- `internal/bridge/client_mcp.go` (667 lines) + `bridge/tools.go` overlap:
  `NewClientMCPServer` has zero call sites, duplicates bash orchestration
  (client_mcp.go:216-285 vs bridge.go:994-1090), and carries a second tool-kind
  map (`getToolKind`, client_mcp.go:140-151) that can drift from `toolKinds`.
  LLAMINGTON.md:147 still documents it as live — update.
- Disabled todo tools in ollama-acp-tools (main.go:27-37, 2777-2942) and
  `textResultWithTodoReminder` (2957-2960) threaded through every handler —
  planner covers this; remove.
- Deprecated `getToolsBinaryPath` / `createSessionConfig` (bridge.go:1636-1646).
- Hand-rolled sprintf/itoa in `tool_summary.go:399-426` ("hot path" that isn't)
  — use `fmt.Sprintf`.

### HYG-3 (P2): Test the untested core
Zero tests: `internal/transport` (the RPC dispatch core), `internal/acp`,
`pkg/web`, `cmd/ollama-acp` (incl. the slash interpreter), and within
`internal/llamington` the two biggest files (`model.go`, `client.go`).
`bridge.go`/`client_mcp.go` (~2,800 lines) untested outside permissions.
Priority: transport dispatch, then the slash interpreter (after ARCH-1 makes it
testable), then pure render/highlight helpers freed by ARCH-3.

### HYG-4 (P3): Misc
- `mark3labs/mcp-go` pinned to `v0.44.0-beta.2` (go.mod) — track to stable.
- `loadGitignore` (main.go:638-648) reads only the root `.gitignore`, and glob
  filters after walking — `node_modules` is still traversed. Filter during walk.
- `SetCacheTTL` (web.go:90-92) replaces the global cache non-atomically.
- Both sides hardcode version `"0.1.1"` independently (client.go:249 and server
  main) — single source of truth via ldflags.

---

## Suggested execution order

Phase 1 — independent, high-value, safe to parallelize across agents:
1. **SEC-1, SEC-3, SEC-4** (small, surgical), **TOOL-1** (summarizer + rune bug),
   **HYG-1** (CI), **HYG-2** (dead code — do before refactors so they don't
   carry dead weight).
2. **THEME-2..6** (each is small and independent), **RAG-1/RAG-2** (embedding
   quality), **TOOL-2/TOOL-3** (edit correctness — high test coverage exists to
   extend), **ERGO-2/ERGO-3**.

Phase 2 — structural (sequence matters):
3. **ARCH-1** (extract core) → **ARCH-2** (in-process mode). ARCH-2 subsumes
   parts of SEC-1 and RAG-4 and unblocks ARCH-4.
4. **ARCH-4** (config unification), **ARCH-5/6/7** (bridge slimming, authz
   merge, embedstore) — each is a self-contained agent task after ARCH-1.
5. **ARCH-3** (model.go decomposition) and **THEME-1** (theming redesign) —
   large but mechanical; best done after Phase 1 theme fixes have established
   the target behavior. **ERGO-1** (tool-surface reduction) after SEC-3.

Phase 3 — quality:
6. **RAG-3..6**, **SEC-5..7**, **TOOL-4..8**, **ERGO-4/5**, **HYG-3/4**.

Notes for farming out to agents: every item above carries its file references;
point the agent at this file and one item ID. Items within a phase touch mostly
disjoint files, but avoid running two agents concurrently in
`internal/llamington/model.go` (THEME-*, ARCH-3, RAG-5) or
`cmd/ollama-acp-tools/main.go` (TOOL-*, ERGO-*) — sequence those or use
worktrees.
