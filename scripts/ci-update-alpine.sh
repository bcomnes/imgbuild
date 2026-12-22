#!/usr/bin/env bash
# Runs scripts/update-alpine.sh in CI, validates tests and embedded asset builds,
# and opens or replaces any existing Alpine update PR.
set -euo pipefail

current_branch="$(sed -n 's/^const DefaultAlpineVersion = "\(v[0-9][0-9]*\.[0-9][0-9]*\)"$/\1/p' pkg/assetbuilder/apk.go)"

./scripts/update-alpine.sh

if [ -z "$(git status --porcelain pkg/assetbuilder/apk.go pkg/assetbuilder/keys THIRD_PARTY_LICENSES.md)" ]; then
	echo "Alpine branch and static signing keys are already up to date."
	exit 0
fi

latest_branch="$(sed -n 's/^const DefaultAlpineVersion = "\(v[0-9][0-9]*\.[0-9][0-9]*\)"$/\1/p' pkg/assetbuilder/apk.go)"
branch_changed=0
if [ "$latest_branch" != "$current_branch" ]; then
	branch_changed=1
fi
keys_changed=0
if [ -n "$(git status --porcelain pkg/assetbuilder/keys)" ]; then
	keys_changed=1
fi

go test ./...
go generate -tags embedassets ./...
CGO_ENABLED=0 go build -tags embedassets -o ./imgbuild .
rm -f ./imgbuild

branch="chore/alpine-${latest_branch}"
if [ "$branch_changed" -eq 1 ] && [ "$keys_changed" -eq 1 ]; then
	title="Bump Alpine Linux asset branch to ${latest_branch} and sync signing keys"
	body="Updates \`DefaultAlpineVersion\`, static Alpine signing keys and provenance (\`pkg/assetbuilder/keys/\`), and \`THIRD_PARTY_LICENSES.md\` from ${current_branch} to ${latest_branch}, and verifies signed \`APKINDEX\` asset generation and embedded builds."
elif [ "$branch_changed" -eq 1 ]; then
	title="Bump Alpine Linux asset branch to ${latest_branch}"
	body="Updates \`DefaultAlpineVersion\` and \`THIRD_PARTY_LICENSES.md\` from ${current_branch} to ${latest_branch} and verifies signed \`APKINDEX\` asset generation and embedded builds."
else
	title="Update static Alpine Linux signing keys (${latest_branch})"
	body="Updates static \`x86_64\`/\`aarch64\` Alpine signing keys and provenance in \`pkg/assetbuilder/keys/\` from the signature-verified \`alpine-keys\` package on ${latest_branch} and verifies embedded asset builds."
fi

git config user.name "github-actions[bot]"
git config user.email "41898282+github-actions[bot]@users.noreply.github.com"
gh auth setup-git
git checkout -B "$branch"
git add pkg/assetbuilder/apk.go pkg/assetbuilder/keys THIRD_PARTY_LICENSES.md
git commit -m "$title"
git push --force "https://github.com/${GITHUB_REPOSITORY}.git" "HEAD:refs/heads/${branch}"

existing_pr="$(gh pr list --head "$branch" --state open --json number --jq '.[0].number // empty')"
if [ -n "$existing_pr" ]; then
	gh pr edit "$existing_pr" --title "$title" --body "$body"
	pr_url="$(gh pr view "$existing_pr" --json url --jq '.url')"
else
	pr_url="$(gh pr create --head "$branch" --title "$title" --body "$body")"
fi

# Close and clean up any older open Alpine update PRs targeting a previous branch.
gh pr list --state open --json number,headRefName --jq '.[] | select(.headRefName | startswith("chore/alpine-")) | "\(.number) \(.headRefName)"' | while read -r pr_num pr_head; do
	if [ -n "$pr_num" ] && [ "$pr_head" != "$branch" ]; then
		gh pr close "$pr_num" --delete-branch --comment "Superseded by ${pr_url}" </dev/null
	fi
done
