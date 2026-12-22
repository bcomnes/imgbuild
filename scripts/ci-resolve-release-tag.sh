#!/usr/bin/env bash
# Resolves a release tag for release-binaries.yml and writes tag=<value> to GITHUB_OUTPUT.
#
# Optional env vars:
#   INPUT_TAG        Explicit release tag from workflow_call / workflow_dispatch.
#   GITHUB_OUTPUT    GitHub Actions step output file path.
set -euo pipefail

tag="${INPUT_TAG:-}"
if [ -z "$tag" ]; then
  tag="$(git describe --tags --abbrev=0 2>/dev/null || true)"
fi

# Trim surrounding whitespace.
tag="${tag#"${tag%%[![:space:]]*}"}"
tag="${tag%"${tag##*[![:space:]]}"}"

if [ -z "$tag" ]; then
  echo "error: unable to resolve release tag" >&2
  exit 1
fi

if [[ ! "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+([-.][0-9A-Za-z.-]+)?$ ]]; then
  echo "error: invalid release tag '$tag' (expected semantic version tag like v0.2.0)" >&2
  exit 1
fi

if ! git rev-parse --verify "refs/tags/${tag}^{commit}" >/dev/null 2>&1; then
  echo "error: git tag '$tag' does not exist" >&2
  exit 1
fi

echo "Resolved release tag: ${tag}"
if [ -n "${GITHUB_OUTPUT:-}" ]; then
  echo "tag=${tag}" >> "$GITHUB_OUTPUT"
fi
