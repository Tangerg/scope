#!/usr/bin/env bash
# Check the tools module on macOS. Run it before a release, because the CI that
# scripts/release.sh requires has no macOS runner.
set -euo pipefail

[[ $(uname -s) == Darwin ]] || { echo "this check needs macOS" >&2; exit 2; }

root=$(cd "$(dirname "$0")/.." && pwd)
MODULE=tools "$root/scripts/check.sh"
cd "$root/tools"
go test -race -v -count=10 -run '^TestGroupCleanupAcceptsAnExitedGroup$' ./process
