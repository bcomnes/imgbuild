#!/usr/bin/env bash
# Reads the semantic version from version.go and emits tag=v<version> to GITHUB_OUTPUT (or stdout).
set -euo pipefail

ver="$(sed -n 's/.*Version = "\([^"]*\)".*/\1/p' version.go)"
if [ -z "$ver" ]; then
  echo "error: could not parse Version from version.go" >&2
  exit 1
fi

if [ -n "${GITHUB_OUTPUT:-}" ]; then
  echo "tag=v${ver}" >> "$GITHUB_OUTPUT"
else
  echo "v${ver}"
fi
