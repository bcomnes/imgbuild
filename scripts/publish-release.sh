#!/usr/bin/env bash
# Local release publisher matching .github/workflows/release.yml:
# validates the local goversion release commit/tag, builds all release target
# archives with the same scripts used in CI, runs `goversion publish`, and
# uploads the archives + SHA256SUMS.txt to the GitHub Release.
#
# Usage:
#   ./scripts/publish-release.sh [goversion publish flags...]
#   make publish [args="-dry"]
#
# Optional env vars:
#   RELEASE_TARGETS  Space-separated os/arch targets
#                    (default: "linux/amd64 linux/arm64 darwin/arm64 darwin/amd64")
set -euo pipefail

targets="${RELEASE_TARGETS:-linux/amd64 linux/arm64 darwin/arm64 darwin/amd64}"

is_dry=0
no_release=0
has_major_branch=0
for arg in "$@"; do
  case "$arg" in
    -dry|--dry|-dry=true|--dry=true)
      is_dry=1
      ;;
    -no-release|--no-release|-no-release=true|--no-release=true)
      no_release=1
      ;;
    -major-branch|--major-branch|-major-branch=*|--major-branch=*)
      has_major_branch=1
      ;;
  esac
done

publish_args=()
if [ "$has_major_branch" -eq 0 ]; then
  publish_args+=(-major-branch)
fi
if [ "$#" -gt 0 ]; then
  publish_args+=("$@")
fi

version="$(sed -n 's/^[[:space:]]*Version = "\(.*\)"/\1/p' version.go | head -n 1)"
if [ -z "$version" ]; then
  echo "error: failed to read Version from version.go" >&2
  exit 1
fi
release_tag="v${version}"

if [ "$is_dry" -eq 1 ]; then
  go tool github.com/bcomnes/goversion/v2 publish "${publish_args[@]}"
  if [ "$no_release" -eq 0 ]; then
    echo "Dry run: would build and upload release binaries for ${release_tag} (${targets})"
  fi
  exit 0
fi

if [ "$no_release" -eq 0 ]; then
  host_os="$(go env GOHOSTOS)"
  for target in $targets; do
    target_os="${target%/*}"
    if [ "$target_os" = "darwin" ] && [ "$host_os" != "darwin" ]; then
      echo "error: building darwin release binaries requires a macOS host (current host: ${host_os})." >&2
      echo "Run 'make publish' from macOS, use the GitHub Actions Release workflow, or override RELEASE_TARGETS." >&2
      exit 1
    fi
  done

  if ! command -v gh >/dev/null 2>&1; then
    echo "error: gh CLI is required to publish GitHub Release binaries" >&2
    exit 1
  fi
  if [ -z "${GH_TOKEN:-}" ] && ! gh auth status >/dev/null 2>&1; then
    echo "error: gh is not authenticated (run 'gh auth login' or set GH_TOKEN)" >&2
    exit 1
  fi
fi

# Match release.yml pre-publish validation before building or pushing anything.
make all

# Preflight goversion publish state (clean worktree, tag at HEAD, remote checks)
# before spending time building all embedded target archives.
go tool github.com/bcomnes/goversion/v2 publish "${publish_args[@]}" -dry

if [ "$no_release" -eq 1 ]; then
  go tool github.com/bcomnes/goversion/v2 publish "${publish_args[@]}"
  exit 0
fi

# Build all targets into an out-of-tree temp directory BEFORE pushing so any
# build failure aborts cleanly without leaving a partial remote release.
tmpdir="$(mktemp -d)"
trap 'rm -rf "$tmpdir"' EXIT

for target in $targets; do
  target_os="${target%/*}"
  target_arch="${target#*/}"
  TARGET_OS="$target_os" \
    TARGET_ARCH="$target_arch" \
    RELEASE_TAG="$release_tag" \
    ARTIFACTS_DIR="$tmpdir" \
    ./scripts/build-release-binary.sh
done

# Publish branch, tag, GitHub Release, Go proxy entry, and moving major branch.
go tool github.com/bcomnes/goversion/v2 publish "${publish_args[@]}"

# Generate SHA256SUMS.txt and upload all built archives to the GitHub Release.
RELEASE_TAG="$release_tag" \
  ARTIFACTS_DIR="$tmpdir" \
  ./scripts/publish-release-binaries.sh
