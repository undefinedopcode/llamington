.PHONY: build test clean tidy

# Build all binaries
build:
	go build -o ollama-acp ./cmd/ollama-acp
	go build -o ollama-acp-tools ./cmd/ollama-acp-tools

# Run tests
test:
	go test ./...

# Clean build artifacts
clean:
	rm -f ollama-acp ollama-acp-tools

# Tidy dependencies
tidy:
	go mod tidy

# Install to GOPATH/bin
install:
	go install ./cmd/ollama-acp
	go install ./cmd/ollama-acp-tools

# Format code
fmt:
	go fmt ./...

# Lint code
lint:
	golangci-lint run

# All checks
check: fmt test lint
