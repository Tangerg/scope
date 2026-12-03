#!/usr/bin/env bash
# Refresh the embedded model catalog from its two upstream sources, report what
# moved, and run the module's checks.
#
# Usage:
#   scripts/update-model-catalog.sh
#   scripts/update-model-catalog.sh -source ./api.json -ladders ./catwalk.json
#
# The two sources own disjoint facts: models.dev decides which models exist and
# carries every field but the reasoning effort ladder, catwalk carries the
# ladder. models/catalog/internal/generator owns the split and its guards.
#
# The generator publishes one snapshot after mapping every provider. Review
# the summary and the changed data together with any generator input changes.
#
# Required tools: go, jq.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
catalog_dir=$root/models/catalog

fail() {
  printf 'update-model-catalog: %s\n' "$*" >&2
  exit 1
}

command -v jq >/dev/null 2>&1 || fail 'jq is required'
[[ -f "$catalog_dir/cmd/generate/main.go" ]] || fail "no generator command at $catalog_dir/cmd/generate/main.go"

# Snapshot paths are resolved against the caller's directory, not the module the
# generator has to run in.
generator_args=()
while [[ $# -gt 0 ]]; do
  case "$1" in
    -source | -ladders)
      [[ $# -ge 2 ]] || fail "$1 needs a value"
      value=$2
      case "$value" in
        http://* | https://* | /*) ;;
        *) value=$PWD/$value ;;
      esac
      generator_args+=("$1" "$value")
      shift 2
      ;;
    *) fail "unknown argument: $1 (accepts -source and -ladders)" ;;
  esac
done

snapshot=$catalog_dir/catalog.json
previous=$(mktemp)
trap 'rm -f "$previous"' EXIT
cp "$snapshot" "$previous"

printf '── regenerating models/catalog\n'
(cd "$catalog_dir" && go run ./cmd/generate ${generator_args[@]+"${generator_args[@]}"}) >/dev/null ||
  fail 'generation failed'

# Include providers retired by this generation in the same comparison as new ones.
rows=$(jq -nr --slurpfile before "$previous" --slurpfile after "$snapshot" '
  def ladders: map(select(.reasoning.levels | length > 0)) | length;
  $before[0] as $old | $after[0] as $new |
  ($old + $new | keys[]) as $id |
  ($old[$id] // []) as $was | ($new[$id] // []) as $now |
  ($was | map(.id)) as $oldIDs | ($now | map(.id)) as $newIDs |
  [$id, ($was|length), ($now|length), ($was|ladders), ($now|ladders),
   (($newIDs - $oldIDs)|length), (($oldIDs - $newIDs)|length)] | @tsv')

total_before=0 total_after=0 ladders_before=0 ladders_after=0 added_total=0 removed_total=0
printf '\n%-16s %-18s %-18s %s\n' provider models ladders 'added / retired'
while IFS=$'\t' read -r provider models_was models_now ladders_was ladders_now added removed; do
  total_before=$((total_before + models_was))
  total_after=$((total_after + models_now))
  ladders_before=$((ladders_before + ladders_was))
  ladders_after=$((ladders_after + ladders_now))
  added_total=$((added_total + added))
  removed_total=$((removed_total + removed))
  if [[ "$added" != 0 || "$removed" != 0 || "$ladders_was" != "$ladders_now" ]]; then
    printf '%-16s %-18s %-18s +%s / -%s\n' \
      "$provider" "$models_was -> $models_now" "$ladders_was -> $ladders_now" "$added" "$removed"
  fi
done <<< "$rows"
printf '%-16s %-18s %-18s +%s / -%s\n' \
  TOTAL "$total_before -> $total_after" "$ladders_before -> $ladders_after" "$added_total" "$removed_total"

missing=$(jq '[.[][] | select(.reasoning.supported and (.reasoning.levels | length == 0) and (.deprecated | not))] | length' "$snapshot")
printf '\n%s reasoning models carry no effort ladder (neither source publishes one)\n' "$missing"

printf '\n── checking models/catalog\n'
(cd "$root" && MODULE=models/catalog scripts/check.sh)

printf '\nreview with: git diff --stat models/catalog\n'
