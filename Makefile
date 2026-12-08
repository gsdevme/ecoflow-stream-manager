BINARY  := ecoflow-stream-manager
BIN_DIR := bin
PKG     := ./cmd
MODULE  := github.com/gsdevme/ecoflow-stream-manager

# VERSION is stamped into internal/buildinfo.Version at link time and shown by
# --version, the start-up log and the status page. Releases pass the tag
# (make build VERSION=v0.2.0); a plain build reports dev, and so does an empty
# VERSION= (internal/buildinfo falls back to dev).
#
# Only the make command line may set it. make otherwise imports environment
# variables as make variables, and VERSION is a common name for unrelated
# things (some shells and distributions export one, such as an OS release
# string), which would stamp the wrong value or, with a space in it, break the
# link. Any other origin (environment, default) is overridden with dev.
ifneq ($(origin VERSION),command line)
VERSION := dev
endif
# The -X value is single-quoted inside the double-quoted -ldflags so a value
# with a space stays one linker argument instead of splitting the flag.
LDFLAGS := -X '$(MODULE)/internal/buildinfo.Version=$(VERSION)'

GOLANGCI_LINT_VERSION := v2.13.2
GOLANGCI_LINT         := $(BIN_DIR)/golangci-lint

.PHONY: build vet test test-e2e lint fmt-check image

## build: compile the binary into ./bin, stamped with VERSION (default dev)
build:
	go build -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(BINARY) $(PKG)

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

## image: build the container image for this machine's platform, tagged
## ecoflow-stream-manager:$(VERSION); it never pushes (releases publish from CI)
image:
	docker build --build-arg VERSION=$(VERSION) -t $(BINARY):$(VERSION) .
