#!/usr/bin/env bash
set -euo pipefail
umask 077
cd "$(dirname "$0")/../.."
chart=OmnyDeploy/helm/omny
legacy=${1:?pass the extracted v0.2.1 chart}
for tool in helm docker kubectl kind jq python3 openssl; do command -v "$tool" >/dev/null; done
python3 -c 'import sys; sys.exit(sys.version_info < (3, 10))'
helm lint "$legacy" --set postgres.password=test,server.jwtSecret=test
marker=$(openssl rand -hex 16)
[[ $marker =~ ^[0-9a-f]{32}$ ]]
cluster="omny-pg-${marker:0:16}"
ctx=kind-$cluster
image=timescale/timescaledb:2.16.1-pg16
export KIND_EXPERIMENTAL_PROVIDER=docker KIND_EXPERIMENTAL_DOCKER_NETWORK="$cluster"
clusters=$(kind get clusters)
if grep -Fxq "$cluster" <<<"$clusters"; then exit 1; fi
docker info >/dev/null
if ! docker image inspect "$image" >/dev/null 2>&1; then docker pull "$image"; fi
scratch=$(mktemp -d)
export KUBECONFIG="$scratch/config" HELM_DRIVER=secret
unset HELM_KUBEAPISERVER HELM_KUBECONTEXT HELM_KUBETOKEN HELM_KUBECAFILE HELM_KUBEASUSER HELM_KUBEASGROUPS HELM_KUBEINSECURE_SKIP_TLS_VERIFY HELM_KUBETLS_SERVER_NAME
k=(kubectl --context "$ctx" --request-timeout=30s)
ns=
uid=
node=
network=
cleanup() {
  local rc=$? current nodes failed=0
  set +e
  if [[ -n $uid ]]; then
    current=$("${k[@]}" get namespace "$ns" -o jsonpath='{.metadata.uid}')
    if [[ $current == "$uid" ]]; then
      if ((rc)); then
        "${k[@]}" -n "$ns" get pods,pvc,deploy
        "${k[@]}" -n "$ns" get events -o custom-columns=TYPE:.type,REASON:.reason | tail -20
      fi
      "${k[@]}" delete namespace "$ns" --wait=false || failed=1
    else
      echo "Namespace identity changed, refusing cleanup" >&2
      exit 1
    fi
  fi
  if [[ -n $network ]]; then
    nodes=$(docker ps -aq --no-trunc --filter "label=io.x-k8s.kind.cluster=$cluster") || failed=1
    if [[ -n $nodes ]]; then
      current=$(docker inspect --format '{{.Id}}' "$cluster-control-plane")
      if [[ $nodes == "$current" && $current == "${node:-$current}" ]] &&
         [[ $(docker network inspect "$network" --format '{{.Name}}') == "$cluster" ]]; then
        kind delete cluster --name "$cluster" || failed=1
      else
        echo "Unexpected cluster identity" >&2
        failed=1
      fi
    fi
    if docker network inspect "$network" >/dev/null 2>&1; then docker network rm "$network" || failed=1; fi
    nodes=$(docker ps -aq --filter "label=io.x-k8s.kind.cluster=$cluster") || failed=1
    [[ -z $nodes ]] || failed=1
  fi
  rm -f "$scratch/config"
  rmdir "$scratch" || failed=1
  if ((failed)); then echo "Cleanup failed for $cluster" >&2; ((rc)) || rc=1; fi
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT TERM
network=$(docker network create "$cluster")
kind create cluster --name "$cluster" --kubeconfig "$KUBECONFIG" --image kindest/node:v1.32.2 --wait 180s
node=$(docker inspect --format '{{.Id}}' "$cluster-control-plane")
[[ $(kubectl config current-context) == "$ctx" ]]
"${k[@]}" wait --for=condition=Ready nodes --all --timeout=90s
"${k[@]}" get nodes -o custom-columns=ARCH:.status.nodeInfo.architecture,VERSION:.status.nodeInfo.kubeletVersion
"${k[@]}" get storageclass
"${k[@]}" -n local-path-storage rollout status deployment/local-path-provisioner --timeout=90s
docker image save "$image" | docker exec -i "$node" ctr -n k8s.io images import -
identity=$(echo '{"apiVersion":"v1","kind":"Namespace","metadata":{"generateName":"omny-pg-"}}' |
  "${k[@]}" create -f - -o json | jq -er '[.metadata.name,.metadata.uid]|@tsv')
read -r ns uid <<<"$identity"
[[ $ns == omny-pg-* && -n $uid ]]
echo "namespace=$ns uid=$uid"
python3 -u OmnyDeploy/verify/postgres_cluster.py "$ctx" "$ns" "$uid" "$chart" "$legacy" "$marker"
