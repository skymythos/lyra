# Gateway Control Plane

[简体中文](README.zh-CN.md) · [Lyra console and billing guide](https://skymythos.ai/docs/lyra/console-and-billing/)

The Go control plane for [Lyra](../README.md) owns identity, model access, routing, usage and settlement.
PostgreSQL stores authoritative state. Redis carries API-key projections and invalidations for Gateway.
The React console ships inside the Go service.

## Local development

From the repository root, use `make dev-control-plane` or `make dev`. See the
[contribution guide](../CONTRIBUTING.md#repository-and-native-development) for the full stack.

For the disposable component harness, run the following from `control-plane/` with Go matching
`go.mod`, Node.js 24+, Python 3 and Docker Compose. It uses loopback ports 15432 and 16379,
which must be available. [Example configuration](configs/config.yaml)

```sh
docker compose up -d --wait
make migrate
umask 077
mkdir -p configs/secrets
for name in jwt internal-api config-encryption gateway-callback; do
  test -e "configs/secrets/$name" || openssl rand -hex 32 > "configs/secrets/$name"
done
test -e configs/secrets/postgres-dsn || printf '%s\n' \
  'postgres://controlplane:controlplane@127.0.0.1:15432/controlplane?sslmode=disable' \
  > configs/secrets/postgres-dsn
make run
```

After startup, check `curl --fail http://127.0.0.1:18888/healthz` from another terminal.
`make migrate` applies [001_schema.sql](migrations/001_schema.sql) to the fresh fixture
database. Keep local credential files across fixture restarts. See the
[release appendix](../context-kg/technical/operations/deployment.md) for existing deployments.

## Deployment configuration

The server reads version 1 YAML from `/etc/lyra/control-plane.yaml` by default.
`--config` selects a file, while the legacy `-conf` accepts a directory containing
`config.yaml`. Run `server --config /path/to/control-plane.yaml --check-config`
to validate files and secrets without opening listeners or connecting to stores.
Relative paths resolve from the file's directory, which also supplies both dictionaries.

Set `environment` for the target environment. Supply the full PostgreSQL DSN through its
`*_file` setting. Credential files should be readable by the service account only, for
example with mode `0600` or `0440` as appropriate. The configuration encryption key contains
64 hexadecimal characters. Internal API and gateway callback tokens must match the Gateway deployment.

CORS and trusted proxies use `server`. The `log` section configures application logging.
Use `data.prometheus` for the Prometheus query endpoint and `observability.otlp.traces_endpoint`
for trace export. [Observability examples](../deploy/observability/README.md#english)

## Integration boundaries

- **Gateway.** The services share Redis. Configure `data.gateway_internal.base_url` for the internal Gateway
  endpoint. API-key snapshots use `rl:apikey:{id}:cfg` and invalidations use `apikey:invalidate`.
  The `rl` prefix is kept for wire compatibility. The internal provider-upstream API accepts
  deployment-allowlisted public HTTPS hosts.
- **Source catalog.** `data.model_catalog.base_url` and `data.model_catalog.api_key_file` refer to a
  `GET /open/third/models` source. Without this configuration, the demonstration catalog provides
  deterministic metadata for local fixtures. Provider access requires separately configured supply.
- **Runtime settings.** `system_configs` holds the Chat default model, login allowlist and WebSearch
  integration. The external gateway, model catalog, internal gateway URL and CORS are file-managed
  and read-only in the internal administration API. On upgrade, migrate their effective values into
  YAML and preserve the original settings for rollback.
- **Identity.** The `integration` and `oidc` sections configure separate provisioning and SSO contracts.
  [Platform integration reference](../context-kg/technical/contracts/platform-integration.md)

## Embedded console

The Gin public listener serves the React SPA and `/api/v1`. Browser refreshes on `/workspace`
resolve to the SPA. API routes retain API responses. App assembly uses GORM and functional options
for optional services.

The source is in `console/`. `make build` installs locked dependencies and builds the SPA
before Go compiles. The Dockerfile uses the same build order. The Go binary embeds
`console/dist/client`, so Node.js is needed only at build time or during Vite development.

The browser reads `console.site_url` and `console.turnstile_site_key` from
`/api/v1/console/config`. The root Vite workflow uses
`.local/deployment/current/native/console.dev.json`. Standalone Vite development reads optional
`console/console.dev.json` keys `platformProxyTarget`, `port`, `apiDelayMs` and `apiDelayMatch`.
Set `console.dev_proxy_url` to the loopback Vite URL to use the Go listener as a single origin.

Workspace Chat stores conversations and files in per-user IndexedDB. Changing models or channels
excludes previous attachments from the next request while retaining eligible text context. Chat
supports up to four attachments per message, 8 MiB per file and 12 MiB across current
attachments and included history. Lyra models accept text and enforce an 8 MiB serialized request limit.

## Usage and billing

`GET /api/v1/billing/records` accepts `period=day|month`, `from` and `to` in
`YYYY-MM-DD` format, and `page` and `page_size`. It aggregates in the platform's IANA time
zone. Each record contains `period_start`, `period_end`, `timezone`, `requests`,
`input_tokens`, `output_tokens`, a decimal-string `amount_usd` and `currency: USD`.
Administrators read platform-wide records. Members read their own records.

Member and API-key spending limits use fixed 1, 7 and 30-day periods anchored in UTC.
Editing a limit preserves its anchor, spent amount and reservations. A user can have at
most one non-deleted personal key, which enforces both member and key limits.

A model-provider offer defines the upstream name, weight, token limits and procurement prices.
Procurement funding creates an idempotent ledger entry. Supply reservations hold the frozen cost
ceiling, and settlement charges actual usage in the report transaction. Unknown outcomes retain
the reservation for reconciliation. Available balance excludes all held reservations.

The current Gateway uses the authenticated `/inner/api/v1/supply/reserve-v2` endpoint for
`supply_enabled` snapshots and includes `supply_reservation_id` in usage reports. Each local
reservation covers one upstream inference. Gateway-managed multi-call WebSearch is unavailable on this
path. Provider-native tools execute within the upstream inference. The Gateway requires HTTP success with `recorded=true`
and a matching `request_id` before acknowledging a request. Settlement has a separate `settled`
state. [Control plane and Gateway upgrade order](../context-kg/technical/operations/deployment.md#source-deployment-releases-and-upgrades)

## Validation and contribution

```sh
make build
make check
test -z "$(gofmt -l cmd internal pkg)"
```

After `make migrate`, `python3 tools/run_local_smoke.py` starts, checks and stops a temporary service.
`python3 tools/smoke_test.py` checks a running service in the disposable Compose stack and uses a
Redis verification fixture. Both can create fixture accounts and keys. Tests tagged
`integration` require their backing services and configuration. See the
[component contribution guide](CONTRIBUTING.md#english) for contribution rules.

## License

[AGPL-3.0-only](LICENSE) · [Licensing notes](LICENSING.md#english)
