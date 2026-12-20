---
type: Operations Guide
title: Kubernetes deployment
description: Install Lyra with Helm, check readiness and run database migrations.
tags: [kubernetes, helm, migrations]
---

# Kubernetes deployment

[简体中文](kubernetes.zh-CN.md)

The chart in `deploy/helm/ai-gateway` runs a control plane with an embedded console and a data plane. Supply an externally managed PostgreSQL and Redis. Clients use the versioned integration API.

## Configuration and layout

Set `layout` in the values file. A new release defaults to `all`, one Rust process with an embedded Engine. Select `split` for separate Gateway and Engine containers in the same Pod, or `gateway-only` to omit orchestration. Keep `split` for the first upgrade of a legacy release. Later upgrades preserve the recorded layout unless explicitly changed. Drain accepted work before a separate layout change.

Each process receives a versioned YAML file from a ConfigMap. Secret keys are read from mounted files. Before upgrading, move any deployment settings previously supplied by database overrides into `controlPlane.gatewayBaseURL`, `controlPlane.corsAllowedOrigins`, `controlPlane.llmGateway` and `controlPlane.modelCatalog`. Both upstream sections accept `baseURL`, `existingSecret` and `apiKeySecretKey` (default `api-key`). Keep credentials outside values. Review the rendered files and preserve the original Secret objects and values for rollback.

## Release artifacts and prerequisites

Download `ai-gateway-<version>.tgz`, `images.yaml` and
`SHA256SUMS` from the same [GitHub Release](https://github.com/skymythos/lyra/releases).
Check the downloaded files against `SHA256SUMS` before installation. The chart
archive and the image override are version-matched. `images.yaml` pins the
control-plane, Gateway and migration images to GHCR digests. Keep it with the
release artifacts and include it in every Helm invocation, after your other
values files, so the selected images stay consistent.

For a source build, build the control-plane and Gateway images from
the same reviewed commit. Build the additional migration image and package the
chart from the repository root.

```sh
docker build -f deploy/migrations.Dockerfile -t ai-gateway-migrations:review .
helm package deploy/helm/ai-gateway --destination /tmp/ai-gateway-release
```

Publish the images through your release process and supply immutable digest
references in installation values. The migration image contains the initial
schema and incremental SQL. It is not a generic PostgreSQL initialization
image. Source build and packaging commands do not publish images.

Before installation, provide Kubernetes 1.26+, Helm 3 or 4, a CNI enforcing
NetworkPolicy, a StorageClass (or an existing report-outbox PVC), private
PostgreSQL and Redis, and public HTTPS ingress for the console and model API.
Configure ingress and certificates yourself. Restrict console access to the installer until the first administrator has been created. Route only the
control-plane public Service port 18888 and Gateway Service port 8080. Never
expose the internal Service port 18889, Redis, or PostgreSQL publicly.

Create these Secrets in the target namespace outside the Helm release, using
your secret manager rather than command-line literals or committed YAML:

| Reference | Required keys |
| --- | --- |
| `existingSecret` | `jwt-secret`, `internal-api-token`, `encryption-key`, `gateway-callback-token`, `lyra-engine-token`, `lyra-gateway-token`, `lyra-delegation-key` |
| `postgresql.existingSecret` | `database-url` (override with `dsnKey`) |
| `redis.existingSecret` | `redis-password` (override with `passwordKey`) |
| `integration.existingSecret`, if enabled | `integration-token` (override with `tokenKey`) |
| `oidc.existingSecret`, if enabled | `client-secret` (override with `clientSecretKey`) |

Runtime keys use the same formats as the source Compose installation generated
by `make init`. Keep the database DSN, configuration encryption key and all existing
identity/credential secrets across upgrades. Integration tokens, OIDC client
secrets and users' model API keys have separate purposes and must not be reused.

## New installation

Check your cluster context and target namespace. This example uses an existing `lyra` namespace, a dedicated empty database and the default StorageClass. Create the first three Secrets listed above in that namespace. Generate each of the seven runtime keys independently from 32 cryptographically random bytes encoded as 64 lowercase hexadecimal characters. Save the following as `values.yaml` and replace the console origin and Redis address. For Redis over TLS, add `tls: true` under `redis`.

```yaml
existingSecret: gateway-runtime
consoleOrigin: https://console.example.test
postgresql:
  existingSecret: gateway-database
redis:
  address: redis:6379
  existingSecret: gateway-redis
```

Replace `VERSION` with the downloaded chart version. Run this only after confirming the target database is empty.

```sh
helm install lyra ./ai-gateway-VERSION.tgz -n lyra \
  -f values.yaml -f images.yaml \
  --set migration.enabled=true --set migration.mode=initialize --wait
kubectl -n lyra get pods,svc,pvc
```

Check that both application Pods are Ready and the reports PVC is Bound. Expect HTTP 200 from `/healthz` on the HTTPS console origin and `/ready` on the gateway. An unauthenticated request to `/v1/models` on the gateway should return 401. Create the first administrator before opening the console to your team. Then [make a request](../../../README.md#connect-an-app) and check the usage record.

### Optional settings

Example nonsecret values (omit `images` when using the matching release
`images.yaml`, otherwise replace the examples with published digests).

```yaml
images:
  controlPlane: registry.example/control-plane@sha256:REPLACE
  gateway: registry.example/gateway@sha256:REPLACE
  migrations: registry.example/migrations@sha256:REPLACE
existingSecret: gateway-runtime
consoleOrigin: https://maas.example.test
postgresql:
  existingSecret: gateway-database
redis:
  address: redis.example.test:6379
  existingSecret: gateway-redis
  tls: true
persistence:
  existingClaim: gateway-reports
integration:
  enabled: true
  installationID: platform-example
  issuer: https://identity.example.test/oidc
  existingSecret: gateway-integration
oidc:
  enabled: true
  issuer: https://identity.example.test/oidc
  clientID: maas
  redirectURL: https://maas.example.test/api/v1/auth/oidc/callback
  existingSecret: gateway-oidc
```

OIDC and integration are disabled by default. Enable each explicitly. Register
that exact callback URI at the identity provider. Integration and OIDC issuer
values must match when both are enabled. The Kubernetes chart requires HTTPS;
local HTTP protocol testing uses the explicit application switches outside this
production chart. The native login page remains responsible for SSO; the chart
does not precreate an administrator or choose a client's model gateway.

## Explicit initialization and upgrade

Migrations are disabled by default. For a **new empty database**, explicitly use
`migration.enabled=true` and `migration.mode=initialize`. A pre-install Job runs
`001_schema.sql` from the migration image. The runner takes a database advisory
lock and rejects a nonempty public schema before any initial-schema changes.

For an existing supported database, back it up and select
`migration.enabled=true` and `migration.mode=upgrade`. The runner applies migrations 003–012 in order. It never reruns the initial
schema. Migration 003 also updates the creator guard: local creators stay protected, while a bound
managed creator's role/access may be synchronized only in the matching managed
identity transaction. Deletion and account removal remain forbidden. Existing
account and credential rows are not rewritten. Earlier
releases may require their own prerequisites, including the existing
[Lyra upgrade procedure](../../business/lyra.md#upgrading-an-existing-installation). This runner
does not replace those procedures or replay legacy Gateway outboxes.

For an existing supported database, use this separate command only after backup
and migration review.

```sh
helm upgrade lyra ./ai-gateway-VERSION.tgz -n lyra \
  -f values.yaml -f images.yaml \
  --set migration.enabled=true --set migration.mode=upgrade --wait
```

For a source build, use `deploy/helm/ai-gateway` as the chart path and provide
your own immutable image references in the values file.

A failed migration blocks Helm. Migration SQL is never retried automatically. If a new Pod’s first database connection is refused, check network and database readiness from the same namespace and inspect whether the migration wrote any data. Inspect the
retained Job and PostgreSQL errors; do not delete data or switch to initialize.
After successful schema application, ordinary image-only upgrades can keep
`migration.enabled=false`. Helm rollback changes images, not database schema.
Use application versions compatible with the applied schema, or a separately
reviewed restore procedure.

The Engine report PVC has `helm.sh/resource-policy: keep`; an existing claim is
never created or owned by this chart. Reuse the same release name and namespace,
claim, PostgreSQL, Redis and Secret references. Preserve users, identity links,
API keys, balances, usage history and outstanding Engine reports. Drain existing
work before Gateway replacement; the Deployment uses `Recreate` for the shared
single-writer volume. Never delete retained volumes to resolve an upgrade error.
After updating a referenced Secret, change `secretRevision` in the values file to trigger a coordinated rollout. Verify the credentials after restart.

## Verification

```sh
python3 deploy/helm/test-chart.py
python3 deploy/test-migrations.py
```

The first command renders templates only (Helm and PyYAML required). The second
uses an already available `postgres:16-alpine` Docker image and creates/removes
only its own disposable database container. It checks initialization refusal,
repeatable incremental migration and retention of an existing administrator,
personal API key, platform settings and a stored probe row. The test builds a migration image by default. Pass `--config tests.yaml` with `migration_image` to reuse a local image. Neither
check proves Kubernetes scheduling, PVC behavior, ingress TLS, real SSO tenant
access, provider inference or an existing installation's successful upgrade.
Verify those on the intended environment before switching traffic.
