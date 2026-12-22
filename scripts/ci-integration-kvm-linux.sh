#!/usr/bin/env bash
# Runs the unprivileged Linux KVM integration suite with no host QEMU installed,
# validating the embedded (-tags embedassets) binary, plain go test auto-cache,
# and standalone plain CLI execution outside the repo (exercising static os.Executable reuse).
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

# Add the non-root CI runner user to the kvm group and re-exec under sg kvm so /dev/kvm
# permissions persist across udev events after each VM closes /dev/kvm.
if [ "${IMGBUILD_IN_KVM_GROUP:-}" != "1" ] && { [ ! -r /dev/kvm ] || [ ! -w /dev/kvm ]; }; then
	sudo usermod -aG kvm "$USER"
	self_cmd="$(printf '%q' "$0")"
	exec env IMGBUILD_IN_KVM_GROUP=1 sg kvm -c "$self_cmd"
fi

PLAIN_CACHE=""
trap 'rm -rf "${PLAIN_CACHE}" ./imgbuild-embedded ./imgbuild-plain' EXIT

# 1. Self-contained offline build via go generate + -tags embedassets.
go generate -tags embedassets ./...
CGO_ENABLED=0 go build -tags embedassets -o ./imgbuild-embedded .
ls -lh ./imgbuild-embedded ./pkg/vmassets/assets/amd64/ ./pkg/qemuassets/assets/linux-amd64/

IMGBUILD_EXPECT_NO_HOST_QEMU=1 go test -v -tags "kvmintegration embedassets" -run TestLinuxKVMIntegration ./pkg

# 2. Plain go build (no pre-build step, Option 1 auto-cache on first run) + standalone CLI smoke test.
CGO_ENABLED=0 go build -o ./imgbuild-plain .
PLAIN_CACHE="$(mktemp -d)"

IMGBUILD_EXPECT_NO_HOST_QEMU=1 IMGBUILD_TEST_CACHE_DIR="$PLAIN_CACHE" IMGBUILD_PLAIN_BIN="$PWD/imgbuild-plain" \
	go test -v -tags kvmintegration -run 'TestLinuxKVM(Integration|PlainCLISmoke)' ./pkg
