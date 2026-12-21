#!/usr/bin/env bash
# Runs the unprivileged Linux KVM integration suite with no host QEMU installed,
# validating both the embedded (-tags embedassets) and plain (go build, auto-cached) flows.
set -euo pipefail

for bin in qemu-system-x86_64 qemu-system-aarch64; do
	if command -v "$bin" >/dev/null 2>&1; then
		echo "error: host $bin is installed on PATH; KVM test must verify zero host QEMU dependency" >&2
		exit 1
	fi
done

if [ ! -e /dev/kvm ]; then
	echo "error: /dev/kvm is not available on this runner" >&2
	exit 1
fi

# Grant the non-root CI runner user read/write access to /dev/kvm (never run imgbuild as root).
if [ ! -r /dev/kvm ] || [ ! -w /dev/kvm ]; then
	sudo setfacl -m "u:${USER}:rw" /dev/kvm
fi

# 1. Self-contained offline build via go generate + -tags embedassets.
go generate -tags embedassets ./...
CGO_ENABLED=0 go build -tags embedassets -o ./imgbuild-embedded .
ls -lh ./imgbuild-embedded ./pkg/vmassets/assets/amd64/ ./pkg/vmassets/assets/linux-amd64/

IMGBUILD_EXPECT_NO_HOST_QEMU=1 go test -v -tags "kvmintegration embedassets" -run TestLinuxKVMIntegration ./pkg

# 2. Plain go build (no pre-build step, Option 1 auto-cache on first run).
CGO_ENABLED=0 go build -o ./imgbuild-plain .
PLAIN_CACHE="$(mktemp -d)"
trap 'rm -rf "$PLAIN_CACHE" ./imgbuild-embedded ./imgbuild-plain' EXIT
IMGBUILD_EXPECT_NO_HOST_QEMU=1 IMGBUILD_TEST_CACHE_DIR="$PLAIN_CACHE" go test -v -tags kvmintegration -run TestLinuxKVMIntegration ./pkg
