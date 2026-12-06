.DEFAULT_GOAL := help
BIN := imgaudit

.PHONY: help bootstrap build test lint fmt tidy snapshot hooks clean

help: ## Show this help
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "}; {printf "  %-10s %s\n", $$1, $$2}'

bootstrap: ## First-time setup: resolve dependencies and install git hooks
	go mod tidy
	$(MAKE) hooks

build: ## Build ./imgaudit
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o $(BIN) ./cmd/imgaudit

test: ## Run tests with the race detector
	go test -race ./...

lint: ## Run golangci-lint
	golangci-lint run

fmt: ## Format the code (gofumpt + goimports)
	golangci-lint fmt

tidy: ## Tidy go.mod / go.sum
	go mod tidy

snapshot: ## Build all release artifacts locally (no publishing)
	goreleaser release --snapshot --clean --skip=publish

hooks: ## Install git hooks (requires lefthook)
	lefthook install

clean: ## Remove build output
	rm -rf $(BIN) dist coverage.out
