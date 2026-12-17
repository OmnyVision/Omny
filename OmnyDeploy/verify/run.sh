#!/usr/bin/env bash
set -euo pipefail
profile=${1:?expected smoke or recovery}
deploy=$(cd "$(dirname "$0")/.." && pwd)
if [[ "$(git -C "$deploy" rev-parse --show-toplevel)" == "$(dirname "$deploy")" ]]; then
  export OMNY_BUILD_ROOT="$(dirname "$deploy")"
else
  if [[ $(basename "$deploy") != omny-deploy ]]; then
    temporary=$(mktemp -d)
    trap 'rm -rf "$temporary"' EXIT
    export OMNY_LOCAL_ROOT="$(dirname "$deploy")"
    export OMNY_BUILD_ROOT="$temporary"
  fi
  bash "$deploy/verify/checkout.sh"
fi
cd "$deploy"
GOWORK=off python3 -m verify.scenarios.stand "$profile"
