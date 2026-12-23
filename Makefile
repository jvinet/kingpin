# kingpin: build, test and lint. `make` on its own lists the targets.

SHELL := /bin/bash

BINARY      := kingpin
INSTALL_DIR ?= $(HOME)/.local/bin

# The profiles `make conformance` checks, each harness:model[:effort], and the
# flags a harness's profiles need. These are the cheapest models that have
# passed the suite. A hax model ID does not name its provider.
KINGPIN_CONFORMANCE          ?= claude:haiku pi:opencode/deepseek-v4.1-flash hax:deepseek-v4.1-flash maki:opencode/deepseek-v4.1-flash
KINGPIN_CONFORMANCE_ARGS_HAX ?= --provider=opencode-zen
export KINGPIN_CONFORMANCE KINGPIN_CONFORMANCE_ARGS_HAX

.DEFAULT_GOAL := help

.PHONY: help
help: ## List the targets
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z_\/-]+:.*?## / {printf "\033[36m%-12s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

.PHONY: build
build: ## Build dist/kingpin
	go build -o dist/$(BINARY) ./cmd/$(BINARY)

# The new binary is copied beside the installed one and renamed over it. A run
# in progress executes the installed binary, and on Linux cp onto it fails with
# "Text file busy". After the rename, the run keeps the binary it started with.
.PHONY: install
install: build ## Install kingpin in INSTALL_DIR (default ~/.local/bin)
	@mkdir -p $(INSTALL_DIR)
	cp dist/$(BINARY) $(INSTALL_DIR)/.$(BINARY).new
	mv -f $(INSTALL_DIR)/.$(BINARY).new $(INSTALL_DIR)/$(BINARY)
	@echo "installed $(INSTALL_DIR)/$(BINARY)"

.PHONY: test
test: ## Run the tests with the race detector; COUNT=n runs each n times
	go test -race $(if $(COUNT),-count=$(COUNT)) ./...

# -count=1, because a cached pass would report the harnesses as conforming
# without running them.
.PHONY: conformance
conformance: ## Run each adapter against its real harness (spends model calls)
	go test -count=1 -tags conformance -run Conformance -v -timeout 30m ./internal/harness/

.PHONY: vet
vet: ## Run go vet, on the conformance suite too
	go vet ./...
	go vet -tags conformance ./internal/harness/

.PHONY: lint
lint: ## Run golangci-lint (config in .golangci.yml)
	golangci-lint run ./...

.PHONY: fmt
fmt: ## Format the code with the formatters in .golangci.yml
	golangci-lint fmt

.PHONY: pre-commit
pre-commit: ## Run every pre-commit hook on every tracked file
	pre-commit run --all-files

.PHONY: tidy
tidy: ## Tidy go.mod and go.sum
	go mod tidy

# check changes no source file; fmt and tidy do. lint reports what fmt would change.
.PHONY: check
check: COUNT ?= 3
check: build vet lint test ## The pre-PR gate: build, vet, lint, and the race tests 3 times

.PHONY: sync
sync: ## Set .tool-versions' golang pin from go.mod's go line
	@v=$$(awk '$$1 == "go" { print $$2 }' go.mod) && \
	  { test -n "$$v" || { echo "sync: go.mod has no go line" >&2; false; }; } && \
	  awk -v v="$$v" '/^golang / { $$0 = "golang " v } { print }' .tool-versions > .tool-versions.tmp && \
	  { cmp -s .tool-versions.tmp .tool-versions || cp .tool-versions.tmp .tool-versions; } && \
	  rm .tool-versions.tmp && \
	  echo "golang $$v"

.PHONY: clean
clean: ## Remove dist/
	rm -rf dist/
