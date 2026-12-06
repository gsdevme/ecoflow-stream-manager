BINARY  := ecoflow-stream-manager
BIN_DIR := bin
PKG     := ./cmd

GOLANGCI_LINT_VERSION := v2.13.2
GOLANGCI_LINT         := $(BIN_DIR)/golangci-lint

.PHONY: build vet test test-e2e lint fmt-check

## build: compile the binary into ./bin
build:
	go build -o $(BIN_DIR)/$(BINARY) $(PKG)

## vet: run go vet across all packages
vet:
	go vet ./...

## test: run every package's tests except the e2e suite
test:
	go test $(shell go list ./... | grep -v /e2e)

## test-e2e: run the end-to-end suite
test-e2e:
	go test ./e2e/...

$(GOLANGCI_LINT):
	GOBIN=$(CURDIR)/$(BIN_DIR) go install \
	  github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

## lint: run golangci-lint (installs the pinned binary into ./bin on first use)
lint: $(GOLANGCI_LINT)
	$(GOLANGCI_LINT) run

## fmt-check: fail if any Go file is not gofmt-formatted, listing the offenders
fmt-check:
	@files="$$(gofmt -l .)"; \
	if [ -n "$$files" ]; then echo "gofmt needed:"; echo "$$files"; exit 1; fi
