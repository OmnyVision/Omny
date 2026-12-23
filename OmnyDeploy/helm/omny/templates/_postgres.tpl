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

{{- if and (not $db) $ours $pg.enabled .external -}}
  {{- fail "PostgreSQL: missing Deployment for retained PVC; restore the original managed configuration and verify its data first" -}}
{{- end -}}
{{- if $db -}}
  {{- $old := include "omny.postgres.source" $db.spec.template.spec -}}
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
  {{- $target := ternary .claim "" $pg.enabled -}}
  {{- if ne $old $target -}}
    {{- if or $db.metadata.deletionTimestamp (ne (int $db.spec.replicas) 0) (ne (int $db.status.replicas) 0) (ne (int $db.status.observedGeneration) (int $db.metadata.generation)) -}}
      {{- fail "PostgreSQL: stop clients, scale the Deployment to zero and wait for observed replicas to reach zero" -}}
    {{- end -}}
    {{- range (lookup "v1" "Pod" $ns "").items -}}
      {{- range .spec.volumes -}}
        {{- if and .persistentVolumeClaim (has .persistentVolumeClaim.claimName (list $old $target)) -}}
          {{- fail "PostgreSQL: source or target PVC still referenced by a Pod; wait for termination and volume release" -}}
        {{- end -}}
      {{- end -}}
    {{- end -}}
    {{- if $target -}}
      {{- $dest := lookup "v1" "PersistentVolumeClaim" $ns $target -}}
      {{- if or (not $dest) $dest.metadata.deletionTimestamp (ne $dest.status.phase "Bound") -}}
        {{- fail "PostgreSQL: target PVC missing, deleting or not Bound; prepare a verified copy first" -}}
      {{- end -}}
      {{- if ne (toString $pg.confirmClaimUID) $dest.metadata.uid -}}
        {{- fail "PostgreSQL: verify the restored data and set postgres.confirmClaimUID to the target PVC UID" -}}
      {{- end -}}
    {{- end -}}
  {{- end -}}
{{- end -}}
{{- end -}}
