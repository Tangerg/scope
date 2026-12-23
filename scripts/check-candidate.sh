#!/usr/bin/env bash
# Test modules as a release would publish them: outside the workspace, with the
# current sources of the others as module downloads. The checkout stays as it
# is.
#
# Usage:
#   scripts/check-candidate.sh               # every module
#   scripts/check-candidate.sh examples rag  # several workspace modules
set -euo pipefail
root=$(git rev-parse --show-toplevel)
tmp_root=${TMPDIR:-/tmp}
tmp=$(mktemp -d "${tmp_root%/}/scope-candidate.XXXXXXXX")
trap 'chmod -R u+w "$tmp"; rm -rf -- "$tmp"' EXIT
mkdir -p "$tmp/tree" "$tmp/proxy"
GIT_INDEX_FILE="$tmp/index" git -C "$root" read-tree --empty
git -C "$root" ls-files --cached --others --exclude-standard -z |
  GIT_INDEX_FILE="$tmp/index" git -C "$root" update-index --add --remove -z --stdin
rev=$(GIT_INDEX_FILE="$tmp/index" git -C "$root" write-tree)
git -C "$root" archive "$rev" | tar -x -C "$tmp/tree"
version="v0.0.0-candidate.h$rev"
(cd "$tmp/tree/dev/repoarch" && GOWORK=off go build -o "$tmp/workspace" ./cmd/workspace)
"$tmp/workspace" stage "$tmp/tree" "$tmp/proxy" "$version" > "$tmp/modules"
modules=()
if (( $# == 0 )); then
  while IFS= read -r module; do modules+=("$module"); done < "$tmp/modules"
else
  modules=("$@")
fi
for mod in "${modules[@]}"; do
  if ! grep -Fqx -- "$mod" "$tmp/modules"; then echo "unknown workspace module: $mod" >&2; exit 2; fi
done
git -C "$tmp/tree" init -q
git -C "$tmp/tree" add -f -- .
# go build cannot stamp a binary in a repository without a commit.
export GOFLAGS="${GOFLAGS:+$GOFLAGS }-buildvcs=false"
export GOPROXY="file://$tmp/proxy,file://$(go env GOMODCACHE)/cache/download,$(go env GOPROXY)"
# go would download the selected toolchain again into an empty module cache.
export PATH="$(go env GOROOT)/bin:$PATH" GOTOOLCHAIN=local
export GOMODCACHE="$tmp/modcache" GOFLAGS="$GOFLAGS -modcacherw"
export GONOSUMDB="github.com/Tangerg/scope,$(go env GONOSUMDB)" GONOPROXY=none GOWORK=off
printf '%s\n' "${modules[@]}" > "$tmp/selected"
manifests="$tmp/selected"
if grep -Fxq -- dev/repoarch "$manifests"; then
  manifests="$tmp/modules"
fi
while IFS= read -r member; do
  (cd "$tmp/tree/$member" && go mod tidy)
done < "$manifests"
failed=()
for mod in "${modules[@]}"; do
  echo "candidate $version: $mod"
  if ! (cd "$tmp/tree/$mod" && go test -mod=readonly -count=1 ./...); then
    failed+=("$mod")
  fi
done
if [[ ${#failed[@]} -gt 0 ]]; then
  printf 'candidate checks failed: %s\n' "${failed[*]}" >&2
  exit 1
fi
