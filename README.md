<p align="center">
  <img src="internal/llamington/assets/mascot.png" alt="Llamington mascot" width="200">
</p>

# Llamington

**A coding agent that uses the models you already have.**

Llamington is a single-binary coding agent for Ollama, Claude Code, and
OpenAI-compatible or cloud model providers. It combines an interactive terminal
UI, a browser UI, one-shot automation, and an MCP server around one in-process
engine. It can read and edit your project, run commands with permission checks,
search the web, remember context between sessions, and delegate work to
subagents.

- **No model lock-in**: local Ollama models, Claude Code, Anthropic, OpenAI,
  Mistral, xAI, Groq, and OpenAI-compatible servers.
- **One binary**: the engine, terminal UI, web UI, MCP server, tool server, and
  Claude Code permission bridge all ship in `llamington`.
- **Your project stays yours**: file edits are reviewable and reversible, shell
  commands are permission-gated, and sessions are stored as local transcripts.
- **Works in your terminal**: first-class Rex integration, real-pixel Kitty
  graphics where supported, and a browser UI when you want one.

## Install with Homebrew

On macOS or Linux with [Homebrew](https://brew.sh):

```bash
brew tap undefinedopcode/llamington
brew trust --formula undefinedopcode/llamington/llamington
brew install llamington
```

Or install directly after tapping and trusting:

```bash
brew install undefinedopcode/llamington/llamington
```

The tap builds from source; Homebrew installs the Go and Node build dependencies
automatically. The trust step is required by recent Homebrew versions for
third-party taps; it is a one-time local decision. If you prefer to trust every
formula in the tap rather than only Llamington, use
`brew trust undefinedopcode/llamington` instead.

## Quick start

### Prerequisites

- Go **1.25.6+**
- Node.js and npm (to build the embedded web UI)
- A model provider, such as a running [Ollama](https://ollama.com) daemon or a
  provider API key
- Optional: Chrome/Chromium for the `browser_*` tools

### Build and run

```bash
git clone https://github.com/undefinedopcode/llamington.git
cd llamington
make
./llamington
```

`make` builds the web frontend and the single `llamington` binary. To install it
on your `PATH`:

```bash
make install
llamington
```

On first run, Llamington checks for available providers and models and offers to
save a suggested model list. Accept it to get started, or skip it and run
`llamington -detect` later.

## Models and settings

### Automatic model detection

Llamington can find models for you instead of requiring a hand-written config.
It probes local and configured providers, filters out unusable entries, proposes
a deduplicated model list, and records context-window information when the
provider exposes it.

You can run detection at any time:

```bash
./llamington -detect       # report and ask before saving
./llamington -detect -y    # save without asking
```

From inside the TUI:

```text
/detect          show detected providers and proposed models
/detect save     merge new models into the config and save it
```

Detection is also offered by the first-run wizard. Existing entries are not
overwritten, so you can tune a model and safely run detection again.

### Settings browser and model picker

- **F2** or **Ctrl+G** opens the settings browser. It edits the same unified
  config used by the engine and can show global versus project-scoped values.
- **Ctrl+O** opens the model picker. You can also use `/models` to list models
  and `/model <name>` to switch.
- **F1** opens the keyboard/help dialog.

The canonical user config is `~/.llamington/config.json`. A project can override
selected settings in `.llamington/config.json`. Legacy
`~/.llamington/settings.json` and `~/.ollama-acp/config.yaml` files are migrated
on load.

API keys can be placed in `~/.llamington/.env` (legacy `~/.ollama-acp/.env` is
also read):

```bash
OLLAMA_API_KEY=...
OPENAI_API_KEY=...
ANTHROPIC_API_KEY=...
MISTRAL_API_KEY=...
XAI_API_KEY=...
GROQ_API_KEY=...
```

### Migrating from the old data directory

Older versions stored transcripts in `~/.ollama-acp/transcripts`. To move them
to the new `~/.llamington/transcripts` location, preview the migration first and
then run it:

```bash
./llamington -migrate-dry-run
./llamington -migrate
```

Migration never deletes legacy config or `.env` files and never overwrites an
existing destination. It moves the transcript directory when possible (no copy
on the same filesystem), merges into an existing destination without
overwriting, updates `transcriptDir` in the canonical config, and merges missing
keys from the legacy `.env`. A merge leaves the source transcripts in place for
rollback. Custom `transcriptDir` values are not changed.

Claude Code models are also supported. A model spec such as `claude:` uses the
Claude Code CLI and its own authentication; `claudeCode` settings control
streaming, tool exposure, and permission routing.

## Tools

The agent's tools are grouped by capability. Which ones are visible depends on
your config and the session's allowlist.

### Files and code

- `glob`, `grep`, `read`, `read_files`, `tree`, `stat`, and `symbols` for
  discovery and navigation.
- `edit`, `write`, `insert`, `replace_lines`, `move`, `copy`, `delete`, `diff`,
  and `undo_edit` for changes.
- Syntax validation after edits for Go, Python, JavaScript, TypeScript, JSON,
  and YAML. Validation errors are returned to the model with file/line context.
- A journal-backed `undo_edit` reverts the agent's latest change; it falls back
  to `git checkout` only when no journal snapshot exists.

### Shell and background work

- `bash` runs commands through a permission-checked terminal. Reads are
  auto-approved; writes and shell commands ask unless you have allowed them.
- `task_start`, `task_logs`, `task_read`, `task_input`, `task_stop`, and
  `task_release` manage long-running processes such as dev servers and watchers.
- Background tasks can be inspected while the agent continues working.

### Web and knowledge

- `web_fetch` and `web_search` retrieve external information.
- `recall` searches the project's RAG knowledge base, built from
  `LLAMINGTON.md` and `~/.llamington/knowledge/`.
- `memory_remember`, `memory_recall`, `memory_update`, `memory_forget`, and
  `memory_list` maintain durable cross-session knowledge.

### Planning, delegation, and automation

- Plan tools track multi-step work; `ask_user_question` lets the agent request a
  structured choice from you.
- `subagent` and `subagent_result` delegate focused work to isolated child
  sessions, with configurable nesting depth (`maxSubagentDepth`, default 3;
  `0` disables).
- `artifact_*` tools publish self-contained HTML reports and documents, served
  by the web UI.
- `cron_*` tools schedule prompts, and `workflow_*` tools run resumable,
  multi-step agent workflows.
- `skill_load` / `skill_unload` and `/skills` expose reusable skills to the
  agent. See [Agent skills](#agent-skills) below.

### Agent skills

Llamington supports the Agent Skills format used by Claude Code and Codex: a
skill is a directory containing a `SKILL.md` with YAML front matter (`name` and
`description`) and an instruction body. Supporting files can live alongside it.

Skills are discovered from these locations:

| Scope | Directories, in precedence order |
|---|---|
| Project | `.llamington/skills`, `.agents/skills`, `.claude/skills` |
| User | `~/.llamington/skills`, `~/.agents/skills`, `~/.claude/skills` |

Project directories are searched before user directories, and within each scope
the order above applies. The first skill with a given name wins. Paths are
relative to the session's working directory, so a project can ship its own
skills in `.llamington/skills` or reuse skills installed for Claude Code
(`~/.claude/skills`) or Codex (`~/.agents/skills`).

Skills are disclosed progressively: the model sees a catalogue of names and
descriptions, gets a hint when one looks relevant to the request, and loads the
full instructions only when it chooses. Once loaded, the skill stays in the
system prompt for the session.

```text
/skills                 list available and loaded skills
/skills load <name>     load a skill's instructions
/skills unload <name>   unload a skill
/skills reload          re-read skill directories
/<skill> [request]      load a skill and run a request with it
```

The `skill_load` and `skill_unload` tools give the agent the same control.

### Browser and vision

- `browser_*` tools drive a dedicated Chrome instance for testing and debugging
  web apps: tabs, clicks, typing, screenshots, console, network, and profiles.
  Chrome is launched lazily only when a browser tool is first used.
- `describe_image` lets a non-vision model inspect a PNG/JPEG/GIF/WebP through
  the configured vision-proxy caption model.
- Pasted or dropped images are attached to the conversation; on a vision-capable
  model they go directly to the model, otherwise the vision proxy captions them.

### External MCP servers

`mcpServers` in the config connects additional Model Context Protocol servers.
Their tools are namespaced and can be restricted with `allowedTools` or hidden
with `hiddenTools`. The same mechanism lets a Claude Code model use your
configured MCP servers.

## Permissions and safety

Llamington is designed to ask before doing something consequential:

- Reads and searches are normally automatic.
- File writes and shell commands require approval unless you have allowed them.
- A denylist runs before any allowlist, so dangerous commands such as
  `rm -rf`, `mkfs`, `dd if=`, and force-pushes are not silently approved.
- `autoMode` can use a separate model to assess shell commands and approve
  low-risk ones automatically.
- `allowedBashPrefixes` auto-approves command stems. Use full stems such as
  `git status` or `npm ci`, not bare binaries: allowing `git`, `find`, `tar`,
  `xargs`, or `npm` can allow arbitrary code execution through their arguments.

One-shot mode (`-p`) has no interactive prompt, so it grants each permission
request once. Use it only in environments where that is acceptable.

## Sessions and continuity

- Sessions are recorded as JSONL transcripts under `transcriptDir` (default
  `~/.llamington/transcripts`).
- `-continue` resumes the most recent main session for the current project.
- `-resume <session-id-or-path>` resumes a specific session.
- `/resume` opens the session picker from inside the TUI.
- Subagent transcripts live separately, so they do not get picked up as main
  sessions.
- `remote` can mirror a session to the Llamington phone web app for reading
  and responding away from the keyboard.

## Rex and terminal integration

Llamington is built to be a good terminal citizen, with extra integration for
[Rex](https://www.superlogical.com/rex) and other modern terminals.

### OSC 7501 program status

The TUI reports its state with **OSC 7501**: working, blocked waiting for
permission/input, or idle/finished. Rex uses this for tab and session status, so
you can see which agent needs attention without switching to it. Because Rex
can notify you from those reports, Llamington suppresses its own duplicate
desktop notification in that environment.

The sequence is generic; terminals that do not understand it ignore it.

### OSC 7577 session resume

When Rex provides a resume token, Llamington reports how to restart the current
session with **OSC 7577**. Once the conversation has a session id, the resume
command includes `llamington --resume <id>`. After a terminal or server restart,
Rex can relaunch the right project and conversation instead of dropping you
into a fresh session.

The token is removed from the environment of commands the agent runs, so a
child process cannot register commands to be executed later with your rights.

### Kitty graphics

At startup Llamington probes the terminal for Kitty graphics and Unicode
placeholder support. Any terminal that answers the probe can show real-pixel
images, not just a hard-coded list of terminal names:

- the PNG mascot banner in Kitty-capable terminals;
- inline image previews for pasted/loaded images;
- screenshots returned by `browser_screenshot`.

`LLAMINGTON_IMAGES=kitty` or `blocks` overrides automatic detection for image
previews; `LLAMINGTON_BANNER=kitty` or `ascii` controls the banner. In tmux, the
probe uses passthrough when enabled; `LLAMINGTON_IMAGES=kitty` is available as a
manual override.

### Clipboard, images, and artifacts in Rex

- OSC 52 is used for copying when the terminal is remote or has no usable system
  clipboard.
- Images pasted in Rex, or dropped onto the terminal, are attached to the
  conversation rather than inserted as file-path text.
- Artifacts can be opened in the Rex app with `rex open`.

## Other ways to run Llamington

### Web UI

```bash
./llamington -webui
./llamington -webui -webui-addr 127.0.0.1:8080
```

The web UI serves the embedded frontend on localhost by default. It supports
the same engine, tool permissions, sessions, artifacts, and workflows.

### One-shot

```bash
./llamington -p "Summarize this project"
./llamington -p "Fix the failing test" -max-turns 20
./llamington -p "List the Go files" -allowed-tools "read,glob"
```

Assistant text streams to stdout. This mode is convenient for scripts and CI
tasks, with the permission caveat described above.

### MCP server

```bash
./llamington -mcp
```

This exposes Llamington sessions as a stdio MCP server for another agent or
host.

### Internal helper roles

The single binary also contains the helpers the engine spawns when needed:

```bash
./llamington mcp-tools   # MCP tool server for the file/search/web tools
./llamington ccperm      # Claude Code permission-prompt bridge
```

They are normally started automatically. Running them manually is useful for
debugging or for exposing the standalone tool server to another MCP host.

## Configuration reference

Common top-level settings in `~/.llamington/config.json`:

| Setting | Purpose |
|---|---|
| `models` | Selectable model list, populated by `-detect` or edited by hand |
| `defaultModel` | Model used for new sessions |
| `transcriptDir` | Session transcript location |
| `maxSubagentDepth` | Maximum nested subagent depth |
| `allowedBashPrefixes` | Command stems auto-approved for `bash` |
| `mcpServers` | External MCP servers to connect |
| `hiddenTools` | Tool names to hide from the model |
| `rag` | Project knowledge retrieval and embedding settings |
| `memory` | Persistent memory store and embedding settings |
| `visionProxy` | Captioning model for images on non-vision models |
| `browser` | Chrome path, headed mode, viewport, and enablement |
| `notifications` | Turn-end, question, and permission notifications |
| `autoMode` | LLM risk-assessed shell approval |
| `remote` | Llamington Remote pairing and listener settings |
| `claudeCode` | Claude Code CLI streaming and tool exposure |

Project overrides live in `.llamington/config.json` in the working directory.

## Build and development

The Makefile builds the web UI first, then the single binary:

```bash
make            # web UI + llamington
make webui      # frontend only
make test       # go test ./...
make fmt-check  # gofmt check
make lint       # golangci-lint
make install    # install llamington to GOPATH/bin
make clean      # remove build artifacts
```

For a fast local rebuild after the frontend has been built:

```bash
go build -o llamington ./cmd/llamington
```

The engine runs in-process. The two MCP helper roles are re-executed from the
same binary, so there is no separate ACP server or set of companion binaries to
install.

## Troubleshooting

- **No models appear**: run `llamington -detect`, or `/detect save` in the TUI.
- **Images are blank or blocky**: force `LLAMINGTON_IMAGES=kitty` on a
  Kitty-compatible terminal, or `LLAMINGTON_IMAGES=blocks` to use text previews.
  In tmux, enable `allow-passthrough` for graphics queries.
- **The banner is text**: `LLAMINGTON_BANNER=ascii` was set, or the terminal did
  not report Kitty graphics support. Use `LLAMINGTON_BANNER=kitty` to force it.
- **Debug logging**: set `LLAMINGTON_DEBUG_LOG=/tmp/llamington.log` before
  starting the TUI.
- **Provider connection errors**: verify the provider URL and API key, and that
  the daemon (for example Ollama) is running.

## Support

Open an issue on the [GitHub repository](https://github.com/undefinedopcode/llamington)
for bugs, questions, or feature requests.