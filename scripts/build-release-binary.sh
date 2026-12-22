#!/usr/bin/env bash
# Builds a self-contained imgbuild release binary with embedded platform assets
# (-tags embedassets) and packages a release tarball into ARTIFACTS_DIR (default: dist).
# Used by both GitHub Actions (release-binaries.yml) and local releases (publish-release.sh).
#
# Required env vars:
#   TARGET_OS      Target GOOS (linux or darwin)
#   TARGET_ARCH    Target GOARCH (amd64 or arm64)
#   RELEASE_TAG    Release git tag (e.g. v0.2.1)
# Optional env vars:
#   ARTIFACTS_DIR  Output directory for the tarball (default: dist)
set -euo pipefail

: "${TARGET_OS:?TARGET_OS is required}"
: "${TARGET_ARCH:?TARGET_ARCH is required}"
: "${RELEASE_TAG:?RELEASE_TAG is required}"

case "$TARGET_OS" in
  linux|darwin) ;;
  *)
    echo "error: unsupported TARGET_OS '$TARGET_OS'" >&2
    exit 1
    ;;
esac

case "$TARGET_ARCH" in
  amd64|arm64) ;;
  *)
    echo "error: unsupported TARGET_ARCH '$TARGET_ARCH'" >&2
    exit 1
    ;;
esac

version="${RELEASE_TAG#v}"
host_os="$(go env GOHOSTOS)"
host_arch="$(go env GOHOSTARCH)"

if [ "$TARGET_OS" = "darwin" ] && [ "$host_os" != "darwin" ]; then
  echo "error: building ${TARGET_OS}/${TARGET_ARCH} requires a macOS host (current host: ${host_os}/${host_arch})" >&2
  exit 1
fi

echo "Building imgbuild ${version} for ${TARGET_OS}/${TARGET_ARCH} on ${host_os}/${host_arch}"

# Generate embedded assets. Use `go generate` natively when host matches target;
# when cross-compiling (e.g. darwin/amd64 or linux/* on Apple Silicon), invoke
# the pure-Go asset builder natively so it never executes a cross-compiled helper.
if [ "$TARGET_OS" = "$host_os" ] && [ "$TARGET_ARCH" = "$host_arch" ]; then
  go generate -tags embedassets ./...
else
  go run ./vm/buildassets -target vm -arch "$TARGET_ARCH" -out "pkg/vmassets/assets/${TARGET_ARCH}"
  if [ "$TARGET_OS" = "linux" ]; then
    go run ./vm/buildassets -target qemu -arch "$TARGET_ARCH" -out "pkg/qemuassets/assets/linux-${TARGET_ARCH}"
    go run ./vm/buildassets -target qemu-system -arch "$TARGET_ARCH" -out "pkg/qemuassets/assets/linux-${TARGET_ARCH}"
  fi
fi

cgo=0
if [ "$TARGET_OS" = "darwin" ]; then
  cgo=1
fi

tmpdir="$(mktemp -d)"
trap 'rm -rf "$tmpdir"' EXIT

archive_base="imgbuild_${version}_${TARGET_OS}_${TARGET_ARCH}"
stage_dir="${tmpdir}/${archive_base}"
mkdir -p "$stage_dir"

CGO_ENABLED="$cgo" GOOS="$TARGET_OS" GOARCH="$TARGET_ARCH" \
  go build \
    -tags embedassets \
    -trimpath \
    -ldflags="-s -w -X main.Version=${version}" \
    -o "${stage_dir}/imgbuild" \
    .

if [ "$TARGET_OS" = "darwin" ]; then
  codesign --entitlements entitlements.plist --force -s - "${stage_dir}/imgbuild"
  codesign --verify --verbose "${stage_dir}/imgbuild"
  codesign -d --entitlements - "${stage_dir}/imgbuild"
  cp entitlements.plist "${stage_dir}/"
fi

cp LICENSE README.md THIRD_PARTY_LICENSES.md "${stage_dir}/"

file_info="$(file "${stage_dir}/imgbuild")"
echo "Built binary: ${file_info}"

case "$TARGET_ARCH" in
  amd64)
    if ! printf '%s\n' "$file_info" | grep -qiE 'x86[_-]64'; then
      echo "error: expected amd64 binary, got: ${file_info}" >&2
      exit 1
    fi
    ;;
  arm64)
    if ! printf '%s\n' "$file_info" | grep -qiE 'aarch64|arm64'; then
      echo "error: expected arm64 binary, got: ${file_info}" >&2
      exit 1
    fi
    ;;
esac

if [ "$TARGET_OS" = "$host_os" ] && [ "$TARGET_ARCH" = "$host_arch" ]; then
  got_version="$("${stage_dir}/imgbuild" version)"
  echo "Smoke test output: ${got_version}"
  if [ "$got_version" != "imgbuild ${version}" ]; then
    echo "error: expected version 'imgbuild ${version}', got '${got_version}'" >&2
    exit 1
  fi
fi

out_dir="${ARTIFACTS_DIR:-${PWD}/dist}"
mkdir -p "$out_dir"
archive_path="${out_dir}/${archive_base}.tar.gz"
COPYFILE_DISABLE=1 tar -C "$tmpdir" -czf "$archive_path" "$archive_base"
ls -lh "$archive_path"
