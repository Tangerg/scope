#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 2 ]]; then
  echo "usage: $0 <base-revision> <head-revision>" >&2
  exit 2
fi

root=$(cd "$(dirname "$0")/.." && pwd)
exec env GOWORK=off go -C "$root/dev/repoarch" run "$root/scripts/workspace.go" affected "$root" "$@"
