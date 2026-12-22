#!/usr/bin/env bash
# Generates SHA256SUMS.txt across release tarballs and uploads all release archives
# and checksums to the GitHub Release for RELEASE_TAG.
# Used by both GitHub Actions (release-binaries.yml) and local releases (publish-release.sh).
#
# Optional env vars:
#   RELEASE_TAG      Release git tag (defaults to v<Version> from version.go)
#   ARTIFACTS_DIR    Directory containing *.tar.gz archives (default: dist)
#   BUILD_ALL        When "1", build all RELEASE_TARGETS into ARTIFACTS_DIR first
#   RELEASE_TARGETS  Space-separated os/arch targets when BUILD_ALL=1
#                    (default: "linux/amd64 linux/arm64 darwin/arm64 darwin/amd64")
#   DRY_RUN          When "1", generate checksums and print upload plan without uploading
#   GH_TOKEN         Optional GitHub token (in CI); locally falls back to `gh auth`
set -euo pipefail

release_tag="${RELEASE_TAG:-}"
if [ -z "$release_tag" ]; then
  version="$(sed -n 's/^[[:space:]]*Version = "\(.*\)"/\1/p' version.go | head -n 1)"
  if [ -z "$version" ]; then
    echo "error: RELEASE_TAG is unset and Version could not be read from version.go" >&2
    exit 1
  fi
  release_tag="v${version}"
fi

if [[ ! "$release_tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+([-.][0-9A-Za-z.-]+)?$ ]]; then
  echo "error: invalid release tag '${release_tag}'" >&2
  exit 1
fi

artifacts_dir="${ARTIFACTS_DIR:-dist}"

if [ "${BUILD_ALL:-0}" = "1" ]; then
  targets="${RELEASE_TARGETS:-linux/amd64 linux/arm64 darwin/arm64 darwin/amd64}"
  host_os="$(go env GOHOSTOS)"
  for target in $targets; do
    target_os="${target%/*}"
    if [ "$target_os" = "darwin" ] && [ "$host_os" != "darwin" ]; then
      echo "error: building darwin release binaries requires a macOS host (current host: ${host_os})." >&2
      echo "Run from macOS, use the GitHub Actions Release workflow, or override RELEASE_TARGETS." >&2
      exit 1
    fi
  done

  mkdir -p "$artifacts_dir"
  rm -f "${artifacts_dir}"/*.tar.gz "${artifacts_dir}/SHA256SUMS.txt"

  for target in $targets; do
    target_os="${target%/*}"
    target_arch="${target#*/}"
    TARGET_OS="$target_os" \
      TARGET_ARCH="$target_arch" \
      RELEASE_TAG="$release_tag" \
      ARTIFACTS_DIR="$artifacts_dir" \
      ./scripts/build-release-binary.sh
  done
fi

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

if [ "${DRY_RUN:-0}" = "1" ]; then
  echo "Dry run: would upload ${#archives[@]} archive(s) and SHA256SUMS.txt to GitHub Release ${release_tag}"
  exit 0
fi

if ! command -v gh >/dev/null 2>&1; then
  echo "error: gh CLI is required to upload release binaries" >&2
  exit 1
fi

if [ -z "${GH_TOKEN:-}" ] && ! gh auth status >/dev/null 2>&1; then
  echo "error: gh is not authenticated (run 'gh auth login' or set GH_TOKEN)" >&2
  exit 1
fi

if ! gh release view "$release_tag" >/dev/null 2>&1; then
  echo "Creating GitHub Release ${release_tag}"
  gh release create "$release_tag" --title "$release_tag" --generate-notes
fi

echo "Uploading release assets to ${release_tag}"
gh release upload "$release_tag" "${archives[@]}" "${artifacts_dir}/SHA256SUMS.txt" --clobber
