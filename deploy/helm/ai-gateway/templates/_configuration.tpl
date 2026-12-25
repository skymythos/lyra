{{- define "ai-gateway.redisConfig" -}}
addr: {{ .Values.redis.address | quote }}
password_file: /run/secrets/lyra/redis-password
db: {{ .Values.redis.db }}
tls: {{ .Values.redis.tls }}
{{- end -}}

{{- define "ai-gateway.engineConfig" -}}
catalog_token_file: /run/secrets/lyra/internal-api
report_token_file: /run/secrets/lyra/gateway-callback
report_dir: /var/lib/lyra-engine/reports
{{- with .Values.engine.contentCaptureTTLSeconds }}
content_capture_ttl_seconds: {{ . | int64 }}
{{- end }}
composition_tool_candidate_max_output_tokens: {{ .Values.engine.compositionToolCandidateMaxOutputTokens | int64 }}
{{- end -}}

{{- define "ai-gateway.remoteSecrets" -}}
engine_token_file: /run/secrets/lyra/engine-token
gateway_token_file: /run/secrets/lyra/gateway-token
{{- end -}}

{{- define "ai-gateway.gatewayConfig" -}}
{{- $layout := include "ai-gateway.layout" . -}}
version: 1
mode: {{ ternary "all" "ai-gateway" (eq $layout "all") }}
gateway:
  listen: {{ printf "0.0.0.0:%d" (int .Values.ports.gateway) | quote }}
  instance_prefix: {{ default (include "ai-gateway.name" .) .Values.gateway.instancePrefix | quote }}
  {{- if ne $layout "gateway-only" }}
  lyra_max_executions: {{ .Values.gateway.maxExecutions }}
  delegation_key_file: /run/secrets/lyra/delegation-key
  {{- end }}
redis:
  {{- include "ai-gateway.redisConfig" . | nindent 2 }}
control_plane:
  base_url: {{ include "ai-gateway.controlPlaneURL" . | quote }}
  callback_token_file: /run/secrets/lyra/gateway-callback
{{- if eq $layout "all" }}
engine:
  {{- include "ai-gateway.engineConfig" . | nindent 2 }}
{{- else if eq $layout "split" }}
remote:
  engine_url: http://127.0.0.1:8082
  callback_listen: "127.0.0.1:8081"
  {{- include "ai-gateway.remoteSecrets" . | nindent 2 }}
{{- end }}
log:
  level: {{ .Values.gateway.logLevel | quote }}
observability:
  metrics_listen: {{ printf "127.0.0.1:%d" (int .Values.ports.metrics) | quote }}
  {{- with .Values.gateway.otlpTracesEndpoint }}
  otlp:
    traces_endpoint: {{ . | quote }}
  {{- end }}
{{- end -}}

{{- define "ai-gateway.standaloneEngineConfig" -}}
version: 1
mode: lyra-engine
redis:
  {{- include "ai-gateway.redisConfig" . | nindent 2 }}
control_plane:
  base_url: {{ include "ai-gateway.controlPlaneURL" . | quote }}
engine:
  listen: "127.0.0.1:8082"
  {{- include "ai-gateway.engineConfig" . | nindent 2 }}
remote:
  gateway_url: http://127.0.0.1:8081
  {{- include "ai-gateway.remoteSecrets" . | nindent 2 }}
log:
  level: {{ .Values.engine.logLevel | quote }}
{{- with .Values.engine.otlpTracesEndpoint }}
observability:
  otlp:
    traces_endpoint: {{ . | quote }}
{{- end }}
{{- end -}}

{{- define "ai-gateway.controlPlaneConfig" -}}
{{- $consoleOrigin := trimSuffix "/" .Values.consoleOrigin -}}
{{- $origins := list $consoleOrigin -}}
{{- if kindIs "slice" .Values.controlPlane.corsAllowedOrigins -}}
{{- $origins = list -}}
{{- range .Values.controlPlane.corsAllowedOrigins -}}
{{- $origins = append $origins (trimSuffix "/" .) -}}
{{- end -}}
{{- end -}}
version: 1
environment: production
server:
  public_http:
    addr: {{ printf "0.0.0.0:%d" (int .Values.ports.controlPlane) | quote }}
    cors_allowed_origins: {{ join "," $origins | quote }}
  internal_http:
    addr: {{ printf "0.0.0.0:%d" (int .Values.ports.internal) | quote }}
auth:
  jwt_secret_file: /run/secrets/lyra/jwt
  internal_api_token_file: /run/secrets/lyra/internal-api
config_encrypt_key_file: /run/secrets/lyra/config-encryption
data:
  {{- if and (ne (include "ai-gateway.layout" .) "gateway-only") .Values.engine.contentCaptureTTLSeconds }}
  lyra_content_capture_ttl_seconds: {{ .Values.engine.contentCaptureTTLSeconds | int64 }}
  {{- end }}
  database:
    primary_dsn_file: /run/secrets/lyra/postgres-dsn
  redis:
    {{- include "ai-gateway.redisConfig" . | nindent 4 }}
  gateway_internal:
    base_url: {{ default (printf "http://%s-gateway:%d" (include "ai-gateway.name" .) (int .Values.ports.gateway)) .Values.controlPlane.gatewayBaseURL | quote }}
    callback_token_file: /run/secrets/lyra/gateway-callback
  {{- with .Values.controlPlane.prometheusURL }}
  prometheus:
    base_url: {{ . | quote }}
  {{- end }}
  {{- with .Values.controlPlane.llmGateway }}
  {{- if .baseURL }}
  llm_gateway:
    base_url: {{ .baseURL | quote }}
    api_key_file: /run/secrets/lyra/llm-gateway-api-key
  {{- end }}
  {{- end }}
  {{- with .Values.controlPlane.modelCatalog }}
  {{- if .baseURL }}
  model_catalog:
    base_url: {{ .baseURL | quote }}
    api_key_file: /run/secrets/lyra/model-catalog-api-key
    assume_text_output_when_missing: {{ .assumeTextOutputWhenMissing | default false }}
  {{- end }}
  {{- end }}
console:
  site_url: {{ $consoleOrigin | quote }}
log:
  dir: /app/logs
  level: {{ .Values.controlPlane.logLevel | quote }}
{{- with .Values.controlPlane.otlpTracesEndpoint }}
observability:
  otlp:
    traces_endpoint: {{ . | quote }}
{{- end }}
{{- if .Values.integration.enabled }}
integration:
  installation_id: {{ .Values.integration.installationID | quote }}
  issuer: {{ .Values.integration.issuer | quote }}
  token_file: /run/secrets/lyra/integration-token
{{- end }}
{{- if .Values.oidc.enabled }}
oidc:
  issuer: {{ .Values.oidc.issuer | quote }}
  client_id: {{ .Values.oidc.clientID | quote }}
  redirect_url: {{ .Values.oidc.redirectURL | quote }}
  client_secret_file: /run/secrets/lyra/oidc-client-secret
{{- end }}
{{- end -}}
