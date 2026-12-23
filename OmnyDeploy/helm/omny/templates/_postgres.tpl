{{- define "omny.postgres.exclusive" -}}
{{- $values := .root.Values -}}
{{- $prefix := include "omny.fullname" .root -}}
{{- $nats := mergeOverwrite (dict "enabled" true) (default dict $values.nats.persistence) -}}
{{- if and $values.nats.enabled $nats.enabled (eq .claim (toString (default (printf "%s-nats-data" $prefix) $nats.existingClaim))) -}}
  {{- fail "PostgreSQL: PVC also used by NATS; choose separate claims" -}}
{{- end -}}
{{- $journal := default dict $values.server.pollJournal -}}
{{- if and $values.server.enabled (eq .claim (toString (default (printf "%s-poll-journal" $prefix) $journal.existingClaim))) -}}
  {{- fail "PostgreSQL: PVC also used by poll-journal; choose separate claims" -}}
{{- end -}}
{{- if and $values.logs.enabled (eq .claim (printf "%s-logs-db" $prefix)) -}}
  {{- fail "PostgreSQL: PVC also used by Logs; choose separate claims" -}}
{{- end -}}
{{- end -}}

{{/* Inspect the actual data mount, including releases that ignored existingClaim. */}}
{{- define "omny.postgres.source" -}}
{{- $claims := list -}}
{{- $mounts := list -}}
{{- range .volumes -}}
  {{- if and (eq .name "data") .persistentVolumeClaim -}}
    {{- $claims = append $claims .persistentVolumeClaim.claimName -}}
  {{- end -}}
{{- end -}}
{{- range .containers -}}
  {{- if eq .name "postgres" -}}
    {{- range .volumeMounts -}}
      {{- if and (eq .name "data") (eq .mountPath "/var/lib/postgresql/data") (not .subPath) (not .subPathExpr) -}}
        {{- $mounts = append $mounts .name -}}
      {{- end -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- if or (ne (len $claims) 1) (ne (len $mounts) 1) (not (first $claims)) -}}
  {{- fail "PostgreSQL: ambiguous data mount; verify the live Deployment before upgrading" -}}
{{- end -}}
{{- first $claims -}}
{{- end -}}

{{- define "omny.postgres.transition" -}}
{{- $ns := .root.Release.Namespace -}}
{{- $pg := .root.Values.postgres -}}
{{- $db := lookup "apps/v1" "Deployment" $ns .name -}}
{{- $managed := lookup "v1" "PersistentVolumeClaim" $ns .name -}}
{{- $owner := dig "metadata" "annotations" (dict) $managed -}}
{{- $ours := and (eq (get $owner "meta.helm.sh/release-name") .root.Release.Name) (eq (get $owner "meta.helm.sh/release-namespace") $ns) -}}
{{- if and $ours (or .external (not $pg.enabled)) (ne (get $owner "helm.sh/resource-policy") "keep") -}}
  {{- fail "PostgreSQL: managed PVC lacks keep; upgrade with postgres.enabled=true and empty postgres.existingClaim first, then verify the saved manifest" -}}
{{- end -}}

{{- $old := "" -}}
{{- $target := ternary .claim "" $pg.enabled -}}
{{- if $db -}}
  {{- $old = include "omny.postgres.source" $db.spec.template.spec -}}
  {{- $mode := dig "metadata" "annotations" "omny.dev/postgres-storage" "" $db -}}
  {{- if and (eq $old .name) (ne $mode "external") (or .external (not $pg.enabled)) (or (not $ours) (ne $mode "managed")) -}}
    {{- fail "PostgreSQL: verify PVC ownership and complete a managed upgrade with keep before removing the claim" -}}
  {{- end -}}
  {{- $source := $managed -}}
  {{- if ne $old .name -}}
    {{- $source = lookup "v1" "PersistentVolumeClaim" $ns $old -}}
  {{- end -}}
  {{- if or (not $source) $source.metadata.deletionTimestamp (ne $source.status.phase "Bound") -}}
    {{- fail "PostgreSQL: current PVC missing, deleting or not Bound; recover and verify the source first" -}}
  {{- end -}}
  {{- if and (ne $old $target) (or $db.metadata.deletionTimestamp (ne (int $db.spec.replicas) 0) (ne (int $db.status.replicas) 0) (ne (int $db.status.observedGeneration) (int $db.metadata.generation))) -}}
    {{- fail "PostgreSQL: stop clients, scale the Deployment to zero and wait for observed replicas to reach zero" -}}
  {{- end -}}
{{- end -}}

{{/* Client previews have empty lookups even on later revisions. A live LIST includes items even with zero Pods. */}}
{{- if ne $old $target -}}
  {{- $dest := dict -}}
  {{- if $target -}}
    {{- $dest = lookup "v1" "PersistentVolumeClaim" $ns $target -}}
  {{- end -}}
  {{- $pods := lookup "v1" "Pod" $ns "" -}}
  {{- if and (hasKey $pods "items") (kindIs "slice" $pods.items) -}}
    {{- range $pods.items -}}
      {{- range .spec.volumes -}}
        {{- if and .persistentVolumeClaim (has .persistentVolumeClaim.claimName (list $old $target)) -}}
          {{- fail "PostgreSQL: source or target PVC still referenced by a Pod; wait for termination and volume release" -}}
        {{- end -}}
      {{- end -}}
    {{- end -}}
    {{- if and $target (not $db) (not .external) (not $dest) -}}
      {{- if or (not (kindIs "bool" $pg.createNewClaim)) (not $pg.createNewClaim) $pg.confirmClaimUID -}}
        {{- fail "PostgreSQL: no managed PVC; restore it or set postgres.createNewClaim=true only for a new empty database" -}}
      {{- end -}}
    {{- else if $target -}}
      {{- if or (not $dest) $dest.metadata.deletionTimestamp (ne $dest.status.phase "Bound") -}}
        {{- fail "PostgreSQL: target PVC missing, deleting or not Bound; prepare a verified copy first" -}}
      {{- end -}}
      {{- if ne (toString $pg.confirmClaimUID) $dest.metadata.uid -}}
        {{- fail "PostgreSQL: verify the restored data and set postgres.confirmClaimUID to the target PVC UID" -}}
      {{- end -}}
    {{- end -}}
  {{- else if or $pods $db $managed $dest (lookup "v1" "Secret" $ns (printf "%s-secret" (include "omny.fullname" .root))) -}}
    {{- fail "PostgreSQL: incomplete Pod list; verify API access before changing storage" -}}
  {{- end -}}
{{- end -}}
{{- end -}}
