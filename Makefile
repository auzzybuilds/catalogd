# Catalogd developer tasks. Run `make help` for a list.
SHELL := /bin/sh
GO ?= go
VERSION ?= 0.1.0
BIN_DIR ?= bin
DB ?= catalogd.db
ADDR ?= :8080
LDFLAGS := -s -w -X github.com/auzzybuilds/catalogd/internal/catalog.Version=$(VERSION)

.PHONY: help build run seed test test-race bench loadtest vet fmt typecheck docker clean

help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-12s %s\n", $$1, $$2}'

build: ## Build the catalogd binary and load tester into bin/
	$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/catalogd ./cmd/catalogd
	$(GO) build -trimpath -ldflags "-s -w" -o $(BIN_DIR)/loadtest ./cmd/loadtest

run: build ## Seed (if needed) and start the server with the demo catalog
	@test -f $(DB) || $(BIN_DIR)/catalogd seed --db $(DB)
	$(BIN_DIR)/catalogd serve --db $(DB) --addr $(ADDR)

seed: build ## Rebuild the 540-asset demo catalog in $(DB)
	$(BIN_DIR)/catalogd seed --db $(DB) --reset

test: ## Run the unit and integration tests
	$(GO) test ./... -count=1

test-race: ## Run all tests with the race detector
	$(GO) test -race ./... -count=1

bench: ## Run store and HTTP benchmarks (seeds 1,200 assets)
	$(GO) test -run '^$$' -bench . -benchmem -benchtime=1s ./internal/store/ ./internal/api/

loadtest: build ## Run a mixed load test against a running server (needs token)
	$(BIN_DIR)/loadtest --url $${CATALOGD_URL:-http://localhost:8080} --token "$${CATALOGD_TOKEN}" --scenario mixed --concurrency 32 --duration 20s

vet: ## Run go vet
	$(GO) vet ./...

fmt: ## Format Go code
	gofmt -w .

typecheck: ## Type-check the TypeScript client
	cd clients/typescript && npm install --no-audit --no-fund && npm run typecheck

docker: ## Build the container image
	docker build -t catalogd:$(VERSION) --build-arg VERSION=$(VERSION) .

clean: ## Remove build output and local databases
	rm -rf $(BIN_DIR) dist catalogd loadtest
	rm -f $(DB) $(DB)-shm $(DB)-wal
