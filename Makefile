.PHONY: build test clean tidy fmt fmt-check lint check install webui

# Build the single llamington binary and the web UI frontend. The MCP tool
# server and Claude Code permission bridge are subcommands of this same binary
# (`llamington mcp-tools`, `llamington ccperm`), not separate artifacts.
build: webui
	go build -o llamington ./cmd/llamington

# Build the web UI frontend (requires npm)
webui:
	cd internal/webui/frontend && npm install --no-audit --no-fund --prefer-offline && npx vite build

# Run tests
test:
	go test ./...

# Clean build artifacts, including the legacy multi-binary outputs.
clean:
	rm -f ollama-acp ollama-acp-tools ccperm llamington

# Tidy dependencies
tidy:
	go mod tidy

# Install to GOPATH/bin
install:
	go install ./cmd/llamington

# Format code
fmt:
	go fmt ./...

# Check formatting without modifying files
fmt-check:
	@out="$$(gofmt -l .)"; \
	if [ -n "$$out" ]; then \
		echo "The following files are not gofmt-formatted:"; \
		echo "$$out"; \
		exit 1; \
	fi

# Lint code
lint:
	golangci-lint run

# All checks
check: fmt-check test lint
