#!/usr/bin/env bash
# Checks Alpine Linux for a newer stable release branch or signing key updates and
# applies them locally (or exits non-zero without writing files when run with --check).
set -euo pipefail

check_only=0
case "${1:-}" in
	"")
		;;
	--check)
		check_only=1
		;;
	-h|--help)
		echo "Usage: $0 [--check]"
		echo "  (default)  Check Alpine Linux for branch and signing key updates and apply them locally."
		echo "  --check    Check for updates without modifying files (exits 1 if updates are available)."
		exit 0
		;;
	*)
		echo "error: unknown argument $1 (expected --check)" >&2
		exit 2
		;;
esac

replace_in_file() {
	local expr="$1"
	local file="$2"
	local tmp
	tmp="$(mktemp "${file}.XXXXXX")"
	sed "$expr" "$file" > "$tmp"
	mv "$tmp" "$file"
}

latest_ver="$(curl -fsSL https://dl-cdn.alpinelinux.org/alpine/latest-stable/releases/x86_64/latest-releases.yaml | awk '/^[[:space:]]*version:[[:space:]]*/ { print $2; exit }')"
if [ -z "$latest_ver" ]; then
	echo "error: could not parse latest Alpine version" >&2
	exit 1
fi

latest_branch="v$(printf '%s' "$latest_ver" | awk -F. '{ print $1 "." $2 }')"
current_branch="$(sed -n 's/^const DefaultAlpineVersion = "\(v[0-9][0-9]*\.[0-9][0-9]*\)"$/\1/p' pkg/assetbuilder/apk.go)"
if [ -z "$current_branch" ]; then
	echo "error: could not parse DefaultAlpineVersion from pkg/assetbuilder/apk.go" >&2
	exit 1
fi

echo "Current Alpine branch: $current_branch"
echo "Latest Alpine branch:  $latest_branch"

branch_changed=0
if [ "$latest_branch" != "$current_branch" ]; then
	branch_changed=1
fi

if [ "$check_only" -eq 1 ]; then
	keys_changed=0
	set +e
	go run ./vm/buildassets -target sync-keys -alpine-version "$latest_branch" -check
	rc=$?
	set -e
	if [ "$rc" -eq 10 ]; then
		keys_changed=1
	elif [ "$rc" -ne 0 ]; then
		exit "$rc"
	fi
	if [ "$branch_changed" -eq 1 ] || [ "$keys_changed" -eq 1 ]; then
		echo "Alpine updates are available (branch_changed=${branch_changed}, keys_changed=${keys_changed})."
		exit 1
	fi
	echo "Alpine branch and static signing keys are up to date."
	exit 0
fi

if [ "$branch_changed" -eq 1 ]; then
	current_num="${current_branch#v}"
	latest_num="${latest_branch#v}"
	replace_in_file "s/const DefaultAlpineVersion = \"${current_branch}\"/const DefaultAlpineVersion = \"${latest_branch}\"/" pkg/assetbuilder/apk.go
	replace_in_file "s/Alpine Linux ${current_num}/Alpine Linux ${latest_num}/g" THIRD_PARTY_LICENSES.md
	replace_in_file "s/${current_branch}/${latest_branch}/g" THIRD_PARTY_LICENSES.md
	echo "Updated Alpine branch references from ${current_branch} to ${latest_branch}."
fi

go run ./vm/buildassets -target sync-keys -alpine-version "$latest_branch"
