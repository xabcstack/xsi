# XSI API
#
#   make build                 Build ./xsi for this machine (local debugging)
#   make run                   Run the API locally
#   make check                 go vet (host + linux/amd64) and the tests
#   make dist                  Build the deployable linux/amd64 binary
#   make image TAG=beta        Build proxyxai/xsi:beta (linux/amd64)
#   make push  TAG=beta        Build and push proxyxai/xsi:beta
#
# Local targets use the host platform, so they work on an arm64 Mac as well
# as on linux/amd64. Deployment artifacts (dist, image, push) are always
# DEPLOY_GOOS/DEPLOY_GOARCH, whatever machine runs make.
#
# Images are built with the repository root as context, as api/Dockerfile
# requires; `make -C api image` works from anywhere.

BIN      := xsi
PREFIX   ?= /usr/local/bin

DEPLOY_GOOS   ?= linux
DEPLOY_GOARCH ?= amd64
DIST     := dist/$(BIN)-$(DEPLOY_GOOS)-$(DEPLOY_GOARCH)

IMAGE    ?= proxyxai/xsi
TAG      ?= latest
PLATFORM ?= $(DEPLOY_GOOS)/$(DEPLOY_GOARCH)
ROOT     := $(abspath $(CURDIR)/..)

.DEFAULT_GOAL := help
.PHONY: help build run dist fmt vet vet-linux test check tidy install uninstall clean image push

up:
	@echo "Updating dependencies..."
	gofmt -w .
	go get -u
	go mod tidy

help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  \033[36m%-10s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build ./xsi for this machine (local debugging)
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o $(BIN) .

run: ## Run the API locally
	go run .

dist: ## Build the deployable binary dist/xsi-linux-amd64
	CGO_ENABLED=0 GOOS=$(DEPLOY_GOOS) GOARCH=$(DEPLOY_GOARCH) go build -trimpath -ldflags "-s -w" -o $(DIST) .
	@echo "$(DIST) ($(DEPLOY_GOOS)/$(DEPLOY_GOARCH))"

fmt: ## Format the source
	gofmt -w .

vet: ## Run go vet for this machine
	go vet ./...

vet-linux: ## Run go vet for the deployment platform (covers Linux-only files)
	GOOS=$(DEPLOY_GOOS) GOARCH=$(DEPLOY_GOARCH) go vet ./...

test: ## Run all packages with isolated fixtures (requires cgo)
	go test -count=1 ./...

check: vet vet-linux test ## Run go vet (host + deployment platform) and the tests

tidy: ## Upgrade dependencies and tidy go.mod
	go get -u ./...
	go mod tidy

install: build ## Install the binary into PREFIX (default /usr/local/bin)
	install -m 0755 $(BIN) $(PREFIX)/$(BIN)

uninstall: ## Remove the installed binary
	rm -f $(PREFIX)/$(BIN)

clean: ## Remove the local binary and dist/
	rm -rf $(BIN) dist

image: ## Build the image IMAGE:TAG (default proxyxai/xsi:latest)
	docker build --platform $(PLATFORM) -f $(CURDIR)/Dockerfile -t $(IMAGE):$(TAG) $(ROOT)

push: image ## Build and push IMAGE:TAG
	docker push $(IMAGE):$(TAG)
