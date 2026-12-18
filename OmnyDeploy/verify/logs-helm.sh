#!/usr/bin/env bash
set -euo pipefail
chart="$(dirname "$0")/../helm/omny"
basic="postgres.password=test,server.jwtSecret=test,frontend.enabled=true"
logs="logs.credentialsSecret=db,logs.tlsSecret=tls,logs.image=omny-logs:ci,logs.serverTLSSecret=server-tls,logs.serverConfigSecret=server-config"
for enabled in false true; do
  for direct in false true; do
    rendered=$(helm template lab "$chart" --set "$basic,$logs" \
      --set "logs.enabled=$enabled,logs.directReads=$direct" --show-only templates/frontend.yaml)
    if [[ $enabled/$direct == true/true ]]; then
      grep -q 'name: OMNY_LOGS_ADDRESS' <<<"$rendered"
      grep -q -- '-logs:8080' <<<"$rendered"
    elif grep -q 'name: OMNY_LOGS_ADDRESS' <<<"$rendered"; then
      echo "unexpected Logs address for $enabled/$direct" >&2
      exit 1
    fi
    echo "Helm logs enabled=$enabled direct=$direct PASS"
  done
done
