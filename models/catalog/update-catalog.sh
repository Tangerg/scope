#!/usr/bin/env bash
# Refresh the embedded model catalog from models.dev, report what
# moved, and run the module's checks.
#
# Usage:
#   models/catalog/update-catalog.sh
#   models/catalog/update-catalog.sh -source ../models.dev/packages/web/dist
#
# A local source is the models.dev static build directory containing both API views.
# The generator publishes one snapshot after mapping every provider. Review
# the summary and the changed data together with any generator input changes.
#
# Required tools: go, jq.
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
catalog_dir=$root/models/catalog

fail() {
  printf 'update-catalog: %s\n' "$*" >&2
  exit 1
}

command -v jq >/dev/null 2>&1 || fail 'jq is required'
[[ -f "$catalog_dir/cmd/generate/main.go" ]] || fail "no generator command at $catalog_dir/cmd/generate/main.go"

# Resolve a local build before entering the generator module.
generator_args=()
if (( $# > 0 )); then
  [[ $# == 2 && $1 == -source && -n "${2:-}" ]] || fail 'usage: models/catalog/update-catalog.sh [-source URL_OR_BUILD_DIRECTORY]'
  source_location=$2
  case "$source_location" in
    http://* | https://* | /*) ;;
    *) source_location=$PWD/$source_location ;;
  esac
  generator_args=(-source "$source_location")
fi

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
printf '\n%s reasoning models carry no effort ladder in the models.dev native view\n' "$missing"

printf '\n── checking models/catalog\n'
(cd "$root" && MODULE=models/catalog scripts/check.sh)

printf '\nreview with: git diff --stat models/catalog\n'
