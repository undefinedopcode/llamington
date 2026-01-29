.PHONY: build test clean tidy

# Build the binary
build:
	go build -o ollama-acp ./cmd/ollama-acp

# Run tests
test:
	go test ./...

# Clean build artifacts
clean:
	rm -f ollama-acp

# Tidy dependencies
tidy:
	go mod tidy

# Install to GOPATH/bin
install:
	go install ./cmd/ollama-acp

# Format code
fmt:
	go fmt ./...

# Lint code
lint:
	golangci-lint run

# All checks
check: fmt test lint
