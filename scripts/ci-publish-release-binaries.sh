#!/usr/bin/env bash
# Generates SHA256SUMS.txt across release tarballs and uploads all release archives
# and checksums to the GitHub Release for RELEASE_TAG.
#
# Required env vars:
#   RELEASE_TAG    Release git tag (e.g. v0.2.1)
#   GH_TOKEN       GitHub token with contents:write permission
# Optional env vars:
#   ARTIFACTS_DIR  Directory containing *.tar.gz archives (default: dist)
set -euo pipefail

: "${RELEASE_TAG:?RELEASE_TAG is required}"
: "${GH_TOKEN:?GH_TOKEN is required}"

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

if ! gh release view "$RELEASE_TAG" >/dev/null 2>&1; then
  echo "Creating GitHub Release ${RELEASE_TAG}"
  gh release create "$RELEASE_TAG" --title "$RELEASE_TAG" --generate-notes
fi

echo "Uploading release assets to ${RELEASE_TAG}"
gh release upload "$RELEASE_TAG" "${archives[@]}" "${artifacts_dir}/SHA256SUMS.txt" --clobber
