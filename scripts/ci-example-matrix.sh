#!/usr/bin/env bash
# Emits the JSON build matrix for .github/workflows/build-examples.yml filtered by TARGET.
# Writes matrix=<json> to GITHUB_OUTPUT when set, otherwise prints JSON to stdout.
set -euo pipefail

TARGET="${TARGET:-all}"

ALL_EXAMPLES='[
  {"name":"alpine-arm64","runner":"ubuntu-24.04-arm","config":"examples/alpine-arm64/imgbuild.json","var_file":"","artifact":"alpine-arm64.img"},
  {"name":"archlinux-x86_64","runner":"ubuntu-latest","config":"examples/archlinux-x86_64/imgbuild.json","var_file":"","artifact":"archlinux-x86_64.img"},
  {"name":"archlinux-arm-rpi5","runner":"ubuntu-24.04-arm","config":"examples/archlinux-arm-rpi5/imgbuild.json","var_file":"","artifact":"archlinux-arm-rpi5.img"},
  {"name":"archlinux-arm-rpi5-cm5","runner":"ubuntu-24.04-arm","config":"examples/archlinux-arm-rpi5/imgbuild.json","var_file":"examples/archlinux-arm-rpi5/hosts/cm5.json","artifact":"archlinux-arm-cm5.img"}
]'

if [ "$TARGET" = "all" ]; then
  matrix="$(printf '%s' "$ALL_EXAMPLES" | jq -c '{example: .}')"
else
  matrix="$(printf '%s' "$ALL_EXAMPLES" | jq -c --arg t "$TARGET" '{example: [.[] | select(.name == $t)]}')"
fi

if [ "$(printf '%s' "$matrix" | jq '.example | length')" -eq 0 ]; then
  echo "error: unknown target '$TARGET'" >&2
  exit 1
fi

if [ -n "${GITHUB_OUTPUT:-}" ]; then
  echo "matrix=${matrix}" >> "$GITHUB_OUTPUT"
else
  echo "$matrix"
fi
