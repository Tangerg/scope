#!/usr/bin/env bash
# Workspace check runner, and the only declaration of the check set: CI runs
# this default for each module rather than naming checks itself.
#
# Usage:
#   scripts/check.sh                       # every check for every module
#   scripts/check.sh build vet test        # subset
#   MODULE=core scripts/check.sh           # Core module only
#   MODULE="core agent" scripts/check.sh   # several workspace modules
#
# Required tools:
#   go             — the version in go.work
#   golangci-lint, govulncheck — scripts/install-check-tools.sh
set -euo pipefail

cd "$(dirname "$0")/.."

ROOT=$PWD

workspace_modules=$(scripts/workspace-modules.sh)
MODULES=()
while IFS= read -r module; do
  [[ -z "$module" ]] || MODULES+=("$module")
done <<< "$workspace_modules"

if [[ ${#MODULES[@]} -eq 0 ]]; then
  echo "no main modules found in go.work" >&2
  exit 1
fi

# MODULE selects workspace modules, separated by whitespace.
if [[ -n "${MODULE:-}" ]]; then
  selected=()
  for requested in $MODULE; do
    if [[ " ${MODULES[*]} " != *" $requested "* ]]; then
      echo "unknown workspace module: $requested" >&2
      exit 2
    fi
    selected+=("$requested")
  done
  MODULES=("${selected[@]}")
fi

ALL_CHECKS=(build vet test race tidy isolate lint vuln)
CHECKS=("$@")
if [[ ${#CHECKS[@]} -eq 0 ]]; then
  CHECKS=("${ALL_CHECKS[@]}")
fi
for check in "${CHECKS[@]}"; do
  if [[ " ${ALL_CHECKS[*]} " != *" $check "* ]]; then
    echo "unknown check: $check" >&2
    exit 2
  fi
done

# Isolation stages the whole workspace once and tests every selected module
# against it; every other check runs once per module.
isolate_selected=0
MODULE_CHECKS=()
for check in "${CHECKS[@]}"; do
  if [[ "$check" == isolate ]]; then
    isolate_selected=1
  else
    MODULE_CHECKS+=("$check")
  fi
done

run_in_module() {
  local mod=$1
  local check=$2
  echo "── $mod ── $check"
  case "$check" in
    build) (cd "$mod" && go build -o /dev/null ./...) ;;
    # No file excludes itself from integration builds, so the tagged pass
    # also type-checks every untagged file.
    vet)   (cd "$mod" && go vet -tags=integration ./...) ;;
    test)  (cd "$mod" && go test -count=1 ./...) ;;
    race)  (cd "$mod" && go test -race -count=1 ./...) ;;
    # Tidy reads published peers, which lack a package added since the last
    # release, and a release needs this check to pass first. -e reports such an
    # import and still fails on any manifest change; build and isolate resolve
    # the import from the current sources.
    tidy)  (cd "$mod" && go mod tidy -e -diff) ;;
    lint)  (cd "$mod" && golangci-lint run --allow-parallel-runners --config="$ROOT/.golangci.yml" ./...) ;;
    # Source mode fails only on vulnerable symbols the module can call.
    vuln)  (cd "$mod" && govulncheck ./...) ;;
    *) return 2 ;;
  esac
}

run_modules() {
  local first=$1 stride=$2 i check
  local failed=()
  for ((i = first; i < ${#MODULES[@]}; i += stride)); do
    for check in "${MODULE_CHECKS[@]}"; do
      if ! run_in_module "${MODULES[i]}" "$check"; then
        failed+=("${MODULES[i]}/$check")
      fi
    done
  done
  if [[ ${#failed[@]} -gt 0 ]]; then
    printf 'FAILED: %s\n' "${failed[@]}" >&2
    return 1
  fi
}

run_isolation() {
  echo "── workspace ── isolate"
  "$ROOT/scripts/check-candidate.sh" "${MODULES[@]}" || { echo "FAILED: workspace/isolate" >&2; return 1; }
}

jobs=()
if (( isolate_selected )); then
  run_isolation &
  jobs+=("$!")
fi
if (( ${#MODULE_CHECKS[@]} )); then
  # Each module belongs to one worker.
  workers=1
  if (( ${#MODULES[@]} > 1 )); then
    workers=4
    export GOMAXPROCS=${GOMAXPROCS:-2}
  fi
  for ((n = 0; n < workers && n < ${#MODULES[@]}; n++)); do
    run_modules "$n" "$workers" &
    jobs+=("$!")
  done
fi
failed=0
for pid in "${jobs[@]}"; do
  wait "$pid" || failed=1
done
(( failed == 0 )) || exit 1

echo
echo "all green ($((isolate_selected + ${#MODULES[@]} * ${#MODULE_CHECKS[@]})) checks)"
