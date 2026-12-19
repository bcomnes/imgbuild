.PHONY: all assets assets-qemu-amd64 assets-qemu-arm64 assets-vm-amd64 assets-vm-arm64 build build-embedded deps dev generate help test version vet

CHECK_FILES ?= $$(go list ./... | grep -v /vendor/)
UNAME_S := $(shell uname -s)

help: ## Show this help.
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z_-]+:.*?## / {sub("\\\\n",sprintf("\n%22c"," "), $$2);printf "\033[36m%-20s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

all: deps generate build test ## Run all steps

build: ## Build all packages
	go build ./...

build-embedded: ## Build standalone imgbuild binary with embedded VM/QEMU assets (codesigns on macOS)
	go build -tags embedassets -o imgbuild .
	@if [ "$(UNAME_S)" = "Darwin" ]; then \
		codesign --entitlements entitlements.plist --force -s - ./imgbuild; \
	fi

assets: assets-vm-arm64 assets-vm-amd64 assets-qemu-amd64 assets-qemu-arm64 ## Build all embedded Linux microVM and QEMU assets in pure Go (no Docker)

assets-vm-arm64: ## Build embedded arm64 Linux kernel + initramfs for Apple Silicon macOS
	go run ./vm/buildassets -target vm -arch arm64 -out pkg/vmassets/assets/arm64

assets-vm-amd64: ## Build embedded amd64 Linux kernel + initramfs for Intel macOS
	go run ./vm/buildassets -target vm -arch amd64 -out pkg/vmassets/assets/amd64

assets-qemu-amd64: ## Build embedded static QEMU binaries for linux/amd64 hosts
	go run ./vm/buildassets -target qemu -arch amd64 -out pkg/qemuassets/assets/linux-amd64

assets-qemu-arm64: ## Build embedded static QEMU binaries for linux/arm64 hosts
	go run ./vm/buildassets -target qemu -arch arm64 -out pkg/qemuassets/assets/linux-arm64

dev: ## Run the CLI
	go run .

deps: ## Download dependencies.
	go mod tidy

generate: ## Run code generation
	go generate ./...

test: ## Run tests
	go test -v $(CHECK_FILES)

vet: ## Run go vet
	go vet ./...

version: ## Run goversion. Usage: make version bump="patch" [files="-file=README.md"]
	@if [ -z "$(bump)" ]; then \
		echo "Error: You must provide a bump argument, e.g. bump=\"patch\"" >&2; \
		exit 1; \
	fi
	go tool github.com/bcomnes/goversion/v2 $(files) $(bump)
