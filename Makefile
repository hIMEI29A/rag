# Developer tasks for the rag CLI.
# Run `make` (or `make check`) before pushing: fmt-check, build, vet, lint, test.
# Requires: go, golangci-lint (https://golangci-lint.run).

GO    ?= go
PKGS  ?= ./...
COVER ?= coverage.out

.DEFAULT_GOAL := check
.PHONY: help fmt fmt-check build vet lint test cover check clean

help: ## Show this help
	@grep -hE '^[a-z-]+:.*?## ' $(MAKEFILE_LIST) | awk -F':.*?## ' '{printf "  %-11s %s\n", $$1, $$2}'

fmt: ## Format all Go files
	$(GO) fmt $(PKGS)

fmt-check: ## Fail if any file is not gofmt-clean
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

build: ## Compile every package
	$(GO) build $(PKGS)

vet: ## Run go vet
	$(GO) vet $(PKGS)

lint: ## Run golangci-lint
	golangci-lint run $(PKGS)

test: ## Run tests with the race detector and coverage
	$(GO) test -race -cover $(PKGS)

cover: ## Race tests, write coverprofile, print total coverage
	$(GO) test -race -coverprofile=$(COVER) $(PKGS)
	$(GO) tool cover -func=$(COVER) | tail -1

check: fmt-check build vet lint test ## Run all checks
	@echo "all checks passed"

clean: ## Remove the coverprofile and clean the test cache
	$(GO) clean -testcache
	rm -f $(COVER)
