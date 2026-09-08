# Gateway Control Plane

[简体中文](README.zh-CN.md)

A self-hosted Go control plane for [AI Gateway](https://github.com/apigo-labs/ai-gateway), licensed under **AGPL-3.0-only**.

It manages accounts, personal and enterprise workspaces, members, API keys, model catalogs and access, routing policies, monetary budgets, usage, billing, notifications, and ordinary Chat requests with an explicitly selected model. PostgreSQL stores authoritative state; Redis holds gateway-facing API-key configuration and invalidation messages.

The open-source edition excludes Lyra/VOHU orchestration, official modes, custom compositions, execution billing, and request-per-minute, token-per-minute and concurrent-request limits. Monetary budgets and account security protections remain. There is no hidden switch to re-enable the excluded features.

## Local development

Requirements: Go matching `go.mod`, Python 3, Docker with Compose. Ports 15432 and 16379 must be available. The Compose credentials are local development examples and its ports bind only to loopback.

```sh
docker compose up -d --wait
make migrate
cp .env-example .env-dev
```

Generate independent secrets and put them in `.env-dev`. Use `openssl rand -hex 32` separately for the JWT secret, internal API token, MFA encryption key, configuration encryption key, and gateway callback token. MFA and configuration keys must be exactly 64 hexadecimal characters. Keep the internal token and gateway callback token consistent with the gateway configuration. Do not commit this file.

```sh
make run
curl --fail http://127.0.0.1:18888/healthz
```

`make migrate` applies the canonical schema to the local Compose database. It is intended for a fresh installation; it is not an automated migration from an existing commercial Platform database. `configs/config.yaml` supports `${VARIABLE:default}` expansion. The process loads `.env-dev` by default; `PLATFORM_ENV=production` selects `.env-pro` and enables strict bootstrap validation. Environment variables already present in the process take precedence.

The public listener defaults to port 18888. Internal APIs and the Stripe webhook listener default to loopback ports 18889 and 18890. Publish these separately only with appropriate network controls. `/healthz` is a process health endpoint, not a proof of successful provider calls, email delivery or billing settlement.

## Integration boundaries

- **Gateway:** configure the shared Redis database, callback token and `PLATFORM_DATA_GATEWAY_INTERNAL_BASE_URL`. API-key snapshots use `rl:apikey:{id}:cfg` and invalidation uses `apikey:invalidate`. The historical key prefix is a wire contract and does not enable request limiting. Provider credentials can be configured through the internal provider-upstream API; use explicit allowed upstream hosts when accessing private networks.
- **Catalog:** configure `PLATFORM_DATA_MODEL_CATALOG_BASE_URL` and `PLATFORM_DATA_MODEL_CATALOG_API_KEY` for the compatible `GET /open/third/models` source. Without them, a deterministic demonstration catalog is available; listed models do not prove that an upstream provider is configured.
- **Runtime settings:** the `system_configs` table holds integrations such as Stripe, OAuth, mail and gateway configuration. Sensitive fields are encrypted with the configuration key. Authenticated internal administration routes update/reload these settings. Their definitions are in `internal/server/http.go` and `internal/biz/system_config.go`.
- **Email and external notifications:** this service publishes encrypted `mail.delivery` and notification events to `event_outbox`. A separate compatible dispatcher is required to deliver them. Registration codes, invitations and password recovery cannot deliver email from this repository alone. Browser verification-code requests also require `TURNSTILE_SECRET` and a matching Turnstile client. No production dispatcher credentials or deployment files are included.
- **Billing:** monetary budgets, wallet admission, usage accounting and settlement remain. Stripe, object storage, metrics backends and the optional `billing.finalized` AMQPS consumer need operator-provided configuration. These external services are not started by Compose.
- **Secrets:** environment variables or mounted YAML work on any deployment platform. Setting `PLATFORM_BOOTSTRAP_SECRET_ID` opts into AWS Secrets Manager; it is not required for Kubernetes or production.

The repository contains the backend service. It does not include a browser UI, provider inference engines, or an external notification dispatcher.

## Validation and contribution

```sh
make build
make check
test -z "$(gofmt -l cmd internal pkg)"
```

After `make migrate`, `python3 tools/run_local_smoke.py` starts a temporary service, tests it and stops it. Alternatively, `python3 tools/smoke_test.py` tests a running local service against the disposable Compose stack, using a Redis verification-code fixture in place of email delivery; it creates test accounts and API keys. Integration tests under the `integration` build tag require explicit service configuration; some other tests skip without their environment variables. See [CONTRIBUTING.md](CONTRIBUTING.md) for contribution rules. English and Simplified Chinese documentation must stay equivalent; code comments and commit messages must be English.

## License

See the unmodified [LICENSE](LICENSE) and [LICENSING.md](LICENSING.md). Third-party dependencies retain their own licenses.
