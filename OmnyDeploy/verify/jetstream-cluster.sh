#!/usr/bin/env bash
set -euo pipefail
chart=$(cd "$(dirname "$0")/../helm/omny" && pwd)
scratch=$(mktemp -d)
namespace=$(kubectl create -f - -o jsonpath='{.metadata.name}' <<'YAML'
apiVersion: v1
kind: Namespace
metadata:
  generateName: omny-js-test-
YAML
)
k=(kubectl -n "$namespace")
values=(--set postgres.enabled=false,server.enabled=false,frontend.enabled=false,postgres.password=test,server.jwtSecret=test)
forward=
disconnect() {
  if [[ -n "$forward" ]]; then
    kill "$forward" 2>/dev/null || true
    wait "$forward" 2>/dev/null || true
    forward=
  fi
}
cleanup() {
  result=$?
  disconnect
  if ((result)); then "${k[@]}" get pods,pvc,events || true; fi
  kubectl delete namespace "$namespace" --wait=false
  rm -rf "$scratch"
}
trap cleanup EXIT
connect() {
  disconnect
  "${k[@]}" port-forward "service/$1-nats" :4222 --address 127.0.0.1 > "$scratch/port" 2>&1 &
  forward=$!
  for _ in {1..100}; do
    port=$(sed -n 's/^Forwarding from 127.0.0.1:\([0-9]*\) -> 4222.*/\1/p' "$scratch/port")
    if [[ -n "$port" ]]; then export NATS_URL="nats://127.0.0.1:$port"; return; fi
    kill -0 "$forward"
    sleep 0.1
  done
  cat "$scratch/port" >&2
  return 1
}
state() {
  nats stream info CHECK --json | jq -e '.config.storage == "file" and .state.messages == 6 and .state.first_seq == 1 and .state.last_seq == 6'
  nats consumer info CHECK reader --json | jq -e --argjson ack "$1" '.config.durable_name == "reader" and .ack_floor.stream_seq == $ack and .num_ack_pending == 0 and .num_pending == (6-$ack)'
}
consume() {
  for n in $(seq "$1" "$2"); do
    value=$(nats consumer next CHECK reader --ack --raw --count 1)
    [[ "$value" == "entry-$n" ]]
  done
}
install() {
  helm install "$1" "$chart" -n "$namespace" "${values[@]}" --wait --timeout 3m "${@:2}"
}
uid() {
  "${k[@]}" get "$1" -o jsonpath='{.metadata.uid}'
}
pod() {
  "${k[@]}" get pods -l app=source-nats -o jsonpath='{.items[0].metadata.name}'
}

git archive de1048f921a4a8f323eede2157b5662d592b9107 helm/omny | tar -x -C "$scratch"
helm install source "$scratch/helm/omny" -n "$namespace" "${values[@]}" --wait --timeout 3m
connect source
nats stream add CHECK --subjects verify.sequence --storage file --retention limits --defaults
nats consumer add CHECK reader --pull --ack explicit --deliver all --defaults
for n in {1..6}; do nats pub verify.sequence "entry-$n"; done
consume 1 2
state 2
nats stream backup CHECK "$scratch/snapshot" --consumers --check --no-progress
if helm upgrade source "$chart" -n "$namespace" "${values[@]}" > "$scratch/guard" 2>&1; then exit 1; fi
grep -F 'JetStream storage transition' "$scratch/guard"
install trial
connect trial
nats stream restore "$scratch/snapshot" --no-progress
state 2
consume 3 6
state 6

disconnect
old_pod=$(pod)
"${k[@]}" scale deploy/source-nats --replicas=0
"${k[@]}" wait --for=delete "pod/$old_pod" --timeout=90s
"${k[@]}" rollout status deploy/source-nats --timeout=90s
helm upgrade source "$chart" -n "$namespace" "${values[@]}" --wait --timeout 3m
"${k[@]}" rollout status deploy/source-nats --timeout=2m
connect source
nats stream restore "$scratch/snapshot" --no-progress
state 2
claim_uid=$(uid pvc/source-nats-data)
"${k[@]}" exec deploy/source-nats -- sh -ec 'test "$(id -u)" = 1000 && test -w /data'
old_pod=$(pod)
disconnect
"${k[@]}" delete pod "$old_pod" --wait=true
"${k[@]}" rollout status deploy/source-nats --timeout=2m
[[ "$(pod)" != "$old_pod" && "$(uid pvc/source-nats-data)" == "$claim_uid" ]]
connect source
state 2
consume 3 4
old_pod=$(pod)
disconnect
helm upgrade source "$chart" -n "$namespace" "${values[@]}" --set nats.image=docker.io/library/nats:2.10.22-alpine --wait --timeout 3m
[[ "$(pod)" != "$old_pod" && "$(uid pvc/source-nats-data)" == "$claim_uid" ]]
connect source
state 4
consume 5 6
state 6
disconnect
helm uninstall source -n "$namespace" --wait
[[ "$(uid pvc/source-nats-data)" == "$claim_uid" ]]
