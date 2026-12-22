#!/usr/bin/env bash
# Outputs an Actions cache key for a verified example base image.
set -euo pipefail

: "${CONFIG_PATH:?CONFIG_PATH is required}"
: "${GITHUB_OUTPUT:?GITHUB_OUTPUT is required}"

args=(validate -json)
if [ -n "${VAR_FILE:-}" ]; then
  args+=(-var-file "$VAR_FILE")
fi
args+=("$CONFIG_PATH")

# Use the same config resolver as the build so host overrides are reflected in the key.
config="$(go run . "${args[@]}")"
source="$(jq -cS '.source | {urls, checksum_type, checksum, checksum_url, user_agent}' <<< "$config")"
checksum_type="$(jq -r '.checksum_type // "" | ascii_downcase' <<< "$source")"
checksum="$(jq -r '.checksum // ""' <<< "$source")"
checksum_url="$(jq -r '.checksum_url // ""' <<< "$source")"
if [ "$checksum_type" = none ] || ! jq -e '(.urls | length) == 1 and (.urls[0] | test("^https?://"; "i"))' <<< "$source" >/dev/null; then
  exit 0
fi

if [ -z "$checksum" ]; then
  case "$checksum_url" in
    http://*|https://*) ;;
    *) exit 0 ;;
  esac
  user_agent="$(jq -r '.user_agent // ""' <<< "$source")"
  curl_args=(--fail --silent --show-error --location --max-time 30 --max-filesize 4194304 --proto '=http,https' --proto-redir '=http,https')
  if [ -n "$user_agent" ]; then
    curl_args+=(--user-agent "$user_agent")
  fi
  if ! checksum="$(curl "${curl_args[@]}" -- "$checksum_url")"; then
    echo 'Could not resolve the base-image cache key; building without an Actions cache.' >&2
    exit 0
  fi
fi

if [ -z "$checksum" ]; then
  exit 0
fi

hash="$(printf '%s\n%s\n' "$source" "$checksum" | shasum -a 256)"
printf 'key=imgbuild-base-v2-%s\n' "${hash%% *}" >> "$GITHUB_OUTPUT"
