## Ollama ACP

### Goal
- Integrate ollama, mcphost and a custom ACP wrapper to allow exposing ollama via Agent Client Protocol

### References

- **Ollama**: https://github.com/ollama/ollama
- **MCPHost**: https://github.com/mark3labs/mcphost

### Requirements
- Language: Golang
- Follows ACP spec: https://agentclientprotocol.com/protocol/overview
- Implement basic MCP server to support fs/readTextFile, fs/writeTextFile, terminal/*
- Allows additional MCP server config via ACP standard - this should be combined with inbuilt server config so all servers are available via MCPHost.
- stdio transport support only for ACP.
- Basic tool permissions support
- Basic session tracking (generate random uuid, log transcript of JSON messages)

### Nice to haves
- Agent Plan support

### Important
- Follow best practices for golang, process management
- Keep discrete subsystems as individual, testable components
