#!/usr/bin/env bash
# Builds embedded assets, compiles a standalone imgbuild binary, packages it as .tar.gz,
# and writes its .sha256 checksum file.
#
# Required env vars: ASSET_TARGET, TARGET_GOOS, TARGET_GOARCH, TARGET_CGO, RELEASE_TAG
set -euo pipefail

: "${ASSET_TARGET:?ASSET_TARGET is required}"
: "${TARGET_GOOS:?TARGET_GOOS is required}"
: "${TARGET_GOARCH:?TARGET_GOARCH is required}"
: "${TARGET_CGO:?TARGET_CGO is required}"
: "${RELEASE_TAG:?RELEASE_TAG is required}"

make "$ASSET_TARGET"

CGO_ENABLED="$TARGET_CGO" GOOS="$TARGET_GOOS" GOARCH="$TARGET_GOARCH" \
  go build -tags embedassets -trimpath -ldflags="-s -w" -o imgbuild .

if [ "$TARGET_GOOS" = "darwin" ]; then
  codesign --entitlements entitlements.plist --force -s - ./imgbuild
fi

archive="imgbuild-${RELEASE_TAG}-${TARGET_GOOS}-${TARGET_GOARCH}.tar.gz"
tar -czf "$archive" imgbuild LICENSE THIRD_PARTY_LICENSES.md

if command -v sha256sum >/dev/null 2>&1; then
  sha256sum "$archive" > "${archive}.sha256"
else
  shasum -a 256 "$archive" > "${archive}.sha256"
fi
