#!/usr/bin/env bash
# Build exactly the sources named in the release manifest. Supports both repo layouts.
set -euo pipefail
deploy=$(cd "$(dirname "$0")/.." && pwd)
source_root=$(dirname "$deploy")
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
tag=${OMNY_RELEASE_TAG:?set the image release tag}
if [[ $(git -C "$deploy" rev-parse --show-toplevel) == "$source_root" ]]; then
  rev=${OMNY_RELEASE_REVISION:?set the full monorepo commit ID}
  [[ $rev =~ ^[0-9a-f]{40}$ ]]
  git -C "$source_root" archive "$rev" OmnyLogs OmnyServer OmnyFrontend OmnyPkg OmnyProto OmnyAgent OmnyProxy | tar -xf - -C "$stage"
  echo "Omny release $rev"
else
  while read -r dir repo variable; do
    rev=${!variable:?set revision from release manifest}
    [[ $rev =~ ^[0-9a-f]{40}$ ]]
    echo "$dir $repo $rev"
  done < "$deploy/verify/logs-revisions.tsv" > "$stage/revisions.tsv"
  OMNY_BUILD_ROOT="$stage" OMNY_LOCAL_ROOT="$source_root" OMNY_REVISION_FILE="$stage/revisions.tsv" bash "$deploy/verify/checkout.sh"
  cat "$stage/revisions.tsv"
fi
docker build -t "omny-server:$tag" -f "$stage/OmnyServer/Dockerfile" "$stage"
docker build -t "omny-logs:$tag" -f "$stage/OmnyLogs/Dockerfile" "$stage"
docker build -t "omny-frontend:$tag" "$stage/OmnyFrontend"
docker build -t "omny-agent:$tag" -f "$stage/OmnyAgent/Dockerfile" "$stage"
docker build -t "omny-proxy:$tag" -f "$stage/OmnyProxy/Dockerfile" "$stage"
