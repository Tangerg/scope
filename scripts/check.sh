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
    build)
      if [[ ${#MODULE_BUILD_PACKAGES[@]} -eq 0 ]]; then
        echo "$mod: test-only module; no production package to build"
      elif [[ ${#MODULE_BUILD_PACKAGES[@]} -eq 1 ]] &&
        [[ $(cd "$mod" && go list -f '{{.Name}}' "${MODULE_BUILD_PACKAGES[0]}") == "main" ]]; then
        (cd "$mod" && go build -o /dev/null "${MODULE_BUILD_PACKAGES[0]}")
      else
        (cd "$mod" && go build "${MODULE_BUILD_PACKAGES[@]}")
      fi
      ;;
    vet)   (cd "$mod" && go vet "${MODULE_PACKAGES[@]}") ;;
    integration-compile) (cd "$mod" && go test -tags=integration -run '^$' ./...) ;;
    test)
      if [[ "$mod" == "dev/repoarch" ]]; then
        go run scripts/vectorstore-matrix.go -check || return 1
      fi
      (cd "$mod" && go test -count=1 "${MODULE_PACKAGES[@]}")
      ;;
    bench) (cd "$mod" && go test -run '^$' -bench . -benchtime=1x "${MODULE_PACKAGES[@]}") ;;
    race)  (cd "$mod" && go test -race -count=1 "${MODULE_PACKAGES[@]}") ;;
    tidy)  (cd "$mod" && go mod tidy -diff) ;;
    isolate)
      (cd "$mod" && GOWORK=off go mod tidy -diff && GOWORK=off go test -count=1 ./...)
      ;;
    lint)  (cd "$mod" && golangci-lint run --allow-parallel-runners --config="$ROOT/.golangci.yml" ./...) ;;
    coverage) "$ROOT/scripts/check-coverage.sh" "$mod" ;;
    vuln)  "$ROOT/scripts/check-vulnerabilities.sh" "$mod" ;;
    *) echo "unknown check: $check" >&2; return 2 ;;
  esac
}

failed=()
completed_checks=0
# Candidate preparation owns the whole dependency graph, even for one consumer.
if [[ $candidate_selected -eq 1 ]]; then
  echo "── workspace ── candidate"
  if ! "$ROOT/scripts/check-candidate.sh" "${MODULES[@]}"; then
    failed+=("workspace/candidate")
  fi
  completed_checks=$((completed_checks + 1))
fi
for mod in "${MODULES[@]}"; do
  [[ ${#MODULE_CHECKS[@]} -gt 0 ]] || break
  MODULE_PACKAGES=()
  MODULE_BUILD_PACKAGES=()
  needs_packages=0
  needs_buildable_packages=0
  for check in "${MODULE_CHECKS[@]}"; do
    case "$check" in
      build|vet|test|bench|race) needs_packages=1 ;;
    esac
    [[ "$check" == "build" ]] && needs_buildable_packages=1
  done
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
    if [[ $needs_buildable_packages -eq 1 ]]; then
      if ! build_packages=$(scripts/module-packages.sh --buildable "$mod"); then
        failed+=("$mod/build-packages")
        continue
      fi
      while IFS= read -r package; do
        [[ -z "$package" ]] || MODULE_BUILD_PACKAGES+=("$package")
      done <<< "$build_packages"
    fi
  fi
  for check in "${MODULE_CHECKS[@]}"; do
    [[ -z "$check" ]] && continue
    if ! run_in_module "$mod" "$check"; then
      failed+=("$mod/$check")
    fi
    completed_checks=$((completed_checks + 1))
  done
done

if [[ ${#failed[@]} -gt 0 ]]; then
  echo
  echo "FAILED:"
  printf '  %s\n' "${failed[@]}"
  exit 1
fi

echo
echo "all green ($completed_checks checks)"
