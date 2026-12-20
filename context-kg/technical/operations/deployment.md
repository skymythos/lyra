---
type: Operations Guide
title: Deployment
description: Install, configure, upgrade and back up Lyra with Docker Compose.
tags: [deployment, docker-compose, https]
---

# Deployment

[简体中文](deployment.zh-CN.md)

For Kubernetes, see the [Helm chart and explicit migration image](kubernetes.md).

## Install from a release

Download `lyra-compose.tar.gz` and
`SHA256SUMS` from the same [GitHub Release](https://github.com/skymythos/lyra/releases).
Calculate the archive's SHA-256 with `sha256sum lyra-compose.tar.gz` on Linux
or `shasum -a 256 lyra-compose.tar.gz` on macOS, and compare it with the
matching entry in `SHA256SUMS`. Then extract and start the package.

```sh
tar -xzf lyra-compose.tar.gz
cd lyra-compose
docker compose up -d
docker compose ps
```

The host needs Docker and Docker Compose v2.20 or later. The images target Linux
amd64 and arm64. You do not need application build tools. The Compose file
pins the Lyra images from `ghcr.io/skymythos/lyra-control-plane` and
`ghcr.io/skymythos/lyra-gateway` by digest. The release also supplies the
`ghcr.io/skymythos/lyra-migrations` image and Helm artifacts for Kubernetes.

Once the services are healthy, open <http://localhost:18888>. Create the first
administrator on the sign-in page. There is no default password. The
administrator can then create members, configure a provider and grant model
access. See the [first-use steps](../../../README.md#get-started). The gateway listens
on `127.0.0.1:8080`. PostgreSQL, Redis, the internal control API and metrics are
not exposed as host ports.

The default archive runs Gateway and Engine in one process (`all`). The same
release also provides `lyra-compose-split.tar.gz` for separate Gateway and
Engine containers, and `lyra-compose-gateway-only.tar.gz` for inference without
Lyra orchestration. Each extracts to a directory matching its archive name
without `.tar.gz`. All three include the control plane and console. Choose a
layout before installing and run the same `docker compose` commands inside
that directory. All layouts use the same default host ports.

This first release-package workflow is **for new installations only**. Do not
point it at an existing database or volumes, replace an older installation in
place, or switch an existing installation's layout using another archive.
Migration and in-place upgrades between releases are not provided by this
package. The source deployment procedures below are separate workflows.

## Configuration and data

The package contains `compose.yaml`, `control-plane.yaml`, `gateway.yaml`, and,
for `split`, `engine.yaml`. Back up these files before customization. Changes to
application YAML take effect after recreating the services, for example with
`docker compose up -d --force-recreate`. Use `docker compose logs` to
inspect startup and `docker compose down` to stop the stack while retaining
its named volumes.

On first start, the package generates private credentials and initializes an
empty PostgreSQL database. The default Compose project name comes from the
extracted directory name. Keep that directory name and the same project name on
subsequent starts. Do not override it with `-p` or `COMPOSE_PROJECT_NAME`.
PostgreSQL, Redis, generated secrets and, for `all` and `split`, Engine reports
use named volumes. Securely back up the deployment files and all of these
volumes together, including the `source-secrets` volume. If that source volume
is missing while database or other credential volumes remain, initialization
stops. Restore the original matching source volume. Preserve the encryption
key: replacing it can make stored provider credentials unreadable. Plan and
test a consistent restore before relying on the backup. Never use `docker
compose down -v` on data you need to retain.

For remote access, run an operator-managed HTTPS reverse proxy in front of the
loopback console and gateway listeners. Set `console.site_url` and
`server.public_http.cors_allowed_origins` in `control-plane.yaml` to the console's
public HTTPS origin, then recreate the service. Configure DNS, certificates and
streaming at the proxy, and set trusted proxy CIDRs and hop counts for your
actual topology before relying on forwarded client IPs. Keep the database,
Redis and internal APIs private. The release package does not configure a
public proxy or issue certificates.

## Source deployment and local evaluation

The commands in the following source deployment sections run from the
repository root and are not part of the standalone release archive. Docker
with Compose v2.20+, Make, Python 3.11+ and PyYAML 6 are required. The container
workflow supplies the application toolchains.

```sh
make up
make smoke
make status
```

For new installations `make up` prepares `.local/deployment/current/`, builds the images and waits for healthy dependencies. The empty PostgreSQL volume receives `001_schema.sql`. Review upgrades separately for an existing database. Convert legacy settings before the first start.

Each process reads one versioned YAML file. The active directory contains `native/` and `compose/` configurations and separate `secrets/`. The control plane reads `control-plane.yaml`. A new `gateway.yaml` runs Gateway and Engine in the same Rust process (`mode: all`). For separate processes run `python3 scripts/init_env.py --layout split` before the first start. This also creates `engine.yaml`. Use `--layout gateway-only` to omit orchestration. Repeating initialization preserves the selected layout and credentials. Change files and restart the affected services. Application environment variables cannot override files.

The control plane listens publicly on `127.0.0.1:18888`, the gateway on
`127.0.0.1:8080`. Only the development override publishes datastore ports, and
only on loopback. Internal HTTP `18889` and gateway metrics `9090` remain inside
the deployment network. The authenticated usage URL includes the full
`/inner/api/v1/gateway/usage/report` path; the gateway derives the reservation
URL from that suffix.

The deployment persists PostgreSQL, Redis AOF and the Lyra Engine report outbox in named volumes. Gateway usage
reports are synchronous and have no local persistent queue or delivery directory.
`make down` stops containers without deleting data.
Back up the active directory and its secret files securely. Replacing encryption keys can make stored credentials unreadable. Do not run `docker compose down -v` against data you
intend to retain. Different checkouts require distinct Compose project names,
host ports and gateway instance IDs.

## Source deployment on one server with HTTPS

Point both DNS names at your host, allow ports 80 and 443, and keep the application ports on loopback. For a fresh installation run the following commands. For an existing file deployment, edit `compose/Caddyfile` and the public origins in `compose/control-plane.yaml` before running the second command.

```sh
python3 scripts/init_env.py --console-domain console.example.com --gateway-domain gateway.example.com
python3 scripts/dev.py compose --tls up -d --build --wait --wait-timeout 180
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

This starts the software, not its third-party integrations. Create the first
administrator on the sign-in page, then use the console to create members.
Configure Turnstile and an external mail dispatcher as needed, and configure
allowed public HTTPS providers with procurement funds and API keys. Monitoring
is optional and requires a data source. No default administrator, real provider
credential or email dispatcher is created. See [control-plane integration boundaries](../../../control-plane/README.md#integration-boundaries).

## Source deployment releases and upgrades

Back up PostgreSQL, Redis, the report volume, secrets and the previous deployment files. Preserve your Compose project name and the existing volume names. Build images from the same commit with `make images`. Pin the published digests under `images.control-plane` and `images.gateway` in `compose/settings.yaml`.

### Convert a legacy installation

Keep the original `.env`, Compose files and images for rollback. Export the effective `llm_gateway`, `model_catalog`, `gateway_internal` and `web_security` settings to a private file. With local build tools installed, prepare a candidate from the repository root.

```sh
make build
python3 scripts/upgrade_lyra.py --legacy-env .env --system-config /secure/effective-system-config.yaml
```

When there are no database overrides, replace `--system-config …` with `--confirm-no-system-overrides`. Supply `--legacy-compose-config` and `--gateway-args-file` for custom resolved Compose settings and gateway arguments. Treat all exports as sensitive. Review the generated candidate, preserve the split layout, then run `python3 scripts/upgrade_lyra.py --activate-candidate <candidate-directory>`. Both binaries validate files before the active link changes. The new binaries ignore legacy variables. Restore old files and images together to roll back.

For an existing HTTPS deployment using prebuilt images, run the following after reviewing the database upgrade.

```sh
python3 scripts/dev.py compose --tls pull
python3 scripts/dev.py compose --tls up -d --no-build --wait --wait-timeout 180
make smoke
```

Apply any reviewed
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

## Kubernetes

Use the [Helm chart and explicit migration jobs](kubernetes.md). Reuse your existing database, Redis, credentials and report volume. Drain accepted calls before replacing the writer for that volume.

## What the source checks establish

- `make build`: native console, Go and Rust compilation from source.
- `make verify`: existing unit/integration checks and repository conventions;
  Docker is required for Rust container tests.
- `make smoke`: both listeners, embedded HTML/JS/CSS, and unauthenticated
  rejection. It does not make billable upstream calls or test mail delivery.
- `control-plane/compose.yaml`: retained only for the existing disposable
  control-plane smoke harness. Use `deploy/compose.yaml` for product deployment;
  do not start both environments on the same datastore ports.
