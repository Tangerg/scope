#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
module=${1:-}

if [[ -z "$module" ]]; then
  echo "usage: $0 <workspace-module>" >&2
  exit 2
fi

workspace_modules=$("$root/scripts/workspace-modules.sh")
known=0
while IFS= read -r workspace_module; do
  if [[ "$workspace_module" == "$module" ]]; then
    known=1
  fi
done <<< "$workspace_modules"
if [[ $known -eq 0 ]]; then
  echo "unknown workspace module: $module" >&2
  exit 2
fi

cd "$root/$module"
exec go list ./...
