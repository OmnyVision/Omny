#!/usr/bin/env bash
set -euo pipefail
baseline=${BASELINE_SHA:?Set BASELINE_SHA locally or configure OMNY_PROTO_BASELINE_SHA in CI}
if [[ ! "$baseline" =~ ^[0-9a-f]{40}$ ]] || ! git cat-file -e "$baseline^{commit}" 2>/dev/null; then
  echo "Unavailable contract baseline: $baseline" >&2
  exit 1
fi
echo "Go API baseline: $baseline"
root=$PWD
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
git archive "$baseline" -- go.mod go.sum gateway proxy | tar -x -C "$scratch"
export GOWORK=off LC_ALL=C
(cd "$scratch" && go run "$root/verify/goapi/main.go") > "$scratch/old"
go run ./verify/goapi > "$scratch/current"
comm -23 "$scratch/old" "$scratch/current" > "$scratch/missing"
if [[ -s "$scratch/missing" ]]; then
  echo "Removed or changed Go API:" >&2
  cat "$scratch/missing" >&2
  exit 1
fi
