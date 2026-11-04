# Gateway Control Plane

[简体中文](README.zh-CN.md)

A self-hosted Go control plane for [AI Gateway](https://github.com/apigo-labs/ai-gateway), licensed under **AGPL-3.0-only**.

It manages administrator-provisioned accounts, users, API keys, model catalogs and access, routing policies, monetary budgets, usage, settlement, and ordinary Chat requests with an explicitly selected model. PostgreSQL stores authoritative state; Redis holds gateway-facing API-key configuration and invalidation messages.

The control plane supports administrator-defined Lyra composition and Auto models, member execution visibility, and normal settlement of each underlying supply call. Engine reports summarize execution and do not charge again. See the [Lyra guide](../docs/lyra.md). VOHU and request-per-minute, token-per-minute and concurrent-request limits remain outside this edition. Monetary budgets and account security protections remain.

## Local development

Prefer `make dev-control-plane` or `make dev` from the monorepo root; `make up` starts the complete container deployment. The legacy component Compose flow below is for isolated testing only and must not share ports with the root deployment. See the [root guide](../README.md).

Requirements: Go matching `go.mod`, Node.js 24+, Python 3, Docker with Compose. Ports 15432 and 16379 must be available. The Compose credentials are local development examples and its ports bind only to loopback.

```sh
docker compose up -d --wait
make migrate
cp .env-example .env-dev
```

Generate independent secrets and put them in `.env-dev`. Use `openssl rand -hex 32` separately for the JWT secret, internal API token, configuration encryption key, and gateway callback token. The configuration encryption key must be exactly 64 hexadecimal characters. Keep the internal token and gateway callback token consistent with the gateway configuration. Do not commit this file.

```sh
make run
curl --fail http://127.0.0.1:18888/healthz
```

`make migrate` applies the canonical schema to the local Compose database. It is intended for a fresh installation; it is not an automated migration from an existing commercial Platform database. The schema has no sample rows or payment, subscription, top-up, refund, invoice, enterprise approval, or billing-export tables. Legal documents, news, announcements, discounts, and invitation workflows are excluded. Single-instance usage shares the ordinary `usage_records` table, attributed by `user_id`. Daily and monthly statements aggregate exact costs in the platform time zone. Platform does not run background business jobs. Password authentication, provider procurement, spending limits, and usage settlement remain. `configs/config.yaml` supports `${VARIABLE:default}` expansion. The process loads `.env-dev` by default; `PLATFORM_ENV=production` selects `.env-pro` and enables strict bootstrap validation. Environment variables already present in the process take precedence.

The public listener defaults to port 18888. Internal APIs use a separate loopback listener by default; publish them only with appropriate network controls. `/healthz` is a process health endpoint, not a proof of successful provider calls, email delivery or procurement settlement.

## Integration boundaries

- **Gateway:** configure the shared Redis database, callback token and `PLATFORM_DATA_GATEWAY_INTERNAL_BASE_URL`. API-key snapshots use `rl:apikey:{id}:cfg` and invalidation uses `apikey:invalidate`. The historical key prefix is a wire contract and does not enable request limiting. Provider credentials can be configured through the internal provider-upstream API; upstreams must use deployment-allowlisted public HTTPS hosts.
- **Catalog:** configure `PLATFORM_DATA_MODEL_CATALOG_BASE_URL` and `PLATFORM_DATA_MODEL_CATALOG_API_KEY` for the compatible `GET /open/third/models` source. Without them, a deterministic demonstration catalog is available; listed models do not prove that an upstream provider is configured.
- **Runtime settings:** the `system_configs` table holds gateway integration configuration. Sensitive fields are encrypted with the configuration key. Authenticated internal administration routes update/reload these settings. Their definitions are in `internal/server/http.go` and `internal/biz/system_config.go`.
- **Cost control:** administrators allocate member and API-key USD spending ceilings. The open-source console and supply path record usage and settle frozen provider procurement costs; they do not provide customer wallet, top-up, checkout, invoice, payment, or subscription flows. Provider procurement balances are a separate ledger. Optional metrics integrations need operator-provided configuration and are not started by Compose.
- **Secrets:** environment variables or mounted YAML work on any deployment platform. Setting `PLATFORM_BOOTSTRAP_SECRET_ID` opts into AWS Secrets Manager; it is not required for Kubernetes or production.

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

Health and Token trends require a configured monitoring data source. Until it is connected, these pages show an explicit unavailable state and stop automatic retries; missing telemetry is never presented as zero usage.

The frontend source is in `console/`. `make build` installs locked dependencies and builds the console before compiling Go. The built `console/dist/client` assets are embedded in the Go binary, so the running service needs no Node.js process. The Dockerfile builds the SPA before compiling Go. API paths never fall back to HTML. Kratos and Wire are replaced by Gin, GORM and explicit application composition with functional options for optional components.

A provider account belongs to the single platform instance and can serve multiple models. Each model-provider offer has its own upstream model name, weight, input/output limits and USD prices per million input, output and cached input tokens. These prices are procurement costs, not customer charges. Credentials are encrypted and public APIs return only their configured state.

Adding provider procurement funds records an idempotent ledger entry; it does not initiate a payment. Calls choose eligible providers in priority order, skip insufficient balances, reserve the configured maximum frozen cost and settle actual usage in the report request transaction before acknowledgement. The gateway synchronously awaits the single usage-report response and confirms request success only after Platform returns HTTP success, `recorded=true`, and the matching `request_id`; `settled=true` is not required. There is no local outbox or background delivery, so a process crash cannot recover an unreported request. The UI shows **available balance** after reservations. A settlement entry may return unused reserved funds; it is not revenue. Unknown outcomes retain their reservation for reconciliation. Run the matching `ai-gateway` build: the `supply_enabled` snapshot flag requires the authenticated `/inner/api/v1/supply/reserve` contract and usage reports carrying `supply_reservation_id`.

The local supply path executes one upstream inference per reservation. Gateway-managed multi-call WebSearch is rejected for this path; existing legacy routes retain their behavior. Provider-native tools that run within one inference request remain provider responsibilities. Provider procurement prices must never be presented as a customer retail price.
