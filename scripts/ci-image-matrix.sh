#!/usr/bin/env bash
# Emits the JSON build matrix for .github/workflows/build-images.yml filtered by TARGET.
# Writes matrix=<json> to GITHUB_OUTPUT when set, otherwise prints JSON to stdout.
set -euo pipefail

TARGET="${TARGET:-all}"

ALL_IMAGES='[
  {"name":"archlinux-arm-rpi5","runner":"ubuntu-24.04-arm","config":"examples/archlinux-arm-rpi5/imgbuild.json","var_file":"examples/archlinux-arm-rpi5/hosts/raspi5-aarch64.json","artifact":"raspberry-pi5-aarch64.img"},
  {"name":"archlinux-arm-rpi5-debug","runner":"ubuntu-24.04-arm","config":"examples/archlinux-arm-rpi5/imgbuild.json","var_file":"examples/archlinux-arm-rpi5/hosts/raspi5-aarch64-debug.json","artifact":"raspberry-pi5-aarch64-debug.img"},
  {"name":"archlinux-arm-rpi5-cm5","runner":"ubuntu-24.04-arm","config":"examples/archlinux-arm-rpi5/imgbuild.json","var_file":"examples/archlinux-arm-rpi5/hosts/raspi5-cm5.json","artifact":"raspberry-pi5-aarch64-cm5.img"},
  {"name":"archlinux-arm-rpi5-cm5-debug","runner":"ubuntu-24.04-arm","config":"examples/archlinux-arm-rpi5/imgbuild.json","var_file":"examples/archlinux-arm-rpi5/hosts/raspi5-cm5-debug.json","artifact":"raspberry-pi5-aarch64-cm5-debug.img"},
  {"name":"archlinux-x86_64","runner":"ubuntu-latest","config":"examples/archlinux-x86_64/imgbuild.json","var_file":"","artifact":"archlinux-x86_64.img"},
  {"name":"alpine-arm64","runner":"ubuntu-24.04-arm","config":"examples/alpine-arm64/imgbuild.json","var_file":"examples/alpine-arm64/hosts/alpine-arm64.json","artifact":"alpine-arm64.img"},
  {"name":"alpine-arm64-debug","runner":"ubuntu-24.04-arm","config":"examples/alpine-arm64/imgbuild.json","var_file":"examples/alpine-arm64/hosts/alpine-arm64-debug.json","artifact":"alpine-arm64-debug.img"}
]'

if [ "$TARGET" = "all" ]; then
  matrix="$(printf '%s' "$ALL_IMAGES" | jq -c '{image: .}')"
else
  matrix="$(printf '%s' "$ALL_IMAGES" | jq -c --arg t "$TARGET" '{image: [.[] | select(.name == $t)]}')"
fi

if [ "$(printf '%s' "$matrix" | jq '.image | length')" -eq 0 ]; then
  echo "error: unknown target '$TARGET'" >&2
  exit 1
fi

if [ -n "${GITHUB_OUTPUT:-}" ]; then
  echo "matrix=${matrix}" >> "$GITHUB_OUTPUT"
else
  echo "$matrix"
fi
