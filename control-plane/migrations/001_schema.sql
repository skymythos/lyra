-- =============================================================================
-- Gateway Control Plane — canonical PostgreSQL schema
-- =============================================================================
-- Single source of truth for an empty installation. Any schema change must update this file.
-- This file does not migrate historical commercial installations or load sample data.
--
-- Conventions (Spec §2):
--   * Exact money uses numeric(38,18); integer cents remain display projections.
--   * Timestamps are timestamptz (UTC storage, client-tz display).
--   * IDs are bigint (snowflake, generated app-side); the frontend encodes them
--     as <prefix>_<base36> (u_/ws_/key_/m_/exp_/notif_/cls_).
--   * Critical ownership and settlement relationships use explicit constraints.
--   * JSON columns are jsonb (indexable/queryable).
--   * Enums: stable sets use CREATE TYPE ... AS ENUM.
-- =============================================================================

-- Required extensions ---------------------------------------------------------
CREATE EXTENSION IF NOT EXISTS pgcrypto;
-- gen_random_uuid()
CREATE EXTENSION IF NOT EXISTS pg_trgm;
-- trigram indexes for logs/list q

-- =============================================================================
-- §2.0 Common enum types
-- =============================================================================
DO $$ BEGIN
  CREATE TYPE user_status           AS ENUM ('active','closing','closed');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE user_role             AS ENUM ('admin','member');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE user_access_status         AS ENUM ('active','suspended');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE apikey_status         AS ENUM ('active','disabled','deleted');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE apikey_scope_type     AS ENUM ('user','project');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE project_status        AS ENUM ('active','disabled');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE routing_status        AS ENUM ('active','paused');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE user_locale           AS ENUM ('zh-CN','en-US');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
-- =============================================================================
-- §2.1 Auth / Account
-- =============================================================================
CREATE TABLE IF NOT EXISTS users (
  id                    bigint PRIMARY KEY,
  email                 varchar(320) NOT NULL,
  email_normalized      varchar(320) NOT NULL,
  password_hash         varchar(255) NOT NULL,
  name                  varchar(128) NOT NULL,
  avatar_url            varchar(1024),
  status                user_status NOT NULL DEFAULT 'active',
  role                  user_role NOT NULL DEFAULT 'member',
  access_status         user_access_status NOT NULL DEFAULT 'active',
  joined_at             timestamptz NOT NULL DEFAULT now(),
  last_active_at        timestamptz,
  removed_at            timestamptz,
  day_limit_usd_cents    bigint DEFAULT 0,
  d7_limit_usd_cents     bigint DEFAULT 0,
  d30_limit_usd_cents    bigint DEFAULT 0,
  limits_anchor         timestamptz NOT NULL DEFAULT now(),
  locale                user_locale NOT NULL DEFAULT 'zh-CN',
  locale_confirmed_at   timestamptz,
  timezone              varchar(64) NOT NULL DEFAULT 'Asia/Shanghai',
  last_login_at         timestamptz,
  password_changed_at   timestamptz,
  account_contact       varchar(320),
  billing_contact       varchar(320),
  is_profile_complete   boolean NOT NULL DEFAULT true,
  created_at            timestamptz NOT NULL DEFAULT now(),
  updated_at            timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_users_email_normalized UNIQUE (email_normalized)
);
CREATE INDEX IF NOT EXISTS idx_users_status ON users (status);
CREATE TABLE IF NOT EXISTS sessions (
  id                    bigint PRIMARY KEY,
  user_id               bigint NOT NULL,
  refresh_token_hash    varchar(64) NOT NULL,
  parent_token_hash     varchar(64),
  device_info           varchar(512),
  device_key_hash       varchar(64),
  expires_at            timestamptz NOT NULL,
  revoked_at            timestamptz,
  reused_at             timestamptz,
  created_at            timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_sessions_refresh_hash UNIQUE (refresh_token_hash)
);
CREATE INDEX IF NOT EXISTS idx_sessions_user_expires ON sessions (user_id, expires_at);
CREATE INDEX IF NOT EXISTS idx_sessions_device_key ON sessions (user_id, device_key_hash);
CREATE TABLE IF NOT EXISTS user_login_devices (
  id              bigint PRIMARY KEY,
  user_id         bigint NOT NULL,
  device_key_hash varchar(64) NOT NULL,
  user_agent      varchar(512) NOT NULL DEFAULT '',
  client_ip       inet,
  first_login_at  timestamptz NOT NULL,
  last_login_at   timestamptz NOT NULL,
  CONSTRAINT uk_user_login_device UNIQUE (user_id, device_key_hash)
);
CREATE INDEX IF NOT EXISTS idx_user_login_devices_recent
  ON user_login_devices (user_id, last_login_at DESC, id DESC);
CREATE TABLE IF NOT EXISTS platform_settings (
  id                       bigint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
  creator_user_id          bigint NOT NULL REFERENCES users(id),
  label                    varchar(128) NOT NULL,
  timezone                 varchar(64) NOT NULL DEFAULT 'Asia/Shanghai',
  api_key_default_limits   jsonb,
  settings                 jsonb,
  created_at               timestamptz NOT NULL DEFAULT now(),
  updated_at               timestamptz NOT NULL DEFAULT now()
);
-- Local bootstrap administrators retain access; trusted identity sync can revoke managed access.
CREATE OR REPLACE FUNCTION protect_platform_creator() RETURNS trigger AS $$
DECLARE creator_id bigint;
BEGIN
  SELECT creator_user_id INTO creator_id FROM platform_settings WHERE id = 1;
  IF OLD.id = creator_id THEN
    IF TG_OP = 'DELETE' THEN
      RAISE EXCEPTION 'platform creator cannot be deleted';
    END IF;
    IF NEW.id IS DISTINCT FROM OLD.id OR NEW.status <> 'active' OR NEW.removed_at IS NOT NULL THEN
      RAISE EXCEPTION 'platform creator cannot be removed';
    END IF;
    IF (NEW.role <> 'admin' OR NEW.access_status <> 'active') AND NOT (
      COALESCE(current_setting('app.managed_identity_sync', true), '') = OLD.id::text AND
      EXISTS (SELECT 1 FROM platform_identities WHERE user_id = OLD.id)
    ) THEN
      RAISE EXCEPTION 'platform creator must remain active admin';
    END IF;
  END IF;
  IF TG_OP = 'DELETE' THEN RETURN OLD; ELSE RETURN NEW; END IF;
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS trg_protect_platform_creator ON users;
CREATE TRIGGER trg_protect_platform_creator
BEFORE UPDATE OR DELETE ON users
FOR EACH ROW EXECUTE FUNCTION protect_platform_creator();
CREATE TABLE IF NOT EXISTS audit_events (
  id               bigint PRIMARY KEY,
  actor_user_id    bigint NOT NULL,
  actor_role       user_role NOT NULL,
  action           varchar(128) NOT NULL,
  target_type      varchar(64),
  target_id        varchar(128),
  target_name      varchar(256),
  outcome          varchar(16) NOT NULL CHECK (outcome IN ('succeeded', 'failed', 'denied')),
  business_code    int NOT NULL DEFAULT 0,
  trace_id         varchar(128),
  source_ip        inet,
  user_agent       varchar(512),
  attributes       jsonb NOT NULL DEFAULT '{}'::jsonb,
  occurred_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_audit_time ON audit_events (occurred_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_audit_actor_time ON audit_events (actor_user_id, occurred_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_audit_action_time ON audit_events (action, occurred_at DESC, id DESC);
-- =============================================================================
-- §2.3 API Keys
-- =============================================================================
CREATE TABLE IF NOT EXISTS api_keys (
  id                     bigint PRIMARY KEY,
  scope_type             apikey_scope_type NOT NULL,
  scope_id               bigint NOT NULL,
  name                   varchar(128) NOT NULL,
  use                    varchar(256),
  secret_hash            varchar(64) NOT NULL,
  secret_prefix          varchar(32) NOT NULL,
  secret_encrypted       text,
  day_limit_usd_cents    bigint,
  d7_limit_usd_cents     bigint,
  d30_limit_usd_cents    bigint,
  limits_anchor          timestamptz NOT NULL DEFAULT now(),
  status                 apikey_status NOT NULL DEFAULT 'active',
  auto_created           boolean NOT NULL DEFAULT false,
  last_used_at           timestamptz,
  rotated_at             timestamptz,
  deleted_at             timestamptz,
  name_reusable_at       timestamptz,
  created_at             timestamptz NOT NULL DEFAULT now(),
  updated_at             timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_apikey_secret_hash UNIQUE (secret_hash)
);
-- One non-deleted key per owning subject: one per user and one per project,
-- independent of the key name or status. scope_id has no foreign key because
-- its target table depends on scope_type; owners are soft-removed only.
CREATE UNIQUE INDEX IF NOT EXISTS uk_apikey_scope_active
  ON api_keys (scope_type, scope_id) WHERE status <> 'deleted';
CREATE INDEX IF NOT EXISTS idx_apikey_global_status ON api_keys (status);
CREATE INDEX IF NOT EXISTS idx_apikey_scope ON api_keys (scope_type, scope_id);

CREATE TABLE IF NOT EXISTS api_key_secret_history (
  id            bigint PRIMARY KEY,
  api_key_id    bigint NOT NULL,
  secret_hash   varchar(64) NOT NULL,
  valid_until   timestamptz NOT NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_aksh_secret_hash UNIQUE (secret_hash)
);
CREATE INDEX IF NOT EXISTS idx_aksh_valid_until ON api_key_secret_history (valid_until);
-- =============================================================================
-- §2.4 Projects
-- =============================================================================
CREATE TABLE IF NOT EXISTS projects (
  id          bigint PRIMARY KEY,
  name        varchar(128) NOT NULL,
  description text,
  status      project_status NOT NULL DEFAULT 'active',
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_projects_status ON projects (status);
CREATE TABLE IF NOT EXISTS project_members (
  id         bigint PRIMARY KEY,
  project_id bigint NOT NULL REFERENCES projects(id),
  user_id    bigint NOT NULL REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_project_member UNIQUE (project_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_project_members_user ON project_members (user_id);
-- =============================================================================
-- Monetary balances and usage accounting
-- =============================================================================
CREATE TABLE IF NOT EXISTS virtual_models (
  slug                varchar(128) PRIMARY KEY,
  family              varchar(128) NOT NULL,
  name                varchar(128) NOT NULL,
  description         text NOT NULL DEFAULT '',
  status              varchar(16) NOT NULL
    CONSTRAINT ck_virtual_models_status CHECK (status IN ('live','preview','beta','offline')),
  default_visibility  varchar(16) NOT NULL DEFAULT 'restricted'
    CONSTRAINT ck_virtual_models_visibility CHECK (default_visibility IN ('public','restricted')),
  api_protocols       jsonb NOT NULL DEFAULT '[]',
  capabilities        jsonb NOT NULL DEFAULT '[]',
  modality_input      jsonb NOT NULL DEFAULT '[]',
  modality_output     jsonb NOT NULL DEFAULT '[]',
  context_window      int NOT NULL DEFAULT 0,
  max_output_tokens   int NOT NULL DEFAULT 0,
  billing_unit        varchar(32) NOT NULL,
  publish_timestamp   bigint NOT NULL DEFAULT 0,
  created_at          timestamptz NOT NULL DEFAULT now(),
  updated_at          timestamptz NOT NULL DEFAULT now()
);
-- Lyra model definitions are versioned separately from the public catalog.
CREATE TABLE IF NOT EXISTS lyra_models (
  slug varchar(128) PRIMARY KEY,
  name varchar(128) NOT NULL,
  description text NOT NULL DEFAULT '',
  mode varchar(16) NOT NULL CHECK (mode IN ('composition','auto')),
  enabled boolean NOT NULL DEFAULT false,
  version integer NOT NULL CHECK (version > 0),
  api_protocols jsonb NOT NULL DEFAULT '[]',
  candidate_models jsonb NOT NULL DEFAULT '[]',
  synthesizer_model text NOT NULL DEFAULT '',
  protocol_compositions jsonb NOT NULL DEFAULT '{}',
  router_models jsonb NOT NULL DEFAULT '{}',
  definition jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS lyra_model_versions (
  slug varchar(128) NOT NULL,
  version integer NOT NULL CHECK (version > 0),
  definition jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (slug, version)
);
CREATE TABLE IF NOT EXISTS lyra_execution_reports (
  execution_id varchar(128) PRIMARY KEY,
  api_key_id bigint NOT NULL,
  actor_user_id bigint,
  parent_request_id uuid NOT NULL,
  model varchar(128) NOT NULL,
  model_version integer NOT NULL,
  mode varchar(32) NOT NULL,
  status varchar(32) NOT NULL,
  input_tokens bigint NOT NULL DEFAULT 0,
  output_tokens bigint NOT NULL DEFAULT 0,
  total_tokens bigint NOT NULL DEFAULT 0,
  attempt_count bigint NOT NULL DEFAULT 0,
  duration_ms bigint NOT NULL DEFAULT 0,
  payload_hash char(64) NOT NULL,
  report_json jsonb NOT NULL,
  started_at timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_lyra_execution_reports_actor_started ON lyra_execution_reports (actor_user_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_lyra_execution_reports_key_started ON lyra_execution_reports (api_key_id, started_at DESC);
CREATE TABLE IF NOT EXISTS model_entitlements (
  id            bigint PRIMARY KEY,
  model_slug    varchar(128) NOT NULL,
  effect        varchar(16) NOT NULL
    CONSTRAINT ck_model_entitlements_effect CHECK (effect IN ('allow','deny')),
  source        varchar(16) NOT NULL
    CONSTRAINT ck_model_entitlements_source CHECK (source IN ('manual','plan','rollout','experiment')),
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uq_model_entitlements_source UNIQUE (model_slug, source)
);
CREATE INDEX IF NOT EXISTS idx_model_entitlements_workspace
  ON model_entitlements (model_slug);
-- =============================================================================
-- §2.6 Routing
-- =============================================================================
-- Routing policy: allowed_models + fallback strategy, bound to api keys.
-- A workspace can own multiple policies. Policies select all current/future
-- keys or an explicit key set; priority resolves overlapping matches. The
-- effective policy is pushed into each key's rl:apikey:{id}:cfg HASH (allowed_models / fallback_mode /
-- fallback_chains) — there is no workspace-level routing snapshot.
-- Gateway additionally receives a model_protocols JSON map in each API key's
-- Redis cfg; it is derived from the live catalog and is not persisted here.
CREATE TABLE IF NOT EXISTS routing_rules (
  id              bigint PRIMARY KEY,
  name            varchar(128) NOT NULL,
  status          routing_status NOT NULL DEFAULT 'active',
	api_key_scope   varchar(16) NOT NULL DEFAULT 'selected'
	  CONSTRAINT ck_routing_rules_api_key_scope CHECK (api_key_scope IN ('all', 'selected')),
	priority        int NOT NULL DEFAULT 100
	  CONSTRAINT ck_routing_rules_priority CHECK (priority BETWEEN 1 AND 1000), -- larger value wins
	allowed_models  jsonb NOT NULL DEFAULT '[]',   -- [] = all models; non-empty = direct-call allowlist
  fallback_mode   varchar(16) NOT NULL DEFAULT 'auto',  -- auto | explicit
  fallback_chains jsonb NOT NULL DEFAULT '[]',   -- [{primary_model,fallback_models}], explicit only
  fallback_models jsonb NOT NULL DEFAULT '[]',   -- legacy transition field; new writes keep empty
  version         int NOT NULL DEFAULT 1,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_rr_resolution ON routing_rules (status, priority DESC, id ASC);
-- Selected-scope bindings. A policy may target many keys; each key has at most
-- one selected policy, while any number of all-scope policies may also match.
CREATE TABLE IF NOT EXISTS routing_policy_bindings (
  id            bigint PRIMARY KEY,
  policy_id     bigint NOT NULL,
  api_key_id    bigint NOT NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_rpb_apikey UNIQUE (api_key_id)
);
CREATE INDEX IF NOT EXISTS idx_rpb_policy ON routing_policy_bindings (policy_id);
CREATE INDEX IF NOT EXISTS idx_rpb_apikey ON routing_policy_bindings (api_key_id);
-- =============================================================================
-- §2.6 Usage & Logs (partitioned + BRIN)
-- =============================================================================
-- All request details share one UTC-date-partitioned usage table.
-- Readers query the shared parent. Partition creation below is relative
-- to the current UTC date.
CREATE TABLE IF NOT EXISTS usage_records (
  request_id           uuid NOT NULL,
  lyra_execution_id    varchar(128),
  lyra_parent_request_id uuid,
  usage_report_schema_version smallint,
  resource_status      varchar(64),
  delivery_status      varchar(32),
  upstream_request_id  varchar(512),
  client_ip            inet,
  is_stream            boolean,
  request_path         varchar(256),
  route_trace          jsonb,
  quota_detail         jsonb,
  api_key_id           bigint NOT NULL,
  user_id              bigint,
  model                text NOT NULL,
  response_model       text,
  family               text NOT NULL,
  vendor               text NOT NULL,
  first_token_ms       int NOT NULL,
  duration_ms          int NOT NULL,
  input_tokens         int NOT NULL,
  output_tokens        int NOT NULL,
  cached_tokens        int NOT NULL DEFAULT 0,
  cache_write_tokens   integer NOT NULL DEFAULT 0 CHECK (cache_write_tokens >= 0),
  reasoning_tokens     int NOT NULL DEFAULT 0,
  cache_write_5m_tokens int NOT NULL DEFAULT 0,
  cache_write_1h_tokens int NOT NULL DEFAULT 0,
  cache_write_30m_tokens integer NOT NULL DEFAULT 0 CHECK (cache_write_30m_tokens >= 0),
  cache_write_12h_tokens integer NOT NULL DEFAULT 0 CHECK (cache_write_12h_tokens >= 0),
  original_cost_usd_cents bigint,
  cost_usd_cents       bigint NOT NULL,
  original_cost_usd    numeric(38,18),
  cost_usd             numeric(38,18) NOT NULL DEFAULT 0,
  billing_breakdown    jsonb,
  billing_failure_reason varchar(1000),
  billing_status       varchar(32) NOT NULL DEFAULT 'not_applicable',

  is_fallback          boolean NOT NULL DEFAULT false,
  settled              boolean NOT NULL DEFAULT false,
  ok                   boolean NOT NULL,
  error_code           text,
  ts                   timestamptz NOT NULL,
  provider_usage       jsonb,
  tool_facts           jsonb,
  tool_pricing_snapshot jsonb,
  tool_successful_calls bigint NOT NULL DEFAULT 0,
  tool_original_cost_usd numeric(38,18),
  tool_cost_usd        numeric(38,18) NOT NULL DEFAULT 0,
  tool_cost_usd_cents  bigint NOT NULL DEFAULT 0,
  tool_billing_breakdown jsonb,
  tool_billing_status  varchar(32) NOT NULL DEFAULT 'not_applicable',
  tool_billing_settled_at timestamptz,
  PRIMARY KEY (api_key_id, ts, request_id),
  CONSTRAINT ck_ur_original_cost_cents_nonnegative CHECK (original_cost_usd_cents IS NULL OR original_cost_usd_cents >= 0),
  CONSTRAINT ck_ur_cost_cents_nonnegative CHECK (cost_usd_cents >= 0),
  CONSTRAINT ck_ur_original_cost_nonnegative CHECK (original_cost_usd IS NULL OR original_cost_usd >= 0),
  CONSTRAINT ck_ur_cost_nonnegative CHECK (cost_usd >= 0),
  CONSTRAINT ck_ur_tool_successful_calls_nonnegative CHECK (tool_successful_calls >= 0),
  CONSTRAINT ck_ur_tool_original_cost_nonnegative CHECK (tool_original_cost_usd IS NULL OR tool_original_cost_usd >= 0),
  CONSTRAINT ck_ur_tool_cost_nonnegative CHECK (tool_cost_usd >= 0),
  CONSTRAINT ck_ur_tool_cost_cents_nonnegative CHECK (tool_cost_usd_cents >= 0),
  CONSTRAINT ck_ur_tool_billing_status CHECK (tool_billing_status IN ('waiting_bill','settled','not_applicable')),
  CONSTRAINT ck_ur_billing_status CHECK (billing_status IN ('waiting_bill','settled','failed','unavailable','not_applicable')),
  CONSTRAINT ck_ur_usage_report_schema CHECK (usage_report_schema_version IS NULL OR usage_report_schema_version IN (2,3)),
  CONSTRAINT ck_ur_delivery_status CHECK (delivery_status IS NULL OR delivery_status IN ('completed','cancelled_by_client','interrupted','unknown')),
  CONSTRAINT ck_ur_v2_status_contract CHECK (
    usage_report_schema_version NOT IN (2,3)
    OR (
      resource_status IS NOT NULL
      AND resource_status <> 'cancelled_by_client'
      AND delivery_status IS NOT NULL
    )
  ),
  CONSTRAINT ck_ur_v3_tool_billing_contract CHECK (
    usage_report_schema_version IS DISTINCT FROM 3
    OR (
      (tool_successful_calls = 0 AND tool_billing_status = 'not_applicable' AND tool_pricing_snapshot IS NULL)
      OR (tool_successful_calls > 0 AND tool_billing_status IN ('waiting_bill','settled') AND tool_pricing_snapshot IS NOT NULL)
    )
  )

) ;
CREATE INDEX IF NOT EXISTS idx_ur_ts_brin ON usage_records USING brin (ts) WITH (pages_per_range = 32);
CREATE INDEX IF NOT EXISTS idx_ur_model_ts ON usage_records (model, ts DESC);
CREATE INDEX IF NOT EXISTS idx_ur_key_ts ON usage_records (api_key_id, ts DESC);
CREATE INDEX IF NOT EXISTS idx_ur_user_ts ON usage_records (user_id, ts DESC);
CREATE INDEX IF NOT EXISTS idx_ur_ts ON usage_records (ts DESC);
CREATE INDEX IF NOT EXISTS idx_ur_key_request ON usage_records (api_key_id, request_id);
CREATE INDEX IF NOT EXISTS idx_ur_upstream_request ON usage_records (upstream_request_id);
CREATE INDEX IF NOT EXISTS idx_ur_lyra_execution ON usage_records (lyra_execution_id, api_key_id) WHERE lyra_execution_id IS NOT NULL;
-- Global settlement idempotency is deliberately outside the time-partitioned
-- usage parents: PostgreSQL partition uniqueness must otherwise include ts.
CREATE TABLE IF NOT EXISTS usage_settlement_keys (
  api_key_id bigint NOT NULL,
  request_id   uuid NOT NULL,
  usage_ts     timestamptz NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (api_key_id, request_id)
);
-- Usage rows may only be inserted by the versioned settlement writer after it
-- has claimed the API-key/request ledger key in the same transaction.
CREATE OR REPLACE FUNCTION enforce_usage_settlement_claim()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
  IF current_setting('app.billing_settlement_version', true) IS DISTINCT FROM '2' THEN
    RAISE EXCEPTION 'usage settlement writer version is not supported';
  END IF;
  IF NOT EXISTS (
    SELECT 1
    FROM usage_settlement_keys
    WHERE api_key_id = NEW.api_key_id
      AND request_id = NEW.request_id
      AND usage_ts = NEW.ts
  ) THEN
    RAISE EXCEPTION 'usage settlement ledger claim is required';
  END IF;
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_enforce_usage_settlement_claim ON usage_records;
CREATE TRIGGER trg_enforce_usage_settlement_claim
BEFORE INSERT ON usage_records
FOR EACH ROW
EXECUTE FUNCTION enforce_usage_settlement_claim();
-- usage_daily_agg: pre-aggregation (usage_daily_aggregator worker, UTC 0:15).
CREATE TABLE IF NOT EXISTS usage_guards (
  id bigint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
  monthly_budget_usd_cents      bigint,
  premium_model_guard_enabled   boolean NOT NULL DEFAULT false,
  premium_models                jsonb,
  billing_window                varchar(32) NOT NULL DEFAULT 'calendar_month',
  updated_at                    timestamptz NOT NULL DEFAULT now()
);
-- =============================================================================
-- §2.8 Catalog
-- =============================================================================
-- Last-known-good recovery snapshot for cold starts when the external Resource
-- Center is unavailable. Runtime catalog reads remain in memory.
CREATE TABLE IF NOT EXISTS model_catalog_snapshots (
  id         smallint PRIMARY KEY CHECK (id = 1),
  payload    jsonb NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
);
-- =============================================================================
-- §2.9 Privacy
-- =============================================================================
CREATE TABLE IF NOT EXISTS system_configs (
  config_key    varchar(128) PRIMARY KEY,
  value         jsonb NOT NULL,
  updated_by    bigint,
  updated_at    timestamptz NOT NULL DEFAULT now(),
  version       int NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS provider_upstreams (
  family        varchar(32) PRIMARY KEY,
  base_url      text NOT NULL,
  api_key       text NOT NULL, -- enc:v1 AES-256-GCM ciphertext; legacy plaintext is upgraded on next write
  updated_at    timestamptz NOT NULL DEFAULT now(),
  created_at    timestamptz NOT NULL DEFAULT now()
);
-- Workspace-owned upstream supply catalog. Monetary values are exact USD.
CREATE TABLE IF NOT EXISTS supply_providers (
    id bigint PRIMARY KEY,
    name varchar(120) NOT NULL,
    slug varchar(64) NOT NULL,
    vendor varchar(64) NOT NULL DEFAULT 'custom',
    protocols jsonb NOT NULL DEFAULT '[]'::jsonb,
    base_urls jsonb NOT NULL CHECK (
        jsonb_typeof(base_urls) = 'object'
        AND base_urls - ARRAY['openai', 'anthropic', 'gemini', 'typesafe']::text[] = '{}'::jsonb
        AND (NOT base_urls ? 'openai' OR jsonb_typeof(base_urls -> 'openai') = 'string')
        AND (NOT base_urls ? 'anthropic' OR jsonb_typeof(base_urls -> 'anthropic') = 'string')
        AND (NOT base_urls ? 'gemini' OR jsonb_typeof(base_urls -> 'gemini') = 'string')
        AND (NOT base_urls ? 'typesafe' OR jsonb_typeof(base_urls -> 'typesafe') = 'string')
        AND COALESCE(
            NULLIF(btrim(base_urls ->> 'openai'), ''),
            NULLIF(btrim(base_urls ->> 'anthropic'), ''),
            NULLIF(btrim(base_urls ->> 'gemini'), ''),
            NULLIF(btrim(base_urls ->> 'typesafe'), '')
        ) IS NOT NULL
    ),
    protocol varchar(32) NOT NULL CHECK (protocol IN ('openai','anthropic','gemini','typesafe')),
    base_url text NOT NULL,
    api_key_encrypted text NOT NULL,
    enabled boolean NOT NULL DEFAULT true,
    available_balance numeric(38,18) NOT NULL DEFAULT 0 CHECK (available_balance >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (name),
    UNIQUE (slug)
);
CREATE INDEX IF NOT EXISTS idx_supply_providers_enabled
    ON supply_providers (enabled, id);
CREATE TABLE IF NOT EXISTS supply_models (
    id bigint PRIMARY KEY,
    slug varchar(300) NOT NULL,
    display_name varchar(200) NOT NULL,
    modalities jsonb NOT NULL DEFAULT '["text"]'::jsonb CHECK (
        jsonb_typeof(modalities) = 'array'
        AND jsonb_array_length(modalities) > 0
        AND modalities <@ '["text", "image", "file", "audio", "video"]'::jsonb
    ),
    exposed_protocols jsonb CONSTRAINT supply_models_exposed_protocols_array CHECK (exposed_protocols IS NULL OR jsonb_typeof(exposed_protocols) = 'array'),
    context_window bigint NOT NULL DEFAULT 0 CHECK (context_window >= 0),
    employee_input_price numeric(38,18) NOT NULL CHECK (employee_input_price >= 0),
    employee_output_price numeric(38,18) NOT NULL CHECK (employee_output_price >= 0),
    employee_cached_input_price numeric(38,18) NOT NULL CHECK (employee_cached_input_price >= 0),
    employee_cache_write_price numeric(38,18) CHECK (employee_cache_write_price >= 0),
    employee_cache_write_flat_price numeric(38,18) CHECK (employee_cache_write_flat_price >= 0),
    employee_cache_write_5m_price numeric(38,18) CHECK (employee_cache_write_5m_price >= 0),
    employee_cache_write_1h_price numeric(38,18) CHECK (employee_cache_write_1h_price >= 0),
    employee_cache_write_30m_price numeric(38,18) CHECK (employee_cache_write_30m_price >= 0),
    employee_cache_write_12h_price numeric(38,18) CHECK (employee_cache_write_12h_price >= 0),
    manufacturer varchar(64) NOT NULL DEFAULT '',
    manufacturer_source varchar(16) NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (slug),
    CONSTRAINT ck_supply_models_manufacturer CHECK (
        manufacturer = btrim(manufacturer)
        AND manufacturer_source IN ('', 'prefix', 'rule', 'manual')
    )
);
CREATE TABLE IF NOT EXISTS supply_model_offers (
    id bigint PRIMARY KEY,
    model_id bigint NOT NULL,
    provider_id bigint NOT NULL,
    upstream_model varchar(200) NOT NULL,
    input_price numeric(38,18) NOT NULL CHECK (input_price >= 0),
    output_price numeric(38,18) NOT NULL CHECK (output_price >= 0),
    cached_input_price numeric(38,18) NOT NULL CHECK (cached_input_price >= 0),
    cache_write_price numeric(38,18) CHECK (cache_write_price >= 0),
    cache_write_flat_price numeric(38,18) CHECK (cache_write_flat_price >= 0),
    cache_write_5m_price numeric(38,18) CHECK (cache_write_5m_price >= 0),
    cache_write_1h_price numeric(38,18) CHECK (cache_write_1h_price >= 0),
    cache_write_30m_price numeric(38,18) CHECK (cache_write_30m_price >= 0),
    cache_write_12h_price numeric(38,18) CHECK (cache_write_12h_price >= 0),
    cache_write_pricing_contract text NOT NULL DEFAULT '' CHECK (cache_write_pricing_contract IN ('', 'flat_total_v1', 'ttl_split_v1')),
    protocols jsonb NOT NULL DEFAULT '[]'::jsonb,
    weight integer NOT NULL DEFAULT 100 CHECK (weight >= 0),
    max_input_tokens bigint NOT NULL CHECK (max_input_tokens > 0),
    max_output_tokens bigint NOT NULL CHECK (max_output_tokens > 0),
    max_billable_input_tokens bigint CONSTRAINT supply_model_offers_max_billable_input_tokens_check CHECK (max_billable_input_tokens IS NULL OR max_billable_input_tokens > 0),
    enabled boolean NOT NULL DEFAULT true,
    version bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (model_id, provider_id),
    FOREIGN KEY (model_id) REFERENCES supply_models(id),
    FOREIGN KEY (provider_id) REFERENCES supply_providers(id)
);
CREATE INDEX IF NOT EXISTS idx_supply_offers_selection
    ON supply_model_offers (model_id, enabled, weight DESC, id);
CREATE TABLE IF NOT EXISTS supply_affinities (
    api_key_id bigint NOT NULL REFERENCES api_keys(id),
    model_id bigint NOT NULL,
    offer_id bigint REFERENCES supply_model_offers(id),
    version bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (api_key_id, model_id),
    FOREIGN KEY (model_id) REFERENCES supply_models(id)
);
CREATE TABLE IF NOT EXISTS supply_offer_cooldowns (
    offer_id bigint NOT NULL REFERENCES supply_model_offers(id),
    retry_after timestamptz NOT NULL,
    last_status integer NOT NULL CHECK (last_status IN (429,503)),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (offer_id)
);
CREATE TABLE IF NOT EXISTS supply_reservations (
    id uuid PRIMARY KEY,
    api_key_id bigint NOT NULL REFERENCES api_keys(id),
    request_id uuid NOT NULL,
    root_reservation_id uuid,
    previous_reservation_id uuid,
    attempt integer NOT NULL DEFAULT 1 CHECK (attempt > 0),
    affinity_version bigint NOT NULL,
    model_slug varchar(300) NOT NULL,
    provider_id bigint NOT NULL REFERENCES supply_providers(id),
    offer_id bigint NOT NULL REFERENCES supply_model_offers(id),
    offer_version bigint NOT NULL,
    protocol varchar(32) NOT NULL,
    entry_protocol varchar(64),
    contract_version integer NOT NULL DEFAULT 1,
    candidate_protocols jsonb,
    request_contract jsonb,
    upstream_protocol varchar(64),
    target_base_url text,
    target_credential_digest varchar(64),
    upstream_model varchar(200) NOT NULL,
    input_price numeric(38,18) NOT NULL,
    output_price numeric(38,18) NOT NULL,
    cached_input_price numeric(38,18) NOT NULL,
    cache_write_price numeric(38,18) CHECK (cache_write_price >= 0),
    cache_write_flat_price numeric(38,18) CHECK (cache_write_flat_price >= 0),
    cache_write_5m_price numeric(38,18) CHECK (cache_write_5m_price >= 0),
    cache_write_1h_price numeric(38,18) CHECK (cache_write_1h_price >= 0),
    cache_write_30m_price numeric(38,18) CHECK (cache_write_30m_price >= 0),
    cache_write_12h_price numeric(38,18) CHECK (cache_write_12h_price >= 0),
    cache_write_pricing_contract text NOT NULL DEFAULT '' CHECK (cache_write_pricing_contract IN ('', 'flat_total_v1', 'ttl_split_v1')),
    max_input_tokens bigint NOT NULL,
    max_output_tokens bigint NOT NULL,
    employee_input_price numeric(38,18) NOT NULL,
    employee_output_price numeric(38,18) NOT NULL,
    employee_cached_input_price numeric(38,18) NOT NULL,
    employee_cache_write_price numeric(38,18) CHECK (employee_cache_write_price >= 0),
    employee_cache_write_flat_price numeric(38,18) CHECK (employee_cache_write_flat_price >= 0),
    employee_cache_write_5m_price numeric(38,18) CHECK (employee_cache_write_5m_price >= 0),
    employee_cache_write_1h_price numeric(38,18) CHECK (employee_cache_write_1h_price >= 0),
    employee_cache_write_30m_price numeric(38,18) CHECK (employee_cache_write_30m_price >= 0),
    employee_cache_write_12h_price numeric(38,18) CHECK (employee_cache_write_12h_price >= 0),
    employee_reserved_amount numeric(38,18) NOT NULL,
    employee_settled_amount numeric(38,18),
    reserved_amount numeric(38,18) NOT NULL CHECK (reserved_amount >= 0),
    settled_amount numeric(38,18),
    status varchar(24) NOT NULL CHECK (status IN ('reserved','settled','released','unknown')),
    dispatch_status varchar(24) NOT NULL DEFAULT 'prepared' CHECK (dispatch_status IN ('prepared','dispatched')),
    outcome varchar(24),
    created_at timestamptz NOT NULL DEFAULT now(),
    prepared_expires_at timestamptz NOT NULL,
    settled_at timestamptz,
    CONSTRAINT supply_reservations_v2_contract CHECK (
      (contract_version = 1 AND candidate_protocols IS NULL AND request_contract IS NULL AND upstream_protocol IS NULL AND target_base_url IS NULL AND target_credential_digest IS NULL)
      OR (contract_version = 2 AND entry_protocol IS NOT NULL AND candidate_protocols IS NOT NULL AND jsonb_typeof(candidate_protocols) = 'array' AND request_contract IS NOT NULL AND jsonb_typeof(request_contract) = 'object' AND upstream_protocol IS NOT NULL AND target_base_url IS NOT NULL AND target_credential_digest IS NOT NULL)
    ),
    CONSTRAINT supply_reservations_decision_output_check CHECK (
      contract_version <> 2 OR
      CASE WHEN request_contract->>'budget_mode' = 'decision_input'
           THEN max_output_tokens = 0 ELSE max_output_tokens > 0 END
    ),
    UNIQUE (api_key_id, request_id, attempt),
    UNIQUE (previous_reservation_id),
    FOREIGN KEY (root_reservation_id) REFERENCES supply_reservations(id),
    FOREIGN KEY (previous_reservation_id) REFERENCES supply_reservations(id)
);
CREATE INDEX IF NOT EXISTS idx_supply_reservations_pending
    ON supply_reservations (status, created_at)
    WHERE status IN ('reserved','unknown');
CREATE TABLE IF NOT EXISTS supply_usage_review_facts (
    reservation_id uuid NOT NULL REFERENCES supply_reservations(id),
    api_key_id bigint NOT NULL REFERENCES api_keys(id),
    request_id uuid NOT NULL,
    payload_hash char(64) NOT NULL,
    provider_usage jsonb NOT NULL,
    tool_facts jsonb,
    report_facts jsonb NOT NULL,
    reason varchar(100) NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz,
    PRIMARY KEY (reservation_id, payload_hash),
    CONSTRAINT supply_usage_review_usage_object CHECK (jsonb_typeof(provider_usage) = 'object' AND octet_length(provider_usage::text) <= 65536),
    CONSTRAINT supply_usage_review_tool_facts_object CHECK (tool_facts IS NULL OR (jsonb_typeof(tool_facts) = 'object' AND octet_length(tool_facts::text) <= 65536)),
    CONSTRAINT supply_usage_review_facts_object CHECK (jsonb_typeof(report_facts) = 'object' AND octet_length(report_facts::text) <= 16384),
    CONSTRAINT supply_usage_review_reason CHECK (reason IN ('usage_pricing_unsupported','supply_usage_family_mismatch','supply_upstream_request_id_untrusted'))
);
CREATE INDEX IF NOT EXISTS idx_supply_usage_review_pending ON supply_usage_review_facts (received_at, reservation_id) WHERE resolved_at IS NULL;
CREATE TABLE IF NOT EXISTS supply_ledger (
    id bigint PRIMARY KEY,
    provider_id bigint NOT NULL REFERENCES supply_providers(id),
    kind varchar(24) NOT NULL CHECK (kind IN ('credit','reserve','settle','release','unknown','adjustment')),
    amount numeric(38,18) NOT NULL,
    settled_cost numeric(38,18),
    balance_after numeric(38,18) NOT NULL CHECK (balance_after >= 0),
    idempotency_key varchar(200),
    reservation_id uuid REFERENCES supply_reservations(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (provider_id, idempotency_key),
    UNIQUE (reservation_id, kind)
);
CREATE INDEX IF NOT EXISTS idx_supply_ledger_provider
    ON supply_ledger (provider_id, created_at DESC, id DESC);
-- Notification channels — external bot webhook targets (WeCom / Feishu).
-- The dispatcher drains event_outbox rows with aggregate='notification.external',
-- looks up channels whose subscribed_kinds contains the event kind, and POSTs
-- the payload as a bot message. Managed via the internal admin API POST
-- /inner/api/v1/admin/notification-channels/*.
CREATE TABLE IF NOT EXISTS model_tool_bindings (
  model_slug text NOT NULL,
  tool_type text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (model_slug, tool_type),
  CONSTRAINT ck_model_tool_bindings_slug CHECK (btrim(model_slug) <> ''),
  CONSTRAINT ck_model_tool_bindings_tool CHECK (tool_type IN ('web_search'))
);
CREATE INDEX IF NOT EXISTS idx_model_tool_bindings_tool_type
  ON model_tool_bindings (tool_type, model_slug);
-- Fixed-period spend buckets retain their original anchor window at settlement.
CREATE TABLE IF NOT EXISTS spend_budget_buckets (
  scope_type       varchar(16) NOT NULL,
  scope_id         bigint NOT NULL,
  period_days      smallint NOT NULL,
  period_start     timestamptz NOT NULL,
  period_end       timestamptz NOT NULL,
  spent_amount     numeric(38,18) NOT NULL DEFAULT 0,
  reserved_amount  numeric(38,18) NOT NULL DEFAULT 0,
  updated_at       timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (scope_type, scope_id, period_days, period_start),
  CONSTRAINT ck_spend_budget_scope CHECK (scope_type IN ('user', 'apikey')),
  CONSTRAINT ck_spend_budget_period CHECK (period_days IN (1, 7, 30)),
  CONSTRAINT ck_spend_budget_window CHECK (period_end > period_start),
  CONSTRAINT ck_spend_budget_amounts CHECK (spent_amount >= 0 AND reserved_amount >= 0)
);
CREATE TABLE IF NOT EXISTS spend_budget_reservations (
  id               uuid PRIMARY KEY,
  request_id       uuid NOT NULL,
  api_key_id       bigint NOT NULL,
  user_id        bigint,
  reserved_amount  numeric(38,18) NOT NULL,
  actual_amount    numeric(38,18),
  status           varchar(16) NOT NULL DEFAULT 'reserved',
  created_at       timestamptz NOT NULL DEFAULT now(),
  settled_at       timestamptz,
  CONSTRAINT uk_spend_budget_request UNIQUE (api_key_id, request_id),
  CONSTRAINT ck_spend_budget_reservation_status CHECK (status IN ('reserved', 'settled', 'released', 'unknown')),
  CONSTRAINT ck_spend_budget_reservation_amounts CHECK (reserved_amount >= 0 AND (actual_amount IS NULL OR actual_amount >= 0))
);
CREATE TABLE IF NOT EXISTS spend_budget_allocations (
  reservation_id   uuid NOT NULL,
  scope_type       varchar(16) NOT NULL,
  scope_id         bigint NOT NULL,
  period_days      smallint NOT NULL,
  period_start     timestamptz NOT NULL,
  period_end       timestamptz NOT NULL,
  reserved_amount  numeric(38,18) NOT NULL,
  settled_amount   numeric(38,18) NOT NULL DEFAULT 0,
  PRIMARY KEY (reservation_id, scope_type, scope_id, period_days),
  CONSTRAINT fk_spend_budget_allocation_reservation FOREIGN KEY (reservation_id) REFERENCES spend_budget_reservations(id),
  CONSTRAINT ck_spend_budget_allocation_scope CHECK (scope_type IN ('user', 'apikey')),
  CONSTRAINT ck_spend_budget_allocation_period CHECK (period_days IN (1, 7, 30)),
  CONSTRAINT ck_spend_budget_allocation_amounts CHECK (reserved_amount >= 0 AND settled_amount >= 0)
);
CREATE INDEX IF NOT EXISTS idx_spend_budget_reservations_key
  ON spend_budget_reservations (api_key_id, created_at DESC);

-- Stable external identity and installation-owned project bindings.
CREATE TABLE IF NOT EXISTS platform_identities (
 installation_id varchar(128) NOT NULL,
 external_id varchar(255) NOT NULL,
 issuer text NOT NULL,
 subject varchar(255) NOT NULL,
 user_id bigint NOT NULL REFERENCES users(id),
 suspended_key_id bigint REFERENCES api_keys(id),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (installation_id, external_id),
 UNIQUE (issuer, subject),
 UNIQUE (user_id)
);
CREATE TABLE IF NOT EXISTS integration_projects (
 installation_id varchar(128) PRIMARY KEY,
 project_id bigint NOT NULL UNIQUE REFERENCES projects(id),
 created_at timestamptz NOT NULL DEFAULT now()
);
