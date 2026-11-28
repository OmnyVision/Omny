#!/usr/bin/env bash
set -euo pipefail
for policy in WIRE FILE; do
  echo "Checking protobuf $policy compatibility"
  buf breaking "$2" --against "$1" --config "{\"version\":\"v2\",\"breaking\":{\"use\":[\"$policy\"]}}"
done
