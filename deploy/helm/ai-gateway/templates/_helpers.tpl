{{- define "ai-gateway.name" -}}
{{- printf "%s-ai-gateway" .Release.Name | trunc 48 | trimSuffix "-" -}}
{{- end -}}
{{- define "ai-gateway.labels" -}}
app.kubernetes.io/name: ai-gateway
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end -}}
{{- define "ai-gateway.secretEnv" -}}
- name: {{ .name }}
  valueFrom:
    secretKeyRef: {name: {{ .secret | quote }}, key: {{ .key | quote }}}
{{- end -}}
{{- define "ai-gateway.runtimeSecurity" -}}
allowPrivilegeEscalation: false
capabilities: {drop: ["ALL"]}
readOnlyRootFilesystem: true
runAsNonRoot: true
runAsUser: 10001
runAsGroup: 10001
{{- end -}}
