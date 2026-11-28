#!/usr/bin/env bash
set -euo pipefail
baseline=${BASELINE_SHA:?Set BASELINE_SHA locally or configure OMNY_PROTO_BASELINE_SHA in CI}
if [[ ! "$baseline" =~ ^[0-9a-f]{40}$ ]] || ! git cat-file -e "$baseline^{commit}" 2>/dev/null; then
  echo "Unavailable contract baseline: $baseline" >&2
  exit 1
fi
echo "Contract baseline: $baseline"
buf --version
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
mkdir "$scratch/baseline" "$scratch/current"
git archive "$baseline" -- '*.proto' | tar -x -C "$scratch/baseline"
cp -- *.proto "$scratch/current/"
bash verify/compare.sh "$scratch/baseline" "$scratch/current"
