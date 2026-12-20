---
type: API Contract
title: Platform integration and managed member provisioning
description: Versioned OpenID Connect and managed member provisioning contracts.
tags: [oidc, provisioning, openapi]
---

# Platform identity and provisioning

[简体中文](platform-integration.zh-CN.md)

See the [platform integration guide](https://skymythos.ai/docs/lyra/platform-integration/) for setup. The [OpenAPI specification](integration.openapi.yaml) and the following behavior apply to this source revision. Lyra and the OpenID Connect provider operate with separate databases, JWT signing secrets and browser cookies. The native console manages suppliers, models, members, projects and keys.

## Configuration contract

Provisioning reads `integration.installation_id`, `integration.issuer` and `integration.token_file` from `control-plane.yaml`. The token must contain at least 32 bytes. It grants only the five advertised integration operations for that installation and issuer. It does not authenticate internal administrative endpoints or model inference. Model requests still require an individual or project API key. Both features can be omitted. Configuring `integration` alone enables backend provisioning. Account and key creation occurs through explicit operations.

Native single sign-on reads `oidc.issuer`, `oidc.client_id`, `oidc.client_secret_file` (at least 32 bytes), and `oidc.redirect_url`. Enabling OIDC requires a configured `integration` section with the same issuer. The provider registration must match the exact callback URL ending in `/api/v1/auth/oidc/callback` and support authorization-code flow with `openid profile email`, client-secret Basic authentication, PKCE S256, RS256, and a `platform_role` (`admin` or `member`) claim. Workspace roles must not be translated to platform administrator. HTTPS is required; `oidc.allow_http: true` in a local environment permits loopback HTTP for explicit local testing only. Discovery and token/JWKS endpoints cannot downgrade to arbitrary HTTP, and backchannel redirects are rejected.

The native sign-in page offers “Sign in with platform account”. Code exchange verifies state, a browser-binding HttpOnly cookie, issuer, audience, signature, expiry, authorized party and nonce. PKCE verifier and nonce live in Redis under a five-minute, one-use transaction. A successful callback creates the ordinary native server-side session and redirects to the console; neither an access token nor refresh token enters the URL. If the provider uses an external login such as Lark, its own session and authorization-resume flow remain responsible for that upstream login. This integration does not require knowledge of that external provider.

## Provisioning behavior

Member ensure takes stable `issuer`, `subject` and matching `external_id`, plus current email, name, platform role and access status. Identity is bound by issuer and subject, never email. An email collision rejects provisioning instead of adopting an existing local account. A new managed account has no local password; its existing single default personal key is reused. Both “provision, then sign in” and “sign in, then provision” resolve the same member. An empty database can be initialized only by a trusted active administrator; an ordinary SSO member cannot claim it. The first managed administrator initializes native platform settings, so no separate local-password setup is needed.

The `/api/v1/integrations/*` endpoints authenticate with the distinct `X-Platform-Authorization` header. Capability negotiation advertises `version: v1`, `catalog_version: ai-gateway.v1` and exact operation names. Member and credential ensure are idempotent and serialized against concurrent provisioning. Credential delivery decrypts the existing stored key so a lost response can be retried without rotation. Never log, publish, place in a URL or expose this backend-delivered value to a browser. Responses use `Cache-Control: no-store`. A disabled key remains disabled; explicit native administrator rotation is separate from ensure.

`platform-credential/ensure` requires a currently active managed administrator and creates or reuses a project owned by the installation. Its default project key is separate from every administrator's personal key. Suspending a member revokes their native sessions and disables their personal key, including already-issued access tokens through current session/account checks. It does not disable the installation's project key. Restoration reuses the same identity and personal key; a key disabled manually before suspension remains disabled. Local bootstrap-administrator protections remain in force. A transaction explicitly marked by trusted identity synchronization may update a bound managed creator's role/access, while deletion and account removal remain prohibited.

PostgreSQL changes commit before Redis projection is acknowledged. A projection failure returns HTTP 503 rather than reporting completed synchronization; retrying the same ensure repairs that committed identity/key. During a Redis outage an already-cached model credential may remain usable until propagation succeeds; PostgreSQL-backed native session revocation is immediate. Operators must monitor failed provisioning and retry it, rather than treating database commit as proof that every Gateway cache has converged.

## Schema

Fresh installations use [001_schema.sql](../../../control-plane/migrations/001_schema.sql). Existing installations apply the additive [003_platform_integration.sql](../../../control-plane/migrations/003_platform_integration.sql) as part of the upgrade sequence. It adds identity and project bindings and updates the creator-protection function while preserving existing accounts, secrets and usage. The [Compose](../operations/deployment.md#source-deployment-releases-and-upgrades) and [Helm](../operations/kubernetes.md#explicit-initialization-and-upgrade) appendices document the upgrade entry points and data to retain.
