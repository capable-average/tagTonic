.PHONY: build run test test-race lint fmt check clean help install

BINARY_NAME=tagtonic
BUILD_DIR=build
GO=go
VERSION?=$(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS=-ldflags "-X github.com/capable-average/tagTonic/cmd.version=$(VERSION)"
GOFLAGS=
PREFIX ?= $(HOME)/go
BINDIR ?= $(PREFIX)/bin
DESTDIR ?=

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
	$(GO) build $(GOFLAGS) $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY_NAME) .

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

deps:
	$(GO) mod tidy
	$(GO) mod download

install: build
	install -d "$(DESTDIR)$(BINDIR)"
	install -m 755 "$(BUILD_DIR)/$(BINARY_NAME)" "$(DESTDIR)$(BINDIR)/$(BINARY_NAME)"