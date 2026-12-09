#!/usr/bin/env bash
set -euo pipefail
deploy=$(cd "$(dirname "$0")/.." && pwd)
root=${OMNY_BUILD_ROOT:-$(dirname "$deploy")}
local_root=${OMNY_LOCAL_ROOT:-$root}
while read -r directory repository revision; do
  target="$root/$directory"
  if [[ -L "$target" ]]; then
    echo "Expected an independent checkout, found a symlink: $target" >&2
    exit 1
  fi
  if [[ ! -e "$target" ]]; then
    source="${OMNY_REPOSITORIES:-https://gitverse.ru/omny}/$repository.git"
    if [[ -z "${OMNY_REPOSITORIES:-}" && -d "$local_root/$repository/.git" ]]; then
      source="$local_root/$repository"
    fi
    git clone --no-checkout "$source" "$target"
    if ! git -C "$target" cat-file -e "$revision^{commit}"; then
      echo "$repository: pinned revision $revision unavailable in the cloned repository" >&2
      exit 1
    fi
    git -C "$target" checkout --detach "$revision"
  fi
  actual=$(git -C "$target" rev-parse HEAD)
  if [[ "$actual" != "$revision" ]]; then
    echo "$target: expected $revision, found $actual. Use a fresh checkout directory." >&2
    exit 1
  fi
  if [[ -n "$(git -C "$target" status --porcelain --untracked-files=normal)" ]]; then
    echo "$target: checkout contains local changes" >&2
    exit 1
  fi
  echo "$directory $revision"
done < "${OMNY_REVISION_FILE:-$deploy/verify/revisions.tsv}"
git -C "$deploy" rev-parse HEAD
