#!/usr/bin/env bash
set -euo pipefail
chart=$(cd "$(dirname "$0")/../helm/omny" && pwd)
base=(--set "postgres.password=test,server.jwtSecret=test")
logs=(--set "logs.enabled=true,logs.image=omny-logs:ci,logs.credentialsSecret=db,logs.tlsSecret=tls"
      --set "logs.serverTLSSecret=serv,logs.serverConfigSecret=cfg")

check() {
  local rel=$1 mode=$2 claim=$3 size=$4
  shift 4
  echo "PostgreSQL $rel $mode $claim"
  helm template "$rel" "$chart" -n ops "${base[@]}" "${logs[@]}" "$@" |
    yq eval -N -o=json -I=0 '.' - |
    jq -se --arg r "$rel" --arg mode "$mode" --arg claim "$claim" --arg size "$size" '
      def resources($kind; $suffix):
        map(select(.kind==$kind and .metadata.name==($r+$suffix)));
      def deployment($suffix): resources("Deployment";$suffix) | if length==1 then .[0].spec else error($suffix) end;
      def mounted($suffix;$volume;$path;$pvc):
        deployment($suffix).template.spec as $pod |
        [$pod.volumes[] | select(.name==$volume).persistentVolumeClaim.claimName]==[$r+$pvc] and
        [$pod.containers[].volumeMounts[] | select(.name==$volume).mountPath]==[$path];
      ($r+"-postgres") as $n |
      map(select(.kind=="PersistentVolumeClaim")) as $all |
      resources("PersistentVolumeClaim";"-postgres") as $p |
      resources("Service";"-postgres") as $s |
      (resources("Secret";"-secret")|length)==1 and
      ([$all[].metadata.name]|sort)==
        (["-nats-data","-logs-db","-poll-journal"] + (if $mode=="managed" then ["-postgres"] else [] end) | map($r+.)|sort) and
      all($all[]; .metadata.annotations["helm.sh/resource-policy"]=="keep") and
      mounted("-nats";"jetstream";"/data";"-nats-data") and
      mounted("-server";"poll-journal";"/var/lib/omny-server/poll";"-poll-journal") and
      mounted("-logs-db";"data";"/var/lib/postgresql/data";"-logs-db") and
      (if $mode=="disabled" then map(select(.metadata.name==$n))==[] else
        deployment("-postgres") as $d |
        $d.template.spec as $pod |
        ($mode!="managed" or ($p[0].spec.accessModes==["ReadWriteOnce"] and
          $p[0].spec.resources.requests.storage==$size and ($p[0].spec|has("storageClassName")|not))) and
        ($s|length)==1 and $s[0].spec.selector=={app:$n} and $s[0].spec.ports==[{port:5432,targetPort:5432}] and
        $d.selector.matchLabels=={app:$n} and $d.template.metadata.labels.app==$n and
        $d.replicas==1 and $d.strategy=={type:"Recreate",rollingUpdate:null} and
        ($d.strategy|has("rollingUpdate")) and
        $pod.volumes==[{name:"data",persistentVolumeClaim:{claimName:$claim}}] and
        [$pod.containers[].name]==["postgres"] and
        $pod.containers[0].volumeMounts==[{name:"data",mountPath:"/var/lib/postgresql/data"}] and
        all($pod.containers[0].env[]; .name!="PGDATA")
      end)'
}
check probe managed probe-postgres 10Gi
check probe external external - --set-string postgres.existingClaim=external
check probe external probe-postgres - --set-string postgres.existingClaim=probe-postgres
check lab managed lab-postgres 3Gi --set postgres.storage=3Gi,logs.autonomous=true --is-upgrade
check lab managed lab-postgres 10Gi --set postgres.existingClaim=null
for name in db.01 123; do
  check lab external "$name" - --set-string "postgres.existingClaim=$name" --set postgres.storage=3Gi
done
for name in '' external; do
  check lab disabled - - --set postgres.enabled=false --set-string "postgres.existingClaim=$name"
done
for bad in ' ' 'a b' 'data/db' '.abc' 'a..b' 'abc-' 'UPPER' 'false' '123' '{"name":"foo"}' '[]' "$(printf '%0254d' 0)"; do
  flag=--set-string
  case $bad in false|123|'{'*|'[]') flag=--set-json ;; esac
  if result=$(helm template probe "$chart" "${base[@]}" "$flag" "postgres.existingClaim=$bad" 2>&1); then
    echo "accepted invalid postgres.existingClaim" >&2
    exit 1
  fi
  grep -Fq 'postgres.existingClaim must be' <<<"$result"
done

# Compare effective names in both directions, including external siblings.
collision() {
  local component=$1 result
  shift
  if result=$(helm template probe "$chart" "${base[@]}" "${logs[@]}" "$@" 2>&1); then
    echo "shared PostgreSQL storage accepted for $component" >&2
    exit 1
  fi
  grep -Fq "PostgreSQL: PVC also used by $component" <<<"$result"
}
collision NATS --set-string postgres.existingClaim=probe-nats-data
collision NATS --set-string postgres.existingClaim=shared,nats.persistence.existingClaim=shared
collision NATS --set-string nats.persistence.existingClaim=probe-postgres
collision poll-journal --set-string postgres.existingClaim=probe-poll-journal
collision poll-journal --set-string postgres.existingClaim=shared,server.pollJournal.existingClaim=shared
collision poll-journal --set-string server.pollJournal.existingClaim=probe-postgres
collision Logs --set-string postgres.existingClaim=probe-logs-db
for off in nats.enabled=false nats.persistence.enabled=false server.enabled=false logs.enabled=false; do
  case $off in
    nats.*) pvc=probe-nats-data ;;
    server.*) pvc=probe-poll-journal ;;
    logs.*) pvc=probe-logs-db ;;
  esac
  helm template probe "$chart" "${base[@]}" "${logs[@]}" --set "$off" --set-string "postgres.existingClaim=$pvc" |
    yq -N -o=json -I=0 '.' - |
    jq -se --arg pvc "$pvc" '[.[] | select(.kind=="Deployment") |
      select(any(.spec.template.spec.volumes[]?; .persistentVolumeClaim.claimName==$pvc)) |
      .metadata.name]==["probe-postgres"]'
done
