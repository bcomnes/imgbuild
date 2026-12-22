#!/usr/bin/env bash
# Builds a single example OS image in CI using the local imgbuild checkout and writes
# <artifact>.gz and <artifact>.gz.sha256 to dist/.
#
# Required env vars: CONFIG_PATH, ARTIFACT_NAME
# Optional env vars: VAR_FILE, IMGBUILD_CACHE_DIR
set -euo pipefail

: "${CONFIG_PATH:?CONFIG_PATH is required}"
: "${ARTIFACT_NAME:?ARTIFACT_NAME is required}"

CACHE_DIR="${IMGBUILD_CACHE_DIR:-$PWD/.imgbuild-cache}"
OUT_DIR="$PWD/dist"
mkdir -p "$CACHE_DIR" "$OUT_DIR"

trap 'rm -f ./imgbuild' EXIT

sudo apt-get update
sudo apt-get install -y --no-install-recommends \
  dosfstools \
  e2fsprogs \
  fdisk \
  gdisk \
  libarchive-tools \
  parted \
  psmisc \
  util-linux

CGO_ENABLED=0 go build -o ./imgbuild .

args=(
  build
  -cache-dir "$CACHE_DIR"
  -var "img_name=${OUT_DIR}/${ARTIFACT_NAME}"
)
if [ -n "${VAR_FILE:-}" ]; then
  args+=(-var-file "$VAR_FILE")
fi
args+=("$CONFIG_PATH")

sudo -E ./imgbuild "${args[@]}"

# Ensure uploaded artifact files and cache are readable by the runner user.
sudo chown -R "$(id -u):$(id -g)" "$OUT_DIR" "$CACHE_DIR"
ls -lh "$OUT_DIR"
