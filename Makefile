# grafana-gateway developer tasks.
#
# Everything runs with the Go toolchain only; `make lint` additionally needs
# golangci-lint on PATH (see .golangci.yml).

GO        ?= go
BIN       ?= dist/grafana-gateway
PKG       := bfe/grafana-gateway
VERSION   ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT    ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE      ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS   := -s -w \
	-X $(PKG)/internal/buildinfo.Version=$(VERSION) \
	-X $(PKG)/internal/buildinfo.Commit=$(COMMIT) \
	-X $(PKG)/internal/buildinfo.Date=$(DATE)

.PHONY: all fmt vet lint test build run tidy docker clean version

all: fmt vet test build

fmt: ## Format all packages
	$(GO) fmt ./...

vet: ## Run go vet
	$(GO) vet ./...

lint: ## Run golangci-lint (optional, needs the binary)
	golangci-lint run

test: ## Run unit tests with the race detector
	$(GO) test -race ./...

build: ## Build a static linux binary into dist/
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/grafana-gateway

run: ## Run locally against an existing Grafana on :3000
	$(GO) run ./cmd/grafana-gateway

tidy: ## Tidy go.mod / go.sum
	$(GO) mod tidy

docker: ## Build the image on top of the official Grafana base (Dockerfile in this directory)
	docker build \
		--build-arg VERSION=$(VERSION) \
		--build-arg COMMIT=$(COMMIT) \
		--build-arg DATE=$(DATE) \
		-t grafana-gateway:$(VERSION) .

clean: ## Remove build output
	rm -rf dist

version: ## Print the injected build metadata
	@$(GO) run ./cmd/grafana-gateway -version