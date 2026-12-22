#!/usr/bin/env bash
# goversion publish -pre-publish hook (configured in .config/goversion.json).
# Runs `make all`, builds all release target archives into ARTIFACTS_DIR (default: dist),
# and generates SHA256SUMS.txt so `goversion publish` uploads them via releaseAssetsDir.
#
# Env vars provided by goversion publish:
#   GOVERSION_TAG    Canonical release tag (e.g. v0.2.1); falls back to RELEASE_TAG or version.go
# Optional env vars:
#   ARTIFACTS_DIR    Output directory (default: dist)
#   RELEASE_TARGETS  Space-separated os/arch targets
#                    (default: "linux/amd64 linux/arm64 darwin/arm64 darwin/amd64")
set -euo pipefail

release_tag="${GOVERSION_TAG:-${RELEASE_TAG:-}}"
if [ -z "$release_tag" ]; then
  version="$(sed -n 's/^[[:space:]]*Version = "\(.*\)"/\1/p' version.go | head -n 1)"
  if [ -z "$version" ]; then
    echo "error: GOVERSION_TAG/RELEASE_TAG is unset and Version could not be read from version.go" >&2
    exit 1
  fi
  release_tag="v${version}"
fi

targets="${RELEASE_TARGETS:-linux/amd64 linux/arm64 darwin/arm64 darwin/amd64}"
artifacts_dir="${ARTIFACTS_DIR:-dist}"

host_os="$(go env GOHOSTOS)"
for target in $targets; do
  target_os="${target%/*}"
  if [ "$target_os" = "darwin" ] && [ "$host_os" != "darwin" ]; then
    echo "error: building darwin release binaries requires a macOS host (current host: ${host_os})." >&2
    echo "Run 'goversion publish' from macOS, use the GitHub Actions Release workflow, or override RELEASE_TARGETS." >&2
    exit 1
  fi
done

make all

rm -rf "$artifacts_dir"
mkdir -p "$artifacts_dir"

for target in $targets; do
  target_os="${target%/*}"
  target_arch="${target#*/}"
  TARGET_OS="$target_os" \
    TARGET_ARCH="$target_arch" \
    RELEASE_TAG="$release_tag" \
    ARTIFACTS_DIR="$artifacts_dir" \
    ./scripts/build-release-binary.sh
done

ARTIFACTS_DIR="$artifacts_dir" ./scripts/generate-release-checksums.sh
