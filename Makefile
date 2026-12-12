.PHONY: build run test test-race lint fmt check clean help install

BINARY_NAME=tagTonic
BUILD_DIR=build
GO=go
GOFLAGS=

help:
	@echo "Available targets:"
	@echo "  make build      - Build the project"
	@echo "  make run        - Build and run the TUI"
	@echo "  make test       - Run tests"
	@echo "  make test-race  - Run tests with race detector"
	@echo "  make lint       - Run go vet"
	@echo "  make fmt        - Format Go source files"
	@echo "  make check      - Run fmt, vet, and race-enabled tests"
	@echo "  make clean      - Remove build artifacts"
	@echo "  make install    - Tidy and download dependencies"

build:
	mkdir -p $(BUILD_DIR)
	$(GO) build $(GOFLAGS) -o $(BUILD_DIR)/$(BINARY_NAME) .

run: build
	./$(BUILD_DIR)/$(BINARY_NAME) tui

test:
	$(GO) test ./...

test-race:
	$(GO) test -race -v ./...

lint:
	$(GO) vet ./...

fmt:
	$(GO) fmt ./...

check: fmt lint test-race

clean:
	$(GO) clean
	rm -rf ./$(BUILD_DIR)

install:
	$(GO) mod tidy
	$(GO) mod download
