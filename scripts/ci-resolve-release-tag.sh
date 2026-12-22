#!/usr/bin/env bash
# Resolves a release tag for CI workflows and writes tag=<value> to GITHUB_OUTPUT.
#
# Optional env vars:
#   FROM_VERSION_GO=1  Read Version from version.go and emit v<Version> (used after go-bump).
#   INPUT_TAG          Explicit release tag from workflow_call / workflow_dispatch.
#   GITHUB_REF_TYPE    GitHub ref type ("tag" on tag push events).
#   GITHUB_REF_NAME    GitHub ref name (tag name on tag push events).
#   GITHUB_OUTPUT      GitHub Actions step output file path.
set -euo pipefail

tag=""

if [ "${FROM_VERSION_GO:-0}" = "1" ]; then
  version="$(sed -n 's/^[[:space:]]*Version = "\(.*\)"/\1/p' version.go | head -n 1)"
  if [ -z "$version" ]; then
    echo "error: failed to read Version from version.go" >&2
    exit 1
  fi
  tag="v${version}"
else
  if [ -n "${INPUT_TAG:-}" ]; then
    tag="${INPUT_TAG}"
  elif [ "${GITHUB_REF_TYPE:-}" = "tag" ] && [ -n "${GITHUB_REF_NAME:-}" ]; then
    tag="${GITHUB_REF_NAME}"
  else
    tag="$(git describe --tags --abbrev=0 2>/dev/null || true)"
  fi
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

if [ "${FROM_VERSION_GO:-0}" != "1" ]; then
  if ! git rev-parse --verify "refs/tags/${tag}^{commit}" >/dev/null 2>&1; then
    echo "error: git tag '$tag' does not exist" >&2
    exit 1
  fi
fi

echo "Resolved release tag: ${tag}"
if [ -n "${GITHUB_OUTPUT:-}" ]; then
  echo "tag=${tag}" >> "$GITHUB_OUTPUT"
fi
