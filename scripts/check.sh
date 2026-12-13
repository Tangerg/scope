#!/usr/bin/env bash
# Workspace check runner, and the only declaration of the check set: CI runs
# this default rather than naming checks itself, so a check cannot reach one
# and miss the other. Coverage measurement and budgets have one owner.
#
# Usage:
#   scripts/check.sh                       # run the complete default set
#   scripts/check.sh build vet test        # subset
#   scripts/check.sh isolate               # check hygiene and behavior without go.work
#   scripts/check.sh candidate             # check current sources as independent modules
#   FAST=1 scripts/check.sh                # skip govulncheck (slowest)
#   MODULE=core scripts/check.sh           # Core module only
#   MODULE="core agent" scripts/check.sh   # several workspace modules
#   CHECK_SCOPE=module scripts/check.sh    # default module checks only
#   CHECK_SCOPE=workspace scripts/check.sh # default workspace checks only
#   CHECK_SCOPE=release scripts/check.sh   # resolve pinned imports and run examples
#
# The default set has two scopes. Module checks run once per selected module;
# workspace checks prepare the whole workspace once for every selected module.
# CI runs each scope in its own job, so the candidate workspace is prepared
# once per run rather than once per module.
#
# Required tools:
#   go             — the version in go.work
#   golangci-lint, govulncheck — scripts/install-check-tools.sh
#   jq             — used to parse vulnerability findings
#   rg             — required by tools filesystem contracts
set -euo pipefail

cd "$(dirname "$0")/.."

ROOT=$PWD

# Only a clean, unfiltered run of the default checks can attest to a commit.
# Invalidate the previous result before starting, including on interruption.
verified=
if [[ $# == 0 && -z "${MODULE:-}${CHECK_SCOPE:-}" && ${FAST:-0} != 1 ]] &&
  [[ "$(git rev-parse --show-toplevel 2>/dev/null)" == "$PWD" ]]; then
  receipt=$(git rev-parse --git-path scope-full-check)
  rm -f "$receipt"
  flags=$(go env GOFLAGS)
  workspace=$(go env GOWORK)
  dirty=$(git status --porcelain --untracked-files=normal)
  if [[ -z "$flags$dirty" && "$workspace" -ef "$ROOT/go.work" ]]; then
    verified=$(git rev-parse HEAD)
  fi
fi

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
    known=0
    for workspace_module in "${MODULES[@]}"; do
      if [[ "$workspace_module" == "$requested" ]]; then
        known=1
        break
      fi
    done
    if [[ $known -eq 0 ]]; then
      echo "unknown workspace module: $requested" >&2
      exit 2
    fi
    selected+=("$requested")
  done
  MODULES=("${selected[@]}")
fi

MODULE_DEFAULTS=(build vet test race integration-compile bench tidy isolate lint coverage vuln)
WORKSPACE_DEFAULTS=(candidate)
if [[ $# -eq 0 ]]; then
  case "${CHECK_SCOPE:-}" in
    "") CHECKS=("${WORKSPACE_DEFAULTS[@]}" "${MODULE_DEFAULTS[@]}") ;;
    module) CHECKS=("${MODULE_DEFAULTS[@]}") ;;
    workspace) CHECKS=("${WORKSPACE_DEFAULTS[@]}") ;;
    release) CHECKS=(pins) ;;
    *) echo "unknown CHECK_SCOPE: $CHECK_SCOPE" >&2; exit 2 ;;
  esac
else
  CHECKS=("$@")
fi

# FAST skips only govulncheck, which accesses the vulnerability database.
if [[ "${FAST:-0}" == "1" ]]; then
  FAST_CHECKS=()
  for check in "${CHECKS[@]}"; do
    [[ "$check" == "vuln" ]] || FAST_CHECKS+=("$check")
  done
  CHECKS=("${FAST_CHECKS[@]}")
fi

candidate_selected=0
MODULE_CHECKS=()
for check in "${CHECKS[@]}"; do
  if [[ "$check" == "candidate" ]]; then
    candidate_selected=1
  else
    MODULE_CHECKS+=("$check")
  fi
done

# The first vuln check fills this directory with one database snapshot and every
# later module in the pass reads the same copy.
if [[ " ${MODULE_CHECKS[*]-} " == *" vuln "* ]]; then
  VULN_DB_DIR=$(mktemp -d)
  trap 'rm -rf "$VULN_DB_DIR"' EXIT
  export VULN_DB_DIR
fi

run_in_module() {
  local mod=$1
  local check=$2
  echo "── $mod ── $check"
  case "$check" in
    build) (cd "$mod" && go build -o /dev/null ./...) ;;
    vet)   (cd "$mod" && go vet "${MODULE_PACKAGES[@]}") ;;
    integration-compile) (cd "$mod" && go test -tags=integration -run '^$' ./...) ;;
    test)
      if [[ "$mod" == "dev/repoarch" ]]; then
        go run ./dev/repoarch/cmd/vectorstorematrix -check || return 1
      fi
      (cd "$mod" && go test -count=1 "${MODULE_PACKAGES[@]}")
      ;;
    bench) (cd "$mod" && go test -run '^$' -bench . -benchtime=1x "${MODULE_PACKAGES[@]}") ;;
    race)  (cd "$mod" && go test -race -count=1 "${MODULE_PACKAGES[@]}") ;;
    tidy)  (cd "$mod" && go mod tidy -diff) ;;
    isolate)
      (cd "$mod" && GOWORK=off go mod tidy -diff && GOWORK=off go test -count=1 ./...)
      ;;
    pins)
      # Resolve the actual peer tags independently, then execute the consumers.
      if [[ "$mod" == examples ]]; then
        # Each release has a private module cache. Its temporary path should
        # not invalidate compiled, unchanged third-party dependencies.
        (cd "$mod" && GOWORK=off go test -trimpath -mod=readonly -count=1 ./...)
      else
        (cd "$mod" && GOWORK=off go list -mod=readonly -deps -test ./... >/dev/null)
      fi
      ;;
    lint)  (cd "$mod" && golangci-lint run --allow-parallel-runners --config="$ROOT/.golangci.yml" ./...) ;;
    coverage) "$ROOT/scripts/check-coverage.sh" "$mod" ;;
    vuln)  "$ROOT/scripts/check-vulnerabilities.sh" "$mod" ;;
    *) echo "unknown check: $check" >&2; return 2 ;;
  esac
}

run_modules() {
  local first=$1 stride=$2 i mod check packages package
  shift 2
  local failed=() needs_packages=0
  for check in "$@"; do
    case "$check" in
      build|vet|test|bench|race) needs_packages=1 ;;
    esac
  done
  for ((i = first; i < ${#MODULES[@]}; i += stride)); do
    mod=${MODULES[i]}
    MODULE_PACKAGES=()
    if [[ $needs_packages -eq 1 ]]; then
      if ! packages=$(scripts/module-packages.sh "$mod"); then
        failed+=("$mod/packages")
        continue
      fi
      while IFS= read -r package; do
        [[ -z "$package" ]] || MODULE_PACKAGES+=("$package")
      done <<< "$packages"
      if [[ ${#MODULE_PACKAGES[@]} -eq 0 ]]; then
        echo "$mod: no Go packages found" >&2
        failed+=("$mod/packages")
        continue
      fi
    fi
    for check in "$@"; do
      if ! run_in_module "$mod" "$check"; then
        failed+=("$mod/$check")
      fi
    done
  done
  if [[ ${#failed[@]} -gt 0 ]]; then
    printf 'FAILED: %s\n' "${failed[@]}" >&2
    return 1
  fi
}

run_candidate() {
  echo "── workspace ── candidate"
  "$ROOT/scripts/check-candidate.sh" "${MODULES[@]}" || { echo "FAILED: workspace/candidate" >&2; return 1; }
}

completed_checks=$((candidate_selected + ${#MODULES[@]} * ${#MODULE_CHECKS[@]}))
failed=0
if (( ${#MODULES[@]} > 1 && ${#MODULE_CHECKS[@]} > 0 )); then
  # Each module belongs to one worker. A single vulnerability pass owns its
  # database snapshot, and the candidate has its own copy of the workspace.
  if [[ "${CHECK_SCOPE:-}" != release ]]; then export GOMAXPROCS=${GOMAXPROCS:-2}; fi
  jobs=()
  if (( candidate_selected )); then
    run_candidate &
    jobs+=("$!")
  fi
  parallel=()
  for check in "${MODULE_CHECKS[@]}"; do
    if [[ "$check" == vuln ]]; then
      run_modules 0 1 vuln &
      jobs+=("$!")
    else
      parallel+=("$check")
    fi
  done
  if (( ${#parallel[@]} )); then
    workers=4
    for ((n = 0; n < workers && n < ${#MODULES[@]}; n++)); do
      run_modules "$n" "$workers" "${parallel[@]}" &
      jobs+=("$!")
    done
  fi
  for pid in "${jobs[@]}"; do
    wait "$pid" || failed=1
  done
else
  if (( candidate_selected )); then run_candidate || failed=1; fi
  if (( ${#MODULE_CHECKS[@]} )); then run_modules 0 1 "${MODULE_CHECKS[@]}" || failed=1; fi
fi
(( failed == 0 )) || exit 1

if [[ -n "$verified" ]]; then
  dirty=$(git status --porcelain --untracked-files=normal)
  head=$(git rev-parse HEAD)
  if [[ -z "$dirty" && "$head" == "$verified" ]]; then
    printf '%s\n' "$verified" > "$receipt"
  fi
fi
echo
echo "all green ($completed_checks checks)"
