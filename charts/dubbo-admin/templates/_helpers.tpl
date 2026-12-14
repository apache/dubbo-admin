{{/* Use only Secrets that belong to this release. Never copy a different installation's keys. */}}
{{- define "dubbo.secret" -}}
{{- $secret := lookup "v1" "Secret" .release.Namespace .name -}}
{{- if $secret -}}
  {{- $owner := $secret.metadata.annotations | default dict -}}
  {{- if or (ne (get $owner "meta.helm.sh/release-name") .release.Name) (ne (get $owner "meta.helm.sh/release-namespace") .release.Namespace) -}}
    {{- fail (printf "Secret %s does not belong to this release" .name) -}}
  {{- end -}}
  {{- range .keys -}}
    {{- if not (get $secret.data .) }}{{ fail (printf "missing %s in Secret %s" . $.name) }}{{ end -}}
  {{- end -}}
{{- end -}}
{{- $secret.data | default dict | toJson -}}
{{- end -}}
