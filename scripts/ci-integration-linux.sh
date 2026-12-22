#!/usr/bin/env bash
# Runs the privileged Linux integration test and verifies embedded Linux asset generation and build.
set -euo pipefail

sudo apt-get update
sudo apt-get install -y --no-install-recommends parted e2fsprogs gdisk

sudo -E env "PATH=$PATH" go test -v -tags integration -run TestLinuxIntegration ./pkg

go generate -tags embedassets ./...
CGO_ENABLED=0 go build -tags embedassets -o imgbuild .
./imgbuild version
