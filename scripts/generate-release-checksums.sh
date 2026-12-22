#!/usr/bin/env bash
# Generates SHA256SUMS.txt across all *.tar.gz release archives in ARTIFACTS_DIR (default: dist).
# Used by both the goversion pre-publish hook (local releases) and release-binaries.yml (CI).
set -euo pipefail

artifacts_dir="${ARTIFACTS_DIR:-dist}"

shopt -s nullglob
archives=("${artifacts_dir}"/*.tar.gz)
shopt -u nullglob

if [ "${#archives[@]}" -eq 0 ]; then
  echo "error: no *.tar.gz release archives found in '${artifacts_dir}'" >&2
  exit 1
fi

(
  cd "$artifacts_dir"
  LC_ALL=C
  shopt -s nullglob
  files=(*.tar.gz)
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "${files[@]}" > SHA256SUMS.txt
  else
    shasum -a 256 "${files[@]}" > SHA256SUMS.txt
  fi
)

echo "Generated ${artifacts_dir}/SHA256SUMS.txt:"
cat "${artifacts_dir}/SHA256SUMS.txt"
