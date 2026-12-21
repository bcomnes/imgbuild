#!/usr/bin/env bash
# Checks Alpine Linux for a newer stable release branch, updates references,
# validates tests and embedded asset builds, and opens or replaces the update PR.
set -euo pipefail

latest_ver="$(curl -fsSL https://dl-cdn.alpinelinux.org/alpine/latest-stable/releases/x86_64/latest-releases.yaml | awk '/^[[:space:]]*version:[[:space:]]*/ { print $2; exit }')"
if [ -z "$latest_ver" ]; then
	echo "error: could not parse latest Alpine version" >&2
	exit 1
fi

latest_branch="v$(printf '%s' "$latest_ver" | awk -F. '{ print $1 "." $2 }')"
current_branch="$(sed -n 's/^const DefaultAlpineVersion = "\(v[0-9]\+\.[0-9]\+\)"$/\1/p' pkg/assetbuilder/apk.go)"

echo "Current Alpine branch: $current_branch"
echo "Latest Alpine branch:  $latest_branch"

if [ -z "$current_branch" ] || [ "$latest_branch" = "$current_branch" ]; then
	echo "Alpine branch is already up to date."
	exit 0
fi

current_num="${current_branch#v}"
latest_num="${latest_branch#v}"

sed -i "s/const DefaultAlpineVersion = \"${current_branch}\"/const DefaultAlpineVersion = \"${latest_branch}\"/" pkg/assetbuilder/apk.go
sed -i "s/Alpine Linux ${current_num}/Alpine Linux ${latest_num}/g" THIRD_PARTY_LICENSES.md
sed -i "s/${current_branch}/${latest_branch}/g" THIRD_PARTY_LICENSES.md

go test ./...
go generate -tags embedassets ./...
CGO_ENABLED=0 go build -tags embedassets -o ./imgbuild .
rm -f ./imgbuild

branch="chore/alpine-${latest_branch}"
title="Bump Alpine Linux asset branch to ${latest_branch}"
body="Updates \`DefaultAlpineVersion\` and \`THIRD_PARTY_LICENSES.md\` from ${current_branch} to ${latest_branch} and verifies signed \`APKINDEX\` asset generation and embedded builds."

git config user.name "github-actions[bot]"
git config user.email "41898282+github-actions[bot]@users.noreply.github.com"
git checkout -B "$branch"
git add pkg/assetbuilder/apk.go THIRD_PARTY_LICENSES.md
git commit -m "Bump Alpine Linux asset branch from ${current_branch} to ${latest_branch}"
git push --force "https://x-access-token:${GH_TOKEN}@github.com/${GITHUB_REPOSITORY}.git" "HEAD:refs/heads/${branch}"

existing_pr="$(gh pr list --head "$branch" --state open --json number,url --jq '.[0].number // empty')"
if [ -n "$existing_pr" ]; then
	gh pr edit "$existing_pr" --title "$title" --body "$body"
	pr_url="$(gh pr view "$existing_pr" --json url --jq '.url')"
else
	pr_url="$(gh pr create --head "$branch" --title "$title" --body "$body")"
fi

# Close and clean up any older open Alpine update PRs targeting a previous branch.
gh pr list --state open --json number,headRefName --jq '.[] | select(.headRefName | startswith("chore/alpine-")) | "\(.number) \(.headRefName)"' | while read -r pr_num pr_head; do
	if [ -n "$pr_num" ] && [ "$pr_head" != "$branch" ]; then
		gh pr close "$pr_num" --delete-branch --comment "Superseded by ${pr_url}"
	fi
done
