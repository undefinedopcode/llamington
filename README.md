# Llamington Ollama Frontend

## Overview

This project provides a TUI (Terminal User Interface) frontend called **Llamington** for interacting with the Ollama ACP system. Llamington is designed to provide a user-friendly interface for managing and interacting with AI models and configurations.

## Features

- **Interactive TUI**: A terminal-based interface for easy navigation and interaction.
- **Configuration Management**: Manage server and TUI configurations separately.
- **API Key Management**: Securely store and manage API keys for various AI services.
- **RAG System**: Retrieve and manage knowledge fragments for AI interactions.

## Configuration Files

### Server Configuration
- **Location**: `~/.ollama-acp/config.yaml`
- **Purpose**: Configuration for the Ollama ACP server.
- **Code Reference**: `internal/config/config.go`

### Server Environment
- **Location**: `~/.ollama-acp/.env`
- **Purpose**: Store API keys for services like ANTHROPIC, MISTRAL, and OPENAI.

### TUI Configuration
- **Location**: `~/.llamington/settings.json`
- **Purpose**: Configuration for the Llamington TUI.
- **Code Reference**: `internal/llamington/config.go`

### TUI Environment
- **Location**: `~/.llamington/.env`
- **Purpose**: Store API keys for the TUI.

### RAG Knowledge
- **Location**: `LLAMINGTON.md` in the project root or `~/.llamington/knowledge/default.md`
- **Purpose**: Store knowledge fragments for the RAG system.

### Bash Auto-Approval (`AllowedBashPrefixes`)
- **Purpose**: A list of command-prefix stems whose bash commands are
  auto-approved without prompting (see `internal/permcheck`).
- **Matching**: A prefix matches only at a token boundary, and any command
  containing a shell metacharacter (`; | & < > ` `` ` `` `( )`) is never
  auto-approved. A riskcheck denylist (`rm -rf`, `dd if=`, `mkfs`,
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
- **Similarity Threshold**: Minimum similarity threshold is 0.4.

### RAG Commands
- `/rag`: Display RAG system information.
- `/rag reload`: Reload RAG fragments.
- `/rag search`: Search RAG fragments for debugging.

## Building the Project

To build the project, use `make`. This will generate three binaries:

1. **ollama-acp**: The main server binary.
2. **ollama-acp-tools**: Additional tools for managing the system.
3. **llamington**: The TUI frontend binary.

### Build Command

```bash
make
```

## Usage

### Starting the TUI

To start the Llamington TUI, run the following command:

```bash
./llamington
```

### Configuration

Ensure that the configuration files are set up correctly before starting the TUI. Refer to the configuration file locations mentioned above.

### Managing API Keys

API keys for various services can be managed in the `.env` files located in the respective directories:

- Server API keys: `~/.ollama-acp/.env`
- TUI API keys: `~/.llamington/.env`

## Development

### Project Structure

- `internal/config/`: Server configuration management.
- `internal/llamington/`: TUI frontend code.
- `LLAMINGTON.md`: RAG knowledge fragments.

### Adding Knowledge Fragments

To add knowledge fragments for the RAG system, edit the `LLAMINGTON.md` file in the project root or the `default.md` file in the `~/.llamington/knowledge/` directory. Use `##` headers to delimit fragments.

### Debugging RAG

Use the following commands within the TUI to debug the RAG system:

- `/rag`: Display RAG system information.
- `/rag reload`: Reload RAG fragments.
- `/rag search <query>`: Search RAG fragments.

## License

This project is licensed under the MIT License. See the LICENSE file for details.

## Support

For support, please open an issue on the project's GitHub repository or contact the maintainers directly.
