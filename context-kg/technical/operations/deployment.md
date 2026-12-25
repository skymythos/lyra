---
type: Operations Guide
title: Docker Compose release appendix
description: Version-specific Compose artifacts, configuration, upgrades and troubleshooting.
tags: [deployment, docker-compose, https]
---

# Docker Compose release appendix

[简体中文](deployment.zh-CN.md)

Use this appendix from the tag or commit linked by your [GitHub Release](https://github.com/skymythos/lyra/releases).
For installation walkthroughs, see the [Lyra deployment guide](https://skymythos.ai/docs/lyra/deployment/).
The chart and migration image have their own [Kubernetes appendix](kubernetes.md).

## Release artifacts and requirements

The release bundles require Docker and Compose v2.20 or later and support Linux amd64 and arm64.
Download your archive and `SHA256SUMS` from the same release. Compare the hash reported by
`sha256sum <archive>` on Linux or `shasum -a 256 <archive>` on macOS with the matching checksum.
The Compose file pins the images from `ghcr.io/skymythos/lyra-control-plane` and
`ghcr.io/skymythos/lyra-gateway` by digest. Releases also publish the
`ghcr.io/skymythos/lyra-migrations` image and Helm artifacts.

| Archive | Layout |
| --- | --- |
| `lyra-compose.tar.gz` | `all`, one Rust process with the embedded Engine |
| `lyra-compose-split.tar.gz` | `split`, separate Gateway and Engine containers |
| `lyra-compose-gateway-only.tar.gz` | `gateway-only`, inference without orchestration |

All bundles include the control plane and console. Each extracts to the directory named after the archive without
`.tar.gz`. The bundled Compose workflow supports **new installations only**. Dedicate an empty database and volume
set to the chosen layout. Existing installations use their version-specific upgrade procedures.

## Configuration and data

- **Files and ports.** The bundle loads `compose.yaml`, `control-plane.yaml`, `gateway.yaml` and
  `engine.yaml` for `split`. Recreate affected services after editing the application YAML. The console
  and Gateway bind to `127.0.0.1:18888` and `127.0.0.1:8080`, respectively. PostgreSQL, Redis,
  internal HTTP and metrics stay on the deployment network.
- **Project identity.** The default Compose project name comes from the extracted directory name.
  Preserve that name and the generated volumes on subsequent starts. Use the same project settings
  to inspect or stop services.
- **Backups.** Back up the configuration and named volumes for PostgreSQL, Redis, generated credentials,
  `source-secrets`, and, in `all` and `split`, Engine reports (`lyra-data`). Preserve the encryption
  key to keep saved provider credentials readable. Test restoring a consistent set of files and
  volumes. Use `docker compose down` to retain data volumes.
- **Startup failures.** Check `docker compose ps` and `docker compose logs` in the extracted directory.
  If bootstrap detects existing data or credentials but no `source-secrets` volume, restore the
  matching source volume from the same backup. Check PostgreSQL and Redis readiness before restarting
  the application services.

For remote access, configure the console's public HTTPS origin in `console.site_url` and
`server.public_http.cors_allowed_origins` before recreating the control plane. Keep PostgreSQL,
Redis and the internal API private. For an existing ingress proxy, preserve gateway streaming and
configure trusted proxy CIDRs and hop counts for its topology.

### Optional composition call content

Content capture is off by default. For `all` or `split`, set `engine.content_capture_ttl_seconds` in the file that runs the Engine and `data.lyra_content_capture_ttl_seconds` in the control plane to the same integer between 1 and 86400. Both services must use the same Redis database. Restart both services. For Helm, set [`engine.contentCaptureTTLSeconds`](kubernetes.md). Set the value to 0 to stop recording and reading content. Existing keys keep their original expiry.

In **Call Logs**, open a composition and select a node to see the request Lyra sent to the Gateway and the public text answer. The synthesis input includes the original request and links to successful candidates in the order passed to synthesis. The Gateway can adapt the request for a provider. Only administrators and members who can access their own calls can read the corresponding content. Expired, failed, oversized (over 256 KiB per snapshot) or unavailable captures leave billing and execution metadata available.

Treat captured content as sensitive. The Engine masks recognized credential and private content patterns and may hide derived answers to avoid repeating a secret. It excludes transport headers and separate model reasoning. Pattern matching cannot identify every secret or personal detail in free text. Redis TTL limits online access. Protect persistence files and backups separately and review their retention before enabling capture.

## Source deployment configuration

Use the [contribution guide](../../../CONTRIBUTING.md#source-installation) for the source startup
workflow. The active `.local/deployment/current/` directory holds `native/`, `compose/` and
`secrets/`. Before the first start, `python3 scripts/init_env.py --layout split` generates
an additional `engine.yaml`; `--layout gateway-only` selects inference only. Subsequent initialization
preserves the chosen layout and credentials. Each process reads versioned YAML at startup.
Use different Compose project names, host ports and gateway instance IDs for separate checkouts.

The authenticated usage report URL ends in `/inner/api/v1/gateway/usage/report`. The Gateway
derives the reservation URL from this suffix. Internal HTTP uses port `18889` and metrics
`9090` inside the deployment network. The development override publishes datastore ports
on loopback. [Control plane integration boundaries](../../../control-plane/README.md#integration-boundaries)

The source TLS overlay uses `compose/Caddyfile` with separate console and gateway names and
persistent certificate state. For fresh configuration, the generator accepts `--console-domain`
and `--gateway-domain`. For active configuration, update the Caddyfile and the control plane's
public origins together. Use the same `python3 scripts/dev.py compose --tls` file set for pull,
startup and shutdown. Verify DNS and certificate issuance on the destination host.
[Caddy HTTPS requirements](https://caddyserver.com/docs/automatic-https)

## Source deployment releases and upgrades

Back up PostgreSQL, Redis, the report volume, secrets and active configuration.
Preserve the existing Compose project and volume names. Build images from the same
reviewed commit with `make images` and set the published digests in
`compose/settings.yaml` under `images.control-plane` and `images.gateway`.

For an existing supported database, start PostgreSQL and run `make migrate-upgrade` from
the repository root to apply migrations 003–012 in order. For other deployment methods,
use the same SQL sequence. Each migration runs in its own transaction and the runner
stops on error. Apply `001_schema.sql` only to an empty database. Rollback of images
leaves the applied schema in place.

Migrate the database and update the control plane before deploying a Gateway that uses
supply reservation v2. The upgraded control plane continues serving v1 during the transition.
The new Gateway requires v2. For prebuilt source deployments using the TLS overlay, pull the
pinned images and use `python3 scripts/dev.py compose --tls up -d --no-build --wait --wait-timeout 180`
after reviewing the database upgrade.

### Legacy Lyra schema

For an earlier source installation that still needs the additive Lyra schema, preview the SQL
with `python3 scripts/upgrade_lyra.py` and apply it with `make upgrade-lyra`. It adds missing
Lyra tables, indexes and nullable usage associations while retaining existing rows. Source
`make up` and `make up-prebuilt` run this step after PostgreSQL starts and before the apps.
Track this additive step separately from the numbered migration sequence.

### Convert a legacy installation

Keep the old `.env`, Compose files and images for rollback. Export the effective
`llm_gateway`, `model_catalog`, `gateway_internal` and `web_security` settings to a private
file. Build both binaries and prepare the candidate from the repository root.

```sh
make build
python3 scripts/upgrade_lyra.py --legacy-env .env --system-config /secure/effective-system-config.yaml
```

If there are no database overrides, use `--confirm-no-system-overrides`. The converter also accepts
`--legacy-compose-config` and `--gateway-args-file` for resolved Compose settings and gateway arguments.
Keep the exports private. Review the candidate, preserve the split layout, then select it with
`python3 scripts/upgrade_lyra.py --activate-candidate <candidate-directory>`. Both binaries
validate files before activation. Restore the legacy files and images together for rollback.

### Legacy Gateway outbox

Before replacing an older Gateway, use that version to drain or reconcile its pending usage
reports. The current Gateway reports synchronously. The [standalone outbox converter](gateway-build-storage.md#english)
is for historical data conversion between older versions. Keep old data until reconciliation is complete.
The Engine's `lyra-data` volume holds execution reports and should persist across replacement.

## Verification

`make smoke` checks listeners, embedded console assets and unauthenticated rejection. Verify
provider inference, usage settlement and external integrations separately. The
[control plane Compose harness](../../../control-plane/README.md#local-development) and the
source product stack need separate datastore ports.
