#!/usr/bin/env bash
# Print the shared pin version only if the pre-release source passed all
# checks. An unavailable proof costs a full run, never a weaker release.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"
repository=$1
base=$2
[[ "$base" =~ ^[0-9a-f]{40}$ && "$base" != 0000000000000000000000000000000000000000 ]] || exit 1
status=$(git status --porcelain --untracked-files=normal)
[[ -z "$status" ]] || exit 1
version=$(env GOENV=off GOFLAGS= GOWORK=off go -C "$root/dev/repoarch" run ./cmd/workspace release-pins "$root" "$base")
[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 1

receipt=$(git rev-parse --git-path scope-full-check)
if [[ -f "$receipt" && "$(cat "$receipt")" == "$base" ]]; then
  echo "release: reusing local checks for $base" >&2
else
  # A PR, an older successful run, or a different workflow cannot vouch for main.
  gh api --hostname github.com "repos/$repository/actions/workflows/ci.yml/runs?branch=main&event=push&head_sha=$base&per_page=1" |
    jq -e --arg sha "$base" --arg repo "$repository" '
      .workflow_runs[0] | .repository.full_name == $repo and
      .event == "push" and .head_branch == "main" and .head_sha == $sha and
      .path == ".github/workflows/ci.yml" and .status == "completed" and .conclusion == "success"
    ' >/dev/null
  echo "release: reusing main CI for $base" >&2
fi
printf '%s\n' "$version"
