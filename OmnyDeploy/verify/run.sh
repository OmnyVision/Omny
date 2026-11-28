#!/usr/bin/env bash
set -euo pipefail
profile=${1:?expected smoke or recovery}
deploy=$(cd "$(dirname "$0")/.." && pwd)
if [[ $(basename "$deploy") != omny-deploy ]]; then
  temporary=$(mktemp -d)
  trap 'rm -rf "$temporary"' EXIT
  export OMNY_LOCAL_ROOT="$(dirname "$deploy")"
  export OMNY_BUILD_ROOT="$temporary"
fi
bash "$deploy/verify/checkout.sh"
GOWORK=off python3 "$deploy/verify/stand.py" "$profile"
