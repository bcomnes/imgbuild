#!/usr/bin/env bash
# Uploads the packaged imgbuild binary archive and its .sha256 file to a GitHub Release.
#
# Required env vars: GH_TOKEN, RELEASE_TAG, TARGET_GOOS, TARGET_GOARCH
set -euo pipefail

: "${GH_TOKEN:?GH_TOKEN is required}"
: "${RELEASE_TAG:?RELEASE_TAG is required}"
: "${TARGET_GOOS:?TARGET_GOOS is required}"
: "${TARGET_GOARCH:?TARGET_GOARCH is required}"

archive="imgbuild-${RELEASE_TAG}-${TARGET_GOOS}-${TARGET_GOARCH}.tar.gz"
gh release upload "$RELEASE_TAG" "$archive" "${archive}.sha256" --clobber
