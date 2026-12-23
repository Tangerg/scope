#!/usr/bin/env bash
# Check the process, filesystem and shell contracts of the tools module on
# macOS. Run it on a Mac before a release: hosted macOS runners can stay
# unavailable for hours, so its workflow is separate from the CI that
# scripts/release.sh requires.
set -euo pipefail

[[ $(uname -s) == Darwin ]] || { echo "this check needs macOS" >&2; exit 2; }

root=$(cd "$(dirname "$0")/.." && pwd)
MODULE=tools "$root/scripts/check.sh"
cd "$root/tools"
go test -race -v -count=10 -run '^TestGroupCleanupAcceptsAnExitedGroup$' ./process
