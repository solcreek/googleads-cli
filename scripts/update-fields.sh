#!/usr/bin/env bash
# Regenerates testdata/fields.json: which fields Google says a query can select
# from each resource that the commands read or create, and their types. The tests
# check every built-in query, every created object and every made-up answer against it.
#
#   scripts/update-fields.sh v26
#
# Requires curl, jq and awk.
set -euo pipefail

version="${1:?usage: $0 v26}"
resources=(customer campaign campaign_budget ad_group campaign_search_term_view smart_campaign_search_term_view recommendation geo_target_constant language_constant campaign_criterion ad_group_criterion ad_group_ad asset campaign_asset)

cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for r in "${resources[@]}"; do
  curl -fsSL --max-time 60 "https://developers.google.com/google-ads/api/fields/$version/$r.md.txt" -o "$tmp/$r.md" &
done
wait

for r in "${resources[@]}"; do
  # First a table that names other resources, then a section per field.
  awk -v r="$r" '
    /^\| / && !/^\| \[/ { attributed = /^\| Attributed resources/ }
    /^\| \[/ && attributed { split($0, p, /[][]/); print r "\tattributed\t" p[2] }
    /^## / { attributed = 0; field = $2 }
    field && match($0, /Data Type`[A-Z0-9_]+`/) { print r "\tfields\t" field "\t" substr($0, RSTART + 10, RLENGTH - 11); field = "" }
  ' "$tmp/$r.md"
done | jq -Rn --arg version "$version" '
  reduce (inputs | split("\t")) as [$r, $kind, $value, $type] ({version: $version, resources: {}};
    if $type then .resources[$r].fields[$value] = $type else .resources[$r].attributed += [$value] end)' > testdata/fields.json
jq -r '.resources | to_entries[] | "\(.key): \(.value.fields | length) fields"' testdata/fields.json
