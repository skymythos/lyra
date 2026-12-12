{{- define "ai-gateway.name" -}}
{{- printf "%s-ai-gateway" .Release.Name | trunc 48 | trimSuffix "-" -}}
{{- end -}}
{{- define "ai-gateway.labels" -}}
app.kubernetes.io/name: ai-gateway
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end -}}
{{- define "ai-gateway.layout" -}}
{{- if .Values.layout -}}
{{- .Values.layout -}}
{{- else if .Release.IsUpgrade -}}
{{- $previous := lookup "v1" "ConfigMap" .Release.Namespace (printf "%s-gateway-config" (include "ai-gateway.name" .)) -}}
{{- dig "metadata" "annotations" "lyra.ai/layout" "split" $previous -}}
{{- else -}}
all
{{- end -}}
{{- end -}}
{{- define "ai-gateway.controlPlaneURL" -}}
{{- printf "http://%s-internal:%d" (include "ai-gateway.name" .) (int .Values.ports.internal) -}}
{{- end -}}
{{- define "ai-gateway.secretSource" -}}
- secret:
    name: {{ .name | quote }}
    items:
      {{- range $key, $path := .items }}
      - {key: {{ $key | quote }}, path: {{ $path | quote }}}
      {{- end }}
{{- end -}}
{{- define "ai-gateway.redisSecret" -}}
{{- include "ai-gateway.secretSource" (dict "name" .Values.redis.existingSecret "items" (dict .Values.redis.passwordKey "redis-password")) -}}
{{- end -}}
{{- define "ai-gateway.runtimeSecurity" -}}
allowPrivilegeEscalation: false
capabilities: {drop: ["ALL"]}
readOnlyRootFilesystem: true
runAsNonRoot: true
runAsUser: 10001
runAsGroup: 10001
{{- end -}}
{{- define "ai-gateway.validateURLPort" -}}
{{- $authority := regexFind `^https?://[^/]+` .value -}}
{{- $port := regexFind `:[0-9]+$` $authority -}}
{{- if and $port (or (lt (atoi (trimPrefix ":" $port)) 1) (gt (atoi (trimPrefix ":" $port)) 65535)) -}}
{{- fail (printf "%s must use a valid port" .field) -}}
{{- end -}}
{{- end -}}
