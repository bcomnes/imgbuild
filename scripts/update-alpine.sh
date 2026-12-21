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

replace_literal_in_file() {
	local old="$1"
	local new="$2"
	local file="$3"
	local tmp
	tmp="$(mktemp "${file}.XXXXXX")"
	if ! awk -v old="$old" -v new="$new" '
		{
			out = ""
			rest = $0
			while ((i = index(rest, old)) > 0) {
				out = out substr(rest, 1, i - 1) new
				rest = substr(rest, i + length(old))
			}
			print out rest
		}
	' "$file" > "$tmp"; then
		rm -f "$tmp"
		return 1
	fi
	chmod 0644 "$tmp"
	mv "$tmp" "$file"
}

ver_gt() {
	local a_maj="${1%%.*}" a_min="${1#*.}"
	local b_maj="${2%%.*}" b_min="${2#*.}"
	[ "$a_maj" -gt "$b_maj" ] || { [ "$a_maj" -eq "$b_maj" ] && [ "$a_min" -gt "$b_min" ]; }
}

latest_ver="$(curl -fsSL https://dl-cdn.alpinelinux.org/alpine/latest-stable/releases/x86_64/latest-releases.yaml | awk '/^[[:space:]]*version:[[:space:]]*/ { gsub(/^["'\'']|["'\'']$/, "", $2); print $2; exit }')"
if [ -z "$latest_ver" ]; then
	echo "error: could not parse latest Alpine version" >&2
	exit 1
fi

latest_branch="v$(printf '%s' "$latest_ver" | awk -F. '{ print $1 "." $2 }')"
if [[ ! "$latest_branch" =~ ^v[0-9]+\.[0-9]+$ ]]; then
	echo "error: parsed invalid Alpine branch ${latest_branch} from ${latest_ver}" >&2
	exit 1
fi

current_branch="$(sed -n 's/^const DefaultAlpineVersion = "\(v[0-9][0-9]*\.[0-9][0-9]*\)"$/\1/p' pkg/assetbuilder/apk.go)"
if [[ ! "$current_branch" =~ ^v[0-9]+\.[0-9]+$ ]]; then
	echo "error: could not parse DefaultAlpineVersion from pkg/assetbuilder/apk.go" >&2
	exit 1
fi

echo "Current Alpine branch: $current_branch"
echo "Latest Alpine branch:  $latest_branch"

current_num="${current_branch#v}"
latest_num="${latest_branch#v}"
branch_changed=0
target_branch="$current_branch"
if [ "$latest_branch" != "$current_branch" ]; then
	if ver_gt "$latest_num" "$current_num"; then
		branch_changed=1
		target_branch="$latest_branch"
	else
		echo "warning: upstream latest-stable (${latest_branch}) is older than current pinned branch (${current_branch}); skipping branch downgrade" >&2
	fi
fi

if [ "$check_only" -eq 1 ]; then
	keys_changed=0
	set +e
	go run ./vm/buildassets -target sync-keys -alpine-version "$target_branch" -check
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

# Sync and verify signing keys before updating branch references so an invalid
# upstream release cannot leave partial mutations in apk.go or THIRD_PARTY_LICENSES.md.
go run ./vm/buildassets -target sync-keys -alpine-version "$target_branch"

if [ "$branch_changed" -eq 1 ]; then
	replace_literal_in_file "const DefaultAlpineVersion = \"${current_branch}\"" "const DefaultAlpineVersion = \"${target_branch}\"" pkg/assetbuilder/apk.go
	replace_literal_in_file "Alpine Linux ${current_num}" "Alpine Linux ${latest_num}" THIRD_PARTY_LICENSES.md
	replace_literal_in_file "${current_branch}" "${target_branch}" THIRD_PARTY_LICENSES.md
	echo "Updated Alpine branch references from ${current_branch} to ${target_branch}."
fi
