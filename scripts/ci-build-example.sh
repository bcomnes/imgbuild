#!/usr/bin/env bash
# Builds a single imgbuild example image in CI and places the final .img.gz + .sha256 in dist/.
#
# Required env vars: CONFIG_PATH, ARTIFACT_NAME
# Optional env vars: VAR_FILE, IMGBUILD_CACHE_DIR, INPUT_USERNAME, INPUT_GITHUB_KEYS,
#                    INPUT_GIT_USER_NAME, INPUT_GIT_USER_EMAIL, INPUT_LOCKDOWN_ROOT,
#                    INPUT_HOSTNAME, INPUT_SIZE
set -euo pipefail

: "${CONFIG_PATH:?CONFIG_PATH is required}"
: "${ARTIFACT_NAME:?ARTIFACT_NAME is required}"

CACHE_DIR="${IMGBUILD_CACHE_DIR:-$PWD/.imgbuild-cache}"
OUT_DIR="$PWD/dist"
mkdir -p "$CACHE_DIR" "$OUT_DIR"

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

goarch="$(go env GOARCH)"
make "assets-qemu-${goarch}"
CGO_ENABLED=0 go build -tags embedassets -o ./imgbuild .

args=(
  build
  -cache-dir "$CACHE_DIR"
  -var "img_name=${OUT_DIR}/${ARTIFACT_NAME}"
)
if [ -n "${VAR_FILE:-}" ]; then
  args+=(-var-file "$VAR_FILE")
fi
if [ -n "${INPUT_USERNAME:-}" ]; then
  args+=(-var "username=${INPUT_USERNAME}")
fi
if [ -n "${INPUT_GITHUB_KEYS:-}" ]; then
  args+=(-var "github_keys=${INPUT_GITHUB_KEYS}")
fi
if [ -n "${INPUT_GIT_USER_NAME:-}" ]; then
  args+=(-var "git_user_name=${INPUT_GIT_USER_NAME}")
fi
if [ -n "${INPUT_GIT_USER_EMAIL:-}" ]; then
  args+=(-var "git_user_email=${INPUT_GIT_USER_EMAIL}")
fi
if [ -n "${INPUT_LOCKDOWN_ROOT:-}" ] && [ "${INPUT_LOCKDOWN_ROOT}" != "default" ]; then
  args+=(-var "lockdown_root=${INPUT_LOCKDOWN_ROOT}")
fi
if [ -n "${INPUT_HOSTNAME:-}" ]; then
  args+=(-var "hostname=${INPUT_HOSTNAME}")
fi
if [ -n "${INPUT_SIZE:-}" ]; then
  args+=(-var "size=${INPUT_SIZE}")
fi
args+=("$CONFIG_PATH")

sudo -E ./imgbuild "${args[@]}"

# Ensure uploaded artifact files are readable by the runner user.
sudo chown -R "$(id -u):$(id -g)" "$OUT_DIR" "$CACHE_DIR"
ls -lh "$OUT_DIR"
