# Gateway Control Plane

[简体中文](README.zh-CN.md)

A self-hosted Go control plane for [Lyra](../README.md), licensed under **AGPL-3.0-only**.

It manages administrator-provisioned accounts, users, API keys, model catalogs and access, routing policies, monetary budgets, usage, settlement, and ordinary Chat requests with an explicitly selected model. PostgreSQL stores authoritative state; Redis holds gateway-facing API-key configuration and invalidation messages.

The control plane supports administrator-defined Lyra composition and Auto models, member execution visibility, and normal settlement of each underlying supply call. Engine reports summarize execution and do not charge again. See the [Lyra guide](../context-kg/business/lyra.md). VOHU and request-per-minute, token-per-minute and concurrent-request limits remain outside this edition. Monetary budgets and account security protections remain.

## Workspace Chat

Search for a model by manufacturer or channel. The composer shows the reasoning levels available for the selected model and channel. Auto leaves the choice to the model. Lyra uses its default reasoning settings and accepts text, including UTF-8 text files.

Use **+**, drag files into the composer, or paste a screenshot. You can preview text and images and download PDFs. Image and PDF input require compatible models. Each message accepts up to four files, up to 8 MiB each. The current message and included history share a 12 MiB file budget. Lyra also limits the entire serialized request to 8 MiB.

The browser stores conversations, preferences and attachments in IndexedDB per user. Sending a message transmits it and recent context for processing. Changing models or channels excludes earlier attachments from the next request. Earlier text, including replies that summarize files, may still be sent. Start a new conversation to omit all prior context.

## Local development

Prefer `make dev-control-plane` or `make dev` from the monorepo root; `make up` starts the complete container deployment. The legacy component Compose flow below is for isolated testing only and must not share ports with the root deployment. See the [root guide](../README.md).

Requirements: Go matching `go.mod`, Node.js 24+, Python 3, Docker with Compose. Ports 15432 and 16379 must be available. The Compose credentials are local development examples and its ports bind only to loopback.

The component example reads [`configs/config.yaml`](configs/config.yaml). Create the local credential files once before starting an isolated installation, and retain them across restarts.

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
curl --fail http://127.0.0.1:18888/healthz
```

`make migrate` applies the canonical schema to the local Compose database. It is intended for a fresh installation; it is not an automated migration from an existing commercial Platform database. The schema has no sample rows or payment, subscription, top-up, refund, invoice, enterprise approval, or billing-export tables. Legal documents, news, announcements, discounts, and invitation workflows are excluded. Single-instance usage shares the ordinary `usage_records` table, attributed by `user_id`. Daily and monthly statements aggregate exact costs in the platform time zone. Platform does not run background business jobs. Password authentication, provider procurement, spending limits, and usage settlement remain.

The public listener defaults to port 18888. Internal APIs use a separate loopback listener by default; publish them only with appropriate network controls. `/healthz` is a process health endpoint, not a proof of successful provider calls, email delivery or procurement settlement.

## Deployment configuration

The server reads a version 1 YAML document from `/etc/lyra/control-plane.yaml` by default. Choose a file with `--config`. The legacy `-conf` option also accepts a directory containing `config.yaml`. Validate with `server --config /path/to/control-plane.yaml --check-config` before restarting. The check loads both dictionaries from the same directory, validates relative paths against that directory, and reads secret files without opening listeners or connecting to storage. The container includes both dictionaries in `/etc/lyra`.

Set `environment` explicitly. The default validation policy applies when omitted. Reference credentials through the applicable `*_file` fields and provide a complete PostgreSQL DSN with its host, username and database in the DSN file. Use credential files readable by the service account and inaccessible to other users, for example mode `0600` or `0440`. Keep the internal API token and gateway callback token consistent with the gateway deployment. The configuration encryption key must contain 64 hexadecimal characters.

Configure CORS and trusted proxies in `server`, the application log in `log`, and the Prometheus query endpoint in `data.prometheus`. Set `observability.otlp.traces_endpoint` to enable trace export. Configure optional integration and OIDC with `integration` and `oidc`. Loopback HTTP for the identity provider requires a local environment and explicit `oidc.allow_http`.

## Integration boundaries

- **Gateway:** configure the shared Redis database, callback token and `data.gateway_internal.base_url`. API-key snapshots use `rl:apikey:{id}:cfg` and invalidation uses `apikey:invalidate`. The historical key prefix is a wire contract and does not enable request limiting. Provider credentials can be configured through the internal provider-upstream API; upstreams must use deployment-allowlisted public HTTPS hosts.
- **Catalog:** configure `data.model_catalog.base_url` and `data.model_catalog.api_key_file` for the compatible `GET /open/third/models` source. Without them, a deterministic demonstration catalog is available; listed models do not prove that an upstream provider is configured.
- **Runtime settings.** `system_configs` holds the Chat default model, login allowlist and WebSearch integration. The internal administration API marks the external gateway, model catalog, internal gateway URL and CORS settings as file-managed and read-only. Before upgrading, migrate the effective values for these four settings into the YAML file and keep the original database rows for rollback.
- **Cost control:** administrators allocate member and API-key USD spending ceilings. The open-source console and supply path record usage and settle frozen provider procurement costs; they do not provide customer wallet, top-up, checkout, invoice, payment, or subscription flows. Provider procurement balances are a separate ledger. Optional metrics integrations need operator-provided configuration and are not started by Compose.


The repository includes the Gin/GORM backend and an embedded React SPA. Provider inference engines and an external notification dispatcher are separate services.

## Validation and contribution

```sh
make build
make check
test -z "$(gofmt -l cmd internal pkg)"
```

After `make migrate`, `python3 tools/run_local_smoke.py` starts a temporary service, tests it and stops it. Alternatively, `python3 tools/smoke_test.py` tests a running local service against the disposable Compose stack, using a Redis verification-code fixture in place of email delivery; it creates test accounts and API keys. Integration tests under the `integration` build tag require explicit service configuration; some other tests skip without their environment variables. See [CONTRIBUTING.md](CONTRIBUTING.md) for contribution rules. English and Simplified Chinese documentation must stay equivalent; code comments and commit messages must be English.

## License

See the unmodified [LICENSE](LICENSE) and [LICENSING.md](LICENSING.md). Third-party dependencies retain their own licenses.


## Embedded platform console

Administrators allocate member and API-key spending limits in USD for fixed 1, 7 and 30-day periods anchored in UTC. Changing a limit preserves the anchor, spent amount and reservations. Each user has at most one non-deleted personal key, which enforces both user and key limits. Users cannot edit these limits.

Open `http://127.0.0.1:18888/login` after starting the service. The existing public listener serves the SPA and `/api/v1` together; browser refreshes on `/workspace` remain supported. The UI preserves the existing React Router, Tailwind and shared component system, including sign-in, platform overview, API keys, routing, health, usage, logs, audit, members, billing and profile pages. Provider accounts, model purchase prices and balance entries extend the same platform navigation. Administrators provision accounts; users sign in and change passwords. No default administrator credentials are introduced.

Set `console.site_url` and `console.turnstile_site_key` to configure the Console's public site metadata and verification widget. The browser reads these two fields from its own origin at `/api/v1/console/config`. For Vite development, the monorepo uses `.local/deployment/current/native/console.dev.json`. For a standalone control plane, place `platformProxyTarget`, `port`, `apiDelayMs` or `apiDelayMatch` in the optional `console/console.dev.json`. To use the Go listener as the single development origin, set `console.dev_proxy_url` to the loopback Vite address.

Health and Token trends require a configured monitoring data source. Until it is connected, these pages show an explicit unavailable state and stop automatic retries; missing telemetry is never presented as zero usage.

The frontend source is in `console/`. `make build` installs locked dependencies and builds the console before compiling Go. The built `console/dist/client` assets are embedded in the Go binary, so the running service needs no Node.js process. The Dockerfile builds the SPA before compiling Go. API paths never fall back to HTML. Kratos and Wire are replaced by Gin, GORM and explicit application composition with functional options for optional components.

A provider account belongs to the single platform instance and can serve multiple models. Each model-provider offer has its own upstream model name, weight, input/output limits and USD prices per million input, output and cached input tokens. These prices are procurement costs, not customer charges. Credentials are encrypted and public APIs return only their configured state.

Adding provider procurement funds records an idempotent ledger entry; it does not initiate a payment. Calls choose eligible providers in priority order, skip insufficient balances, reserve the configured maximum frozen cost and settle actual usage in the report request transaction before acknowledgement. The gateway synchronously awaits the single usage-report response and confirms request success only after Platform returns HTTP success, `recorded=true`, and the matching `request_id`; `settled=true` is not required. There is no local outbox or background delivery, so a process crash cannot recover an unreported request. The UI shows **available balance** after reservations. A settlement entry may return unused reserved funds; it is not revenue. Unknown outcomes retain their reservation for reconciliation. Run the matching `ai-gateway` build: the `supply_enabled` snapshot flag requires the authenticated `/inner/api/v1/supply/reserve` contract and usage reports carrying `supply_reservation_id`.

The local supply path executes one upstream inference per reservation. Gateway-managed multi-call WebSearch is rejected for this path; existing legacy routes retain their behavior. Provider-native tools that run within one inference request remain provider responsibilities. Provider procurement prices must never be presented as a customer retail price.
