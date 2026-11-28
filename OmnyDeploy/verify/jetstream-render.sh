#!/usr/bin/env bash
set -euo pipefail
chart=$(cd "$(dirname "$0")/../helm/omny" && pwd)
check() {
  local mode=$1
  shift
  helm template probe "$chart" -s templates/nats.yaml --set postgres.password=test,server.jwtSecret=test "$@" |
    yq eval -N -o=json -I=0 '.' - |
    jq -se --arg mode "$mode" '
      (map(select(.kind == "PersistentVolumeClaim"))) as $claims |
      (map(select(.kind == "Deployment")) | first.spec) as $deploy |
      $deploy.template.spec as $pod |
      ($mode == "managed" or $mode == "class") as $managed |
      ($deploy.replicas == 1 and $deploy.strategy.type == "Recreate") and
      (if $managed then
        ($claims | length) == 1 and
        $claims[0].metadata.name == "probe-nats-data" and
        $claims[0].metadata.annotations["helm.sh/resource-policy"] == "keep" and
        (if $mode == "class" then
          $claims[0].spec.storageClassName == "fast" and $claims[0].spec.resources.requests.storage == "3Gi"
        else
          ($claims[0].spec | has("storageClassName") | not) and $claims[0].spec.resources.requests.storage == "10Gi"
        end)
      else ($claims | length) == 0 end) and
      (if $mode == "ephemeral" then
        ($pod.volumes | length) == 0 and ($pod.containers[0].volumeMounts | length) == 0
      else
        $pod.volumes == [{name:"jetstream",persistentVolumeClaim:{claimName:(if $managed then "probe-nats-data" else "provided" end)}}] and
        $pod.containers[0].volumeMounts == [{name:"jetstream",mountPath:"/data"}]
      end)'
}
check managed
check class --set nats.persistence.storageClass=fast,nats.persistence.size=3Gi
check existing --set nats.persistence.existingClaim=provided
check ephemeral --set nats.persistence.enabled=false
