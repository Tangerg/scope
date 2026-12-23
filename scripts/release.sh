#!/usr/bin/env bash
# Release every workspace module at one shared version. The source is the
# pushed main commit whose CI passed, so the candidate isolation check has
# already tested this exact source as independent modules. That CI does not run
# on macOS: run scripts/check-darwin.sh first. The release pins internal
# requirements layer by layer, tags each layer's commit, pushes the branch and
# every tag in one atomic push, and publishes the GitHub release, whose notes
# are the commits since the previous release and the BREAKING CHANGE text of
# each. Rerunning a pushed version republishes only the GitHub release.
set -euo pipefail

fail() {
  printf 'release: %s\n' "$*" >&2
  exit 1
}

if [[ $# -ne 1 || ! "$1" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
  printf 'usage: scripts/release.sh vMAJOR.MINOR.PATCH\n' >&2
  exit 2
fi
version=$1
anchor=core/$version
root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"

for command in go git gh; do
  command -v "$command" >/dev/null || fail "$command is required"
done
[[ $(git branch --show-current) == main ]] || fail "run from branch main"
status=$(git status --porcelain)
[[ -z "$status" ]] || fail "working tree must be clean"

git fetch --tags origin
# Each line: layer, module path, module directory, internal requirements.
plan=$(env GOENV=off GOFLAGS= GOWORK=off go -C dev/repoarch run ./cmd/workspace release-plan "$root")
remote_tags=$(git ls-remote --tags --refs origin)

changes() {
  local range=$anchor previous
  if previous=$(git describe --tags --abbrev=0 --match 'core/v*' "$anchor^" 2>/dev/null); then
    range=$previous..$anchor
  fi
  local log=(git log --reverse --invert-grep --grep='^chore(release): pin layer ')
  "${log[@]}" --format='### %s%n%n%b' "$range" | awk '
    /^### / { subject = $0; breaking = 0; next }
    /^BREAKING CHANGE:/ {
      if (!heading) print "## Breaking changes\n"
      heading = 1
      if (!breaking) print subject "\n"
      breaking = 1
      if (!sub(/^BREAKING CHANGE: +/, "- ")) next
    }
    /^[A-Z][A-Za-z-]*-[Bb]y: / { breaking = 0 }
    breaking'
  printf '## Changes\n\n'
  "${log[@]}" --format='- %s (%h)' "$range"
}

publish() {
  local notes module
  notes=$(changes)
  notes+=$'\n\n## Modules\n\n'"Every module is tagged \`<module directory>/$version\`."$'\n\n'
  while IFS=$'\t' read -r _ module _ _; do
    notes+="- \`$module\`"$'\n'
  done <<< "$plan"
  if gh release view "$anchor" >/dev/null 2>&1; then
    gh release edit "$anchor" --verify-tag --title "Scope $version" --notes "$notes" \
      --latest --draft=false --prerelease=false
  else
    gh release create "$anchor" --verify-tag --title "Scope $version" --notes "$notes" --latest
  fi
}

modules=0
published=0
unpublished=()
while IFS=$'\t' read -r _ _ dir _; do
  modules=$((modules + 1))
  if [[ $'\n'"$remote_tags"$'\n' == *$'\trefs/tags/'"$dir/$version"$'\n'* ]]; then
    published=$((published + 1))
  elif git rev-parse -q --verify "refs/tags/$dir/$version" >/dev/null; then
    unpublished+=("$dir/$version")
  fi
done <<< "$plan"

if (( published == modules )); then
  publish
  printf 'release: republished %s for %d modules\n' "$version" "$modules"
  exit 0
fi
(( published == 0 )) || fail "only $published of $modules module tags for $version are published"
(( ${#unpublished[@]} == 0 )) ||
  fail "an unfinished release left local tags (${unpublished[*]}); delete them, reset main to origin/main, and rerun"

source=$(git rev-parse HEAD)
[[ "$source" == "$(git rev-parse origin/main)" ]] || fail "main must equal origin/main"
passed=$(gh run list --workflow ci.yml --branch main --event push --commit "$source" \
  --status success --limit 1 --json databaseId --jq length)
[[ "$passed" == 1 ]] || fail "CI has not passed on $source"

newer() {
  local candidate reference i
  IFS=. read -r -a candidate <<< "${1#v}"
  IFS=. read -r -a reference <<< "${2#v}"
  for i in 0 1 2; do
    if (( candidate[i] != reference[i] )); then
      (( candidate[i] > reference[i] ))
      return
    fi
  done
  return 1
}
latest=$(git for-each-ref --sort=-version:refname --count=1 --format='%(refname:strip=3)' 'refs/tags/core/v*')
[[ -z "$latest" ]] || newer "$version" "$latest" || fail "$version must be greater than $latest"

temporary=$(mktemp -d "${TMPDIR:-/tmp}/scope-release.XXXXXX")
trap 'chmod -R u+w "$temporary"; rm -rf -- "$temporary"' EXIT
proxy="file://$(go env GOMODCACHE)/cache/download,$(go env GOPROXY)"
goroot=$(go env GOROOT)

# Scope modules resolve from the local tags; a private module cache keeps an
# unpublished version out of the developer's cache, where an aborted release
# could otherwise leave content the published tag does not have. Running the
# selected toolchain directly keeps it from being downloaded into that cache.
release_env() {
  env PATH="$goroot/bin:$PATH" GOTOOLCHAIN=local \
    GOENV=off GOFLAGS=-modcacherw GOMODCACHE="$temporary/modcache" GOPROXY="$proxy" \
    GONOPROXY=github.com/Tangerg/scope GONOSUMDB=github.com/Tangerg/scope \
    GIT_CONFIG_COUNT=1 \
    GIT_CONFIG_KEY_0="url.file://$root/.insteadOf" \
    GIT_CONFIG_VALUE_0=https://github.com/Tangerg/scope \
    "$@"
}

pin() {
  local dir=$1 peer
  local edits=()
  for peer in $2; do
    edits+=("-require=$peer@$version")
  done
  if (( ${#edits[@]} )); then
    release_env GOWORK=off go -C "$dir" mod edit "${edits[@]}"
  fi
  release_env GOWORK=off go -C "$dir" mod tidy
}

layers=$(awk -F '\t' 'END { print $1 }' <<< "$plan")
for ((layer = 0; layer <= layers; layer++)); do
  printf 'release: pinning layer %d to %s\n' "$layer" "$version"
  pids=()
  failed=0
  while IFS=$'\t' read -r planned _ dir requires; do
    [[ "$planned" == "$layer" ]] || continue
    pin "$dir" "$requires" </dev/null &
    pids+=("$!")
    if (( ${#pids[@]} == 8 )); then
      wait "${pids[0]}" || failed=1
      pids=("${pids[@]:1}")
    fi
  done <<< "$plan"
  for pid in "${pids[@]}"; do
    wait "$pid" || failed=1
  done
  (( failed == 0 )) || fail "pinning layer $layer failed"

  # go.work.sum projects the pinned graph minus the sums member go.sum files
  # already record, so a pin that changes either must carry the projection.
  release_env GOWORK="$root/go.work" go list -m all >/dev/null
  paths=()
  if [[ -f go.work.sum ]]; then
    paths+=(go.work.sum)
  fi
  while IFS=$'\t' read -r planned _ dir _; do
    [[ "$planned" == "$layer" ]] || continue
    paths+=("$dir/go.mod")
    if [[ -f "$dir/go.sum" ]]; then
      paths+=("$dir/go.sum")
    fi
  done <<< "$plan"
  git add -- "${paths[@]}"
  if ! git diff --cached --quiet; then
    git commit -q -m "chore(release): pin layer $layer modules to $version"
  fi
  while IFS=$'\t' read -r planned module dir _; do
    [[ "$planned" != "$layer" ]] || git tag -a "$dir/$version" -m "Release $module $version"
  done <<< "$plan"
done
status=$(git status --porcelain)
[[ -z "$status" ]] || fail "pinning left uncommitted changes"

# CI starts on the branch update and resolves the pinned requirements, so the
# branch and every tag must become visible together.
refs=(refs/heads/main:refs/heads/main)
while IFS=$'\t' read -r _ _ dir _; do
  refs+=("refs/tags/$dir/$version:refs/tags/$dir/$version")
done <<< "$plan"
git push --atomic origin "${refs[@]}"
publish
printf 'release: published %s for %d modules\n' "$version" "$modules"
