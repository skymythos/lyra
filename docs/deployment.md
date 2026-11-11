# Deployment

[简体中文](deployment.zh-CN.md)

Run all commands from the repository root. The same Go and Rust sources produce
two independently deployable images; the console is embedded in the Go image.

For Kubernetes, see the [independent Helm chart and explicit migration image](kubernetes.md).

## Local evaluation

Requirements: Docker with Compose v2+, Make, and Python 3.11+. Native Go, Rust
and Node.js are unnecessary for this path.

```sh
make up
make smoke
make status
```

`make up` creates `.env` if absent or adds missing Lyra settings without rotating existing values, builds the images, starts PostgreSQL and
Redis, then waits for the control plane, Lyra Engine and gateway. Compose uses health-based
dependencies; PostgreSQL initializes `control-plane/migrations/001_schema.sql`
only when its data volume is empty. Existing databases are never automatically
upgraded by this initialization hook. [Compose startup order](https://docs.docker.com/compose/how-tos/startup-order/)

The control plane listens publicly on `127.0.0.1:18888`, the gateway on
`127.0.0.1:8080`. Only the development override publishes datastore ports, and
only on loopback. Internal HTTP `18889` and gateway metrics `9090` remain inside
the deployment network. The authenticated usage URL includes the full
`/inner/api/v1/gateway/usage/report` path; the gateway derives the reservation
URL from that suffix.

The deployment persists PostgreSQL, Redis AOF and the Lyra Engine report outbox in named volumes. Gateway usage
reports are synchronous and have no local persistent queue or delivery directory.
`make down` stops containers without deleting data.
Keep `.env` with your backups: replacing encryption keys can make stored
credentials unreadable. Do not run `docker compose down -v` against data you
intend to retain. Different checkouts require distinct Compose project names,
host ports and gateway instance IDs.

## One server with HTTPS

First verify the local deployment. On your server, generate `.env` with `make init`
and set two domain names you control:

```dotenv
CONSOLE_DOMAIN=console.example.com
GATEWAY_DOMAIN=gateway.example.com
```

Point their DNS records to the server and make ports 80/443 reachable. Keep
`BIND_ADDR=127.0.0.1`; Caddy is the public entry point. Then run:

```sh
docker compose --env-file .env \
  -f deploy/compose.yaml -f deploy/compose.tls.yaml \
  up -d --build --wait --wait-timeout 180
```

Caddy proxies the console and gateway separately, flushes gateway responses
without buffering, and persists its certificate state. Automatic public TLS
requires working DNS, reachable challenge ports and persistent certificate
storage. Domain ownership and certificate issuance must be verified on the
destination server; local container smoke does not exercise public ACME.
[Caddy HTTPS requirements](https://caddyserver.com/docs/automatic-https),
[reverse proxy streaming](https://caddyserver.com/docs/caddyfile/directives/reverse_proxy)

If you already operate an ingress proxy, reuse it to forward the two public
listeners. Configure trusted proxy CIDRs/hop counts for your actual topology
before relying on forwarded client IPs; the base deployment retains the
services' conservative defaults. Internal APIs and Redis must remain private.

This starts the software, not its third-party integrations. Provision accounts
through the existing registration flow, configure Turnstile and an external
mail dispatcher as needed, and configure allowed public HTTPS providers with
procurement funds and API keys. Monitoring is optional and requires a data
source. No default administrator, real provider credential or email dispatcher
is created. See [control-plane integration boundaries](../control-plane/README.md#integration-boundaries).

## Repeatable releases and upgrades

Build the two images from the same commit in CI with `make images`, publish
them to your own registry, and set `CONTROL_PLANE_IMAGE` and `GATEWAY_IMAGE` in
the server's `.env` to immutable digest references. `POSTGRES_IMAGE`,
`REDIS_IMAGE` and `CADDY_IMAGE` can also be pinned. Image publication is a
separate release operation; local builds do not publish anything.

```sh
docker compose --env-file .env -f deploy/compose.yaml -f deploy/compose.tls.yaml pull
docker compose --env-file .env -f deploy/compose.yaml -f deploy/compose.tls.yaml \
  up -d --no-build --wait --wait-timeout 180
make smoke
```

Back up PostgreSQL, Redis data and the Lyra report volume and preserve secrets before upgrading. Run `make init` to add missing Lyra settings without rotating existing values; see the [Lyra upgrade guide](lyra.md#upgrading-an-existing-installation). Apply any reviewed
database upgrade separately; the canonical initial schema is not an incremental
migration runner. Before replacing an older Gateway, drain or manually reconcile
its pending usage reports using the old version. The new version does not read
old queues or automatically migrate and replay their contents. Keep old and new
protocol versions compatible during replacement. Rolling back image digests
does not roll back database schema. Use the same Compose file set when stopping
or upgrading the TLS deployment.
[Single-server Compose deployments](https://docs.docker.com/compose/how-tos/production/)

For Compose, after backing up PostgreSQL and starting the existing database, run
`make migrate-upgrade` from the repository root to apply migrations 003–012 in
order. Each migration runs in its own transaction and execution stops on error.
For other deployments, apply the same SQL files in order.

For the supply reservation v2 contract, apply migrations 003–012 and upgrade
the control plane before upgrading Gateway. The new Gateway requires the v2
reservation endpoint and does not fall back to the legacy endpoint. An old
Gateway can continue using the v1 endpoint on the upgraded control plane.

## Legacy Gateway outbox maintenance

The current Gateway does not use or read an outbox. The standalone converter
described in [gateway builds and storage](gateway-build-storage.md#english) is
retained only for historical data conversion between older versions; it is not
part of a current-version upgrade. Preserve old volumes and data until pending
reports have been drained or manually reconciled. Do not assume the new Gateway
will replay them.

## Kubernetes path

The next deployment layer can reuse these images. Use a Deployment and ClusterIP
Service for the control plane, a separate internal Service for `18889`, and an
Ingress or Gateway API HTTPRoute for the public console and gateway. Inject
secrets with a Secret or your existing secret controller. Use managed or
separately operated PostgreSQL and Redis.

Run Lyra Engine as a separate internal service with durable storage for its report outbox; see the [Lyra guide](lyra.md). The gateway needs no per-instance persistent volume for usage delivery. Configure
health/readiness probes, graceful termination and private access to internal
APIs. Reports use bounded in-process retries; process crashes do not leave a local
queue for recovery. Run schema initialization as a controlled fresh-install Job
and database upgrades as separate reviewed jobs. Cluster storage, ingress and
availability choices are environment-specific; this repository provides
executable Compose files and this Kubernetes design, not a validated Helm chart.

## What the checks establish

- `make build`: native console, Go and Rust compilation from source.
- `make verify`: existing unit/integration checks and repository conventions;
  Docker is required for Rust container tests.
- `make smoke`: both listeners, embedded HTML/JS/CSS, and unauthenticated
  rejection. It does not make billable upstream calls or test mail delivery.
- `control-plane/compose.yaml`: retained only for the existing disposable
  control-plane smoke harness. Use `deploy/compose.yaml` for product deployment;
  do not start both environments on the same datastore ports.
