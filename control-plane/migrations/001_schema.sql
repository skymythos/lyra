-- =============================================================================
-- Gateway Control Plane — canonical PostgreSQL schema
-- =============================================================================
-- Single source of truth. Any schema change MUST update this file.
--
-- Conventions (Spec §2):
--   * Money is bigint US cents; columns use the _usd_cents suffix.
--   * Timestamps are timestamptz (UTC storage, client-tz display).
--   * IDs are bigint (snowflake, generated app-side); the frontend encodes them
--     as <prefix>_<base36> (u_/ws_/key_/m_/exp_/notif_/cls_).
--   * Foreign keys are logical only — no FK constraints (cheap large-table DDL).
--   * JSON columns are jsonb (indexable/queryable).
--   * Enums: stable sets use CREATE TYPE ... AS ENUM.
-- =============================================================================

-- Required extensions ---------------------------------------------------------
CREATE EXTENSION IF NOT EXISTS pgcrypto;   -- gen_random_uuid()
CREATE EXTENSION IF NOT EXISTS pg_trgm;    -- trigram indexes for logs/list q

-- =============================================================================
-- §2.0 Common enum types
-- =============================================================================
DO $$ BEGIN
  CREATE TYPE user_status           AS ENUM ('active','closing','closed');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE oauth_provider        AS ENUM ('google','github');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE workspace_type        AS ENUM ('personal','enterprise');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE enterprise_app_status AS ENUM ('pending','approved','rejected','activated');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE member_role           AS ENUM ('owner','admin','manager','member');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE member_status         AS ENUM ('active','invited','suspended');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE billing_type          AS ENUM ('coding_plan','credit_balance');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE apikey_status         AS ENUM ('active','disabled','deleted');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE sub_status            AS ENUM ('active','trialing','past_due','canceled');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE payment_mode          AS ENUM ('subscription','payment');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE upgrade_mode          AS ENUM ('subscription','buyonce_upgrade');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE billing_record_type   AS ENUM ('topup','usage','invoice','subscription','refund');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE billing_status        AS ENUM ('posted','settled','generated','failed');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE topup_status          AS ENUM ('creating','pending','posted','failed','canceled','expired');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  ALTER TYPE topup_status ADD VALUE IF NOT EXISTS 'creating';
  ALTER TYPE topup_status ADD VALUE IF NOT EXISTS 'canceled';
END $$;
DO $$ BEGIN
  CREATE TYPE invoice_status        AS ENUM ('draft','open','paid','void','uncollectible');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE routing_status        AS ENUM ('active','paused');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE routing_mode          AS ENUM ('quality','cost','balanced');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE model_status          AS ENUM ('live','preview','beta','deprecated');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE billing_unit          AS ENUM ('per_1m_tokens','per_call','per_image','per_second');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE export_type           AS ENUM ('account_profile','call_logs','billing_records');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE export_status         AS ENUM ('generating','ready','expired','failed');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE closure_status        AS ENUM ('pending','canceled','processed');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN
  CREATE TYPE notification_kind     AS ENUM ('low_balance','subscription_expiring','subscription_expired',
                                             'payment_failed','export_ready','invite_accepted',
                                             'key_disabled','key_changed','member_role_changed',
                                             'system_announcement','monthly_budget_threshold',
                                             'workspace_capacity_threshold');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;
ALTER TYPE notification_kind ADD VALUE IF NOT EXISTS 'key_changed';
ALTER TYPE notification_kind ADD VALUE IF NOT EXISTS 'member_role_changed';
ALTER TYPE notification_kind ADD VALUE IF NOT EXISTS 'monthly_budget_threshold';
ALTER TYPE notification_kind ADD VALUE IF NOT EXISTS 'workspace_capacity_threshold';
DO $$ BEGIN
  CREATE TYPE notification_severity AS ENUM ('info','success','warn','danger');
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
  locale                user_locale NOT NULL DEFAULT 'zh-CN',
  locale_confirmed_at   timestamptz,
  timezone              varchar(64) NOT NULL DEFAULT 'Asia/Shanghai',
  last_login_at         timestamptz,
  password_changed_at   timestamptz,
  default_workspace_id  bigint,
  account_contact       varchar(320),
  billing_contact       varchar(320),
  is_profile_complete   boolean NOT NULL DEFAULT true,
  created_at            timestamptz NOT NULL DEFAULT now(),
  updated_at            timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_users_email_normalized UNIQUE (email_normalized)
);
CREATE INDEX IF NOT EXISTS idx_users_status ON users (status);

CREATE TABLE IF NOT EXISTS oauth_accounts (
  id             bigint PRIMARY KEY,
  user_id        bigint NOT NULL,
  provider       oauth_provider NOT NULL,
  provider_uid   varchar(128) NOT NULL,
  provider_email          varchar(320),
  provider_email_verified boolean NOT NULL DEFAULT false,
  bound_at                timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_oauth_provider_uid UNIQUE (provider, provider_uid)
);
ALTER TABLE oauth_accounts ADD COLUMN IF NOT EXISTS provider_email_verified boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS idx_oauth_user ON oauth_accounts (user_id);
DO $$ BEGIN
  IF EXISTS (
    SELECT 1 FROM oauth_accounts GROUP BY user_id, provider HAVING count(*) > 1
  ) THEN
    RAISE EXCEPTION 'duplicate oauth bindings exist for the same user and provider; reconcile them before migration';
  END IF;
END $$;
CREATE UNIQUE INDEX IF NOT EXISTS uk_oauth_user_provider ON oauth_accounts (user_id, provider);

CREATE TABLE IF NOT EXISTS oauth_states (
  state         varchar(64) PRIMARY KEY,
  intent        varchar(16) NOT NULL DEFAULT 'login',
  provider      oauth_provider NOT NULL,
  redirect      varchar(256) NOT NULL,
  locale        varchar(16) NOT NULL DEFAULT '',
  user_id       bigint,
  session_id    bigint,
  code_verifier varchar(128),
  expires_at    timestamptz NOT NULL
);
ALTER TABLE oauth_states ADD COLUMN IF NOT EXISTS intent varchar(16) NOT NULL DEFAULT 'login';
ALTER TABLE oauth_states ADD COLUMN IF NOT EXISTS user_id bigint;
ALTER TABLE oauth_states ADD COLUMN IF NOT EXISTS session_id bigint;
ALTER TABLE oauth_states ADD COLUMN IF NOT EXISTS locale varchar(16) NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_oauth_states_expires ON oauth_states (expires_at);

CREATE TABLE IF NOT EXISTS password_reset_tokens (
  token_hash    varchar(64) PRIMARY KEY,
  user_id       bigint NOT NULL,
  expires_at    timestamptz NOT NULL,
  used_at       timestamptz
);
CREATE INDEX IF NOT EXISTS idx_prt_user ON password_reset_tokens (user_id);
CREATE INDEX IF NOT EXISTS idx_prt_expires ON password_reset_tokens (expires_at);

CREATE TABLE IF NOT EXISTS sessions (
  id                    bigint PRIMARY KEY,
  user_id               bigint NOT NULL,
  refresh_token_hash    varchar(64) NOT NULL,
  parent_token_hash     varchar(64),
  device_info           varchar(512),
  device_key_hash       varchar(64),
  mfa_authenticated     boolean NOT NULL DEFAULT false,
  expires_at            timestamptz NOT NULL,
  revoked_at            timestamptz,
  reused_at             timestamptz,
  created_at            timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_sessions_refresh_hash UNIQUE (refresh_token_hash)
);
CREATE INDEX IF NOT EXISTS idx_sessions_user_expires ON sessions (user_id, expires_at);
CREATE INDEX IF NOT EXISTS idx_sessions_device_key ON sessions (user_id, device_key_hash);
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS mfa_authenticated boolean NOT NULL DEFAULT false;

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

CREATE TABLE IF NOT EXISTS user_mfa_factors (
  id                  bigint PRIMARY KEY,
  user_id             bigint NOT NULL,
  factor_type         varchar(16) NOT NULL DEFAULT 'totp',
  status              varchar(16) NOT NULL DEFAULT 'pending',
  secret_ciphertext   text NOT NULL,
  enrollment_session_id bigint,
  last_accepted_step  bigint,
  expires_at          timestamptz,
  verified_at         timestamptz,
  disabled_at         timestamptz,
  created_at          timestamptz NOT NULL DEFAULT now(),
  updated_at          timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT ck_user_mfa_factor_type CHECK (factor_type = 'totp'),
  CONSTRAINT ck_user_mfa_factor_status CHECK (status IN ('pending','active','disabled'))
);
CREATE UNIQUE INDEX IF NOT EXISTS uk_user_mfa_factor_current
  ON user_mfa_factors (user_id, factor_type) WHERE status IN ('pending','active');
CREATE INDEX IF NOT EXISTS idx_user_mfa_factor_user ON user_mfa_factors (user_id);

CREATE OR REPLACE FUNCTION enforce_mfa_session_assurance()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NOT NEW.mfa_authenticated AND EXISTS (
    SELECT 1 FROM user_mfa_factors
    WHERE user_id = NEW.user_id AND factor_type = 'totp' AND status = 'active'
  ) THEN
    RAISE EXCEPTION 'active MFA factor requires an MFA-authenticated session'
      USING ERRCODE = '23514';
  END IF;
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_sessions_mfa_assurance ON sessions;
CREATE TRIGGER trg_sessions_mfa_assurance
BEFORE INSERT ON sessions
FOR EACH ROW EXECUTE FUNCTION enforce_mfa_session_assurance();

CREATE TABLE IF NOT EXISTS user_mfa_recovery_codes (
  id          bigint PRIMARY KEY,
  factor_id   bigint NOT NULL,
  user_id     bigint NOT NULL,
  code_hash   varchar(64) NOT NULL,
  used_at     timestamptz,
  created_at  timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_user_mfa_recovery_hash UNIQUE (factor_id, code_hash)
);
CREATE INDEX IF NOT EXISTS idx_user_mfa_recovery_available
  ON user_mfa_recovery_codes (user_id, used_at);

CREATE TABLE IF NOT EXISTS mfa_login_challenges (
  token_hash       varchar(64) PRIMARY KEY,
  user_id          bigint NOT NULL,
  purpose          varchar(32) NOT NULL DEFAULT 'login',
  remember         boolean NOT NULL DEFAULT false,
  device_info      varchar(512),
  device_key_hash  varchar(64),
  client_ip        inet,
  attempts         smallint NOT NULL DEFAULT 0,
  expires_at       timestamptz NOT NULL,
  consumed_at      timestamptz,
  created_at       timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT ck_mfa_challenge_purpose CHECK (purpose = 'login'),
  CONSTRAINT ck_mfa_challenge_attempts CHECK (attempts >= 0 AND attempts <= 5)
);
CREATE INDEX IF NOT EXISTS idx_mfa_challenge_user_expires
  ON mfa_login_challenges (user_id, expires_at);

CREATE TABLE IF NOT EXISTS account_closure_requests (
  id                bigint PRIMARY KEY,
  user_id           bigint NOT NULL,
  status            closure_status NOT NULL DEFAULT 'pending',
  reason            varchar(1024),
  requested_at      timestamptz NOT NULL DEFAULT now(),
  cancelable_until  timestamptz NOT NULL,
  processed_at      timestamptz
);
CREATE INDEX IF NOT EXISTS idx_acr_user_status ON account_closure_requests (user_id, status);
CREATE INDEX IF NOT EXISTS idx_acr_cancelable ON account_closure_requests (cancelable_until, status);

-- =============================================================================
-- §2.2 Workspace
-- =============================================================================
CREATE TABLE IF NOT EXISTS workspaces (
  id                      bigint PRIMARY KEY,
  type                    workspace_type NOT NULL,
  label                   varchar(128) NOT NULL,
  owner_user_id           bigint NOT NULL,
  timezone                varchar(64) NOT NULL DEFAULT 'Asia/Shanghai',
  api_key_default_limits   jsonb,
  settings                jsonb,
  created_at              timestamptz NOT NULL DEFAULT now(),
  updated_at              timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_ws_owner ON workspaces (owner_user_id);
CREATE INDEX IF NOT EXISTS idx_ws_type ON workspaces (type);

CREATE OR REPLACE FUNCTION protect_enterprise_workspace_creator() RETURNS trigger AS $$
BEGIN
  IF (OLD.type = 'enterprise' OR NEW.type = 'enterprise') AND
     (NEW.owner_user_id IS DISTINCT FROM OLD.owner_user_id OR NEW.type IS DISTINCT FROM OLD.type) THEN
    RAISE EXCEPTION 'enterprise workspace creator is immutable';
  END IF;
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_protect_enterprise_workspace_creator ON workspaces;
CREATE TRIGGER trg_protect_enterprise_workspace_creator
BEFORE UPDATE OF owner_user_id, type ON workspaces
FOR EACH ROW EXECUTE FUNCTION protect_enterprise_workspace_creator();

-- Every workspace (incl. personal) always has at least one owner member row,
-- seeded at registration. api_keys.member_id and physical Usage row member_id always
-- point at a row here (NOT NULL).
CREATE TABLE IF NOT EXISTS workspace_members (
  id                bigint PRIMARY KEY,
  workspace_id      bigint NOT NULL,
  user_id           bigint,
  email             varchar(320) NOT NULL,
  name              varchar(128),
  role              member_role NOT NULL,
  status            member_status NOT NULL,
  invited_by        bigint,
  joined_at         timestamptz,
  last_active_at    timestamptz,
  removed_at        timestamptz,
  day_limit_usd_cents bigint DEFAULT 0,
  d7_limit_usd_cents  bigint DEFAULT 0,
  d30_limit_usd_cents bigint DEFAULT 0,
  limits_anchor       timestamptz NOT NULL DEFAULT now(),
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_wm_ws_email UNIQUE (workspace_id, email)
);
CREATE INDEX IF NOT EXISTS idx_wm_user_ws ON workspace_members (user_id, workspace_id);
CREATE INDEX IF NOT EXISTS idx_wm_ws_status ON workspace_members (workspace_id, status);

CREATE OR REPLACE FUNCTION protect_enterprise_creator_member() RETURNS trigger AS $$
DECLARE
  old_ws_owner bigint;
  old_ws_kind workspace_type;
  new_ws_owner bigint;
  new_ws_kind workspace_type;
BEGIN
  IF TG_OP <> 'INSERT' THEN
    SELECT owner_user_id, type INTO old_ws_owner, old_ws_kind
    FROM workspaces WHERE id = OLD.workspace_id;
  END IF;
  IF TG_OP <> 'DELETE' THEN
    SELECT owner_user_id, type INTO new_ws_owner, new_ws_kind
    FROM workspaces WHERE id = NEW.workspace_id;
  END IF;
  IF TG_OP = 'DELETE' AND old_ws_kind = 'enterprise' AND OLD.user_id = old_ws_owner THEN
    RAISE EXCEPTION 'enterprise creator membership is immutable';
  END IF;
  IF TG_OP = 'UPDATE' AND old_ws_kind = 'enterprise' AND OLD.user_id = old_ws_owner AND
     (NEW.workspace_id IS DISTINCT FROM OLD.workspace_id OR
      NEW.user_id IS DISTINCT FROM OLD.user_id OR
      NEW.email IS DISTINCT FROM OLD.email OR
      NEW.role IS DISTINCT FROM OLD.role OR
      NEW.status IS DISTINCT FROM OLD.status OR
      NEW.removed_at IS DISTINCT FROM OLD.removed_at) THEN
    RAISE EXCEPTION 'enterprise creator membership is immutable';
  END IF;
  IF TG_OP <> 'DELETE' AND new_ws_kind = 'enterprise' THEN
    IF NEW.role = 'owner' THEN
      RAISE EXCEPTION 'enterprise workspace does not allow owner role';
    END IF;
    IF NEW.user_id = new_ws_owner AND
       (NEW.role <> 'admin' OR NEW.status <> 'active' OR NEW.removed_at IS NOT NULL) THEN
      RAISE EXCEPTION 'enterprise creator must remain active admin';
    END IF;
  END IF;
  IF TG_OP = 'DELETE' THEN RETURN OLD; ELSE RETURN NEW; END IF;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_protect_enterprise_creator_member ON workspace_members;
CREATE TRIGGER trg_protect_enterprise_creator_member
BEFORE INSERT OR UPDATE OR DELETE ON workspace_members
FOR EACH ROW EXECUTE FUNCTION protect_enterprise_creator_member();

CREATE TABLE IF NOT EXISTS workspace_invites (
  id                bigint PRIMARY KEY,
  workspace_id      bigint NOT NULL,
  member_id         bigint NOT NULL,
  email             varchar(320) NOT NULL,
  token_hash        varchar(64) NOT NULL,
  invited_by        bigint NOT NULL,
  expires_at        timestamptz NOT NULL,
  accepted_at       timestamptz,
  rejected_at       timestamptz,
  revoked_at        timestamptz,
  resent_count      int NOT NULL DEFAULT 0,
  last_resent_at    timestamptz,
  created_at        timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_wi_token UNIQUE (token_hash)
);
CREATE INDEX IF NOT EXISTS idx_wi_expires ON workspace_invites (expires_at, accepted_at);
CREATE INDEX IF NOT EXISTS idx_wi_email_created ON workspace_invites (email, created_at DESC);

-- Workspace-scoped user operation audit log. Collection can be disabled per
-- workspace and retained for at most 30 days.
CREATE TABLE IF NOT EXISTS workspace_audit_policies (
  workspace_id          bigint PRIMARY KEY,
  enabled               boolean NOT NULL DEFAULT true,
  retention_days        smallint NOT NULL DEFAULT 7 CHECK (retention_days BETWEEN 1 AND 30),
  version               int NOT NULL DEFAULT 1,
  updated_by_member_id  bigint NOT NULL,
  updated_at            timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS audit_events (
  id               bigint PRIMARY KEY,
  workspace_id     bigint NOT NULL,
  actor_user_id    bigint NOT NULL,
  actor_member_id  bigint NOT NULL,
  actor_role       member_role NOT NULL,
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
CREATE INDEX IF NOT EXISTS idx_audit_ws_time ON audit_events (workspace_id, occurred_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_audit_ws_actor_time ON audit_events (workspace_id, actor_member_id, occurred_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_audit_ws_action_time ON audit_events (workspace_id, action, occurred_at DESC, id DESC);

-- =============================================================================
-- Enterprise account applications (apply → approve → invite-code activation)
-- =============================================================================
CREATE TABLE IF NOT EXISTS enterprise_applications (
  id                     bigint PRIMARY KEY,
  email                  varchar(320) NOT NULL,
  company_name           varchar(200) NOT NULL,
  contact_name           varchar(128),
  contact_phone          varchar(64),
  note                   text,
  status                 enterprise_app_status NOT NULL DEFAULT 'pending',
  invite_code_hash       varchar(64),
  invite_code_expires_at timestamptz,
  activated_at           timestamptz,
  reviewer               varchar(128),
  review_note            text,
  reviewed_at            timestamptz,
  created_at             timestamptz NOT NULL DEFAULT now(),
  updated_at             timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE enterprise_applications DROP CONSTRAINT IF EXISTS uk_ent_app_email;
CREATE INDEX IF NOT EXISTS idx_ent_app_status ON enterprise_applications (status);
CREATE INDEX IF NOT EXISTS idx_ent_app_code ON enterprise_applications (invite_code_hash);
CREATE UNIQUE INDEX IF NOT EXISTS uk_ent_app_invite_code_hash
  ON enterprise_applications (invite_code_hash) WHERE invite_code_hash IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_ent_app_email ON enterprise_applications (email);
CREATE UNIQUE INDEX IF NOT EXISTS uk_ent_app_open_email_company
  ON enterprise_applications (LOWER(email), LOWER(company_name))
  WHERE status IN ('pending', 'approved');

CREATE TABLE IF NOT EXISTS enterprise_approval_notification_issuances (
  operation_id      varchar(36) PRIMARY KEY,
  application_id   bigint NOT NULL REFERENCES enterprise_applications(id) ON DELETE CASCADE,
  outbox_id         bigint NOT NULL UNIQUE,
  invite_expires_at timestamptz NOT NULL,
  requested_by      varchar(320) NOT NULL DEFAULT '',
  created_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_ent_approval_issuance_app_time
  ON enterprise_approval_notification_issuances (application_id, created_at DESC);

-- =============================================================================
-- §2.3 API Keys
-- =============================================================================
CREATE TABLE IF NOT EXISTS api_keys (
  id                     bigint PRIMARY KEY,
  workspace_id           bigint NOT NULL,
  member_id              bigint,
  owner_user_id          bigint,
  owner_kind             varchar(16) NOT NULL DEFAULT 'member',
  name                   varchar(128) NOT NULL,
  use                    varchar(256),
  billing_type           billing_type NOT NULL,
  secret_hash            varchar(64) NOT NULL,
  secret_prefix          varchar(32) NOT NULL,
  secret_encrypted       text,
  day_limit_usd_cents    bigint,
  d7_limit_usd_cents     bigint,
  d30_limit_usd_cents    bigint,
  limits_anchor          timestamptz,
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
ALTER TABLE api_keys ALTER COLUMN member_id DROP NOT NULL;
ALTER TABLE api_keys ALTER COLUMN owner_user_id DROP NOT NULL;
ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS owner_kind varchar(16) NOT NULL DEFAULT 'member';
ALTER TABLE api_keys ADD COLUMN IF NOT EXISTS limits_anchor timestamptz;
UPDATE api_keys SET limits_anchor = created_at WHERE limits_anchor IS NULL;
ALTER TABLE api_keys ALTER COLUMN limits_anchor SET DEFAULT now();
ALTER TABLE api_keys ALTER COLUMN limits_anchor SET NOT NULL;
ALTER TABLE workspace_members ADD COLUMN IF NOT EXISTS day_limit_usd_cents bigint DEFAULT 0;
ALTER TABLE workspace_members ADD COLUMN IF NOT EXISTS d7_limit_usd_cents bigint DEFAULT 0;
ALTER TABLE workspace_members ADD COLUMN IF NOT EXISTS d30_limit_usd_cents bigint DEFAULT 0;
ALTER TABLE workspace_members ALTER COLUMN day_limit_usd_cents DROP NOT NULL;
ALTER TABLE workspace_members ALTER COLUMN d7_limit_usd_cents DROP NOT NULL;
ALTER TABLE workspace_members ALTER COLUMN d30_limit_usd_cents DROP NOT NULL;
ALTER TABLE workspace_members ADD COLUMN IF NOT EXISTS limits_anchor timestamptz NOT NULL DEFAULT now();
-- Each member has one non-deleted key, independent of its name or status.
CREATE UNIQUE INDEX IF NOT EXISTS uk_apikey_ws_member_active
  ON api_keys (workspace_id, member_id) WHERE member_id IS NOT NULL AND status <> 'deleted';
CREATE INDEX IF NOT EXISTS idx_apikey_ws_status ON api_keys (workspace_id, status);
CREATE INDEX IF NOT EXISTS idx_apikey_member ON api_keys (member_id);
-- Keep repeated application of the canonical schema able to upgrade databases
-- created before per-key rate limits were introduced.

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
-- §2.4 Billing
-- =============================================================================
CREATE TABLE IF NOT EXISTS wallets (
  workspace_id            bigint PRIMARY KEY,
  balance_usd_cents       bigint NOT NULL DEFAULT 0,
  month_spend_usd_cents   bigint NOT NULL DEFAULT 0,
  balance_usd             numeric(38,18) NOT NULL DEFAULT 0,
  refundable_balance_usd  numeric(38,18) NOT NULL DEFAULT 0,
  month_spend_usd         numeric(38,18) NOT NULL DEFAULT 0,
  credit_limit_usd        numeric(38,18) NOT NULL DEFAULT 0,
  balance_alert_usd_cents bigint NOT NULL DEFAULT 0,
  balance_alert_notification_interval_hours smallint,
  balance_alert_notification_max_count smallint,
  billing_email           varchar(320),
  tax_id                  varchar(128),
  currency                char(3) NOT NULL DEFAULT 'USD',
  version                 int NOT NULL DEFAULT 0,
  created_at              timestamptz NOT NULL DEFAULT now(),
  updated_at              timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT ck_wallet_credit_limit_nonnegative CHECK (credit_limit_usd >= 0),
  CONSTRAINT ck_wallet_refundable_balance_nonnegative CHECK (refundable_balance_usd >= 0),
  CONSTRAINT ck_wallet_refundable_balance_lte_balance CHECK (refundable_balance_usd <= GREATEST(balance_usd, 0)),
  CONSTRAINT ck_wallets_month_spend_cents_nonnegative CHECK (month_spend_usd_cents >= 0),
  CONSTRAINT ck_wallets_month_spend_nonnegative CHECK (month_spend_usd >= 0),
  CONSTRAINT chk_wallets_balance_alert_notification_interval
    CHECK (balance_alert_notification_interval_hours IS NULL OR balance_alert_notification_interval_hours BETWEEN 1 AND 168),
  CONSTRAINT chk_wallets_balance_alert_notification_max_count
    CHECK (balance_alert_notification_max_count IS NULL OR balance_alert_notification_max_count BETWEEN 1 AND 30)
);
ALTER TABLE wallets
  ADD COLUMN IF NOT EXISTS balance_alert_notification_interval_hours smallint,
  ADD COLUMN IF NOT EXISTS balance_alert_notification_max_count smallint;
ALTER TABLE wallets
  DROP CONSTRAINT IF EXISTS chk_wallets_balance_alert_notification_interval;
ALTER TABLE wallets
  ADD CONSTRAINT chk_wallets_balance_alert_notification_interval
  CHECK (balance_alert_notification_interval_hours IS NULL OR balance_alert_notification_interval_hours BETWEEN 1 AND 168);
ALTER TABLE wallets
  DROP CONSTRAINT IF EXISTS chk_wallets_balance_alert_notification_max_count;
ALTER TABLE wallets
  ADD CONSTRAINT chk_wallets_balance_alert_notification_max_count
  CHECK (balance_alert_notification_max_count IS NULL OR balance_alert_notification_max_count BETWEEN 1 AND 30);

CREATE TABLE IF NOT EXISTS subscriptions (
  workspace_id             bigint PRIMARY KEY,
  tier                     varchar(32) NOT NULL,
  status                   sub_status NOT NULL,
  payment_mode             payment_mode NOT NULL,
  upgrade_mode             upgrade_mode NOT NULL,
  monthly_credit_limit     bigint NOT NULL DEFAULT 0,
  credits_used             bigint NOT NULL DEFAULT 0,
  credits_used_exact       numeric(38,18) NOT NULL DEFAULT 0,
  current_period_start     timestamptz NOT NULL,
  current_period_end       timestamptz NOT NULL,
  cancel_at_period_end     boolean NOT NULL DEFAULT false,
  stripe_subscription_id   varchar(64),
  fallback_model           varchar(64),
  created_at               timestamptz NOT NULL DEFAULT now(),
  updated_at               timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT ck_subscriptions_credit_limit_nonnegative CHECK (monthly_credit_limit >= 0),
  CONSTRAINT ck_subscriptions_credits_used_nonnegative CHECK (credits_used >= 0),
  CONSTRAINT ck_subscriptions_credits_used_exact_nonnegative CHECK (credits_used_exact >= 0)
);
CREATE INDEX IF NOT EXISTS idx_sub_stripe ON subscriptions (stripe_subscription_id);

CREATE OR REPLACE FUNCTION sync_legacy_subscription_credits_exact()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
  IF TG_OP = 'INSERT' THEN
    IF NEW.credits_used_exact = 0 AND NEW.credits_used <> 0 THEN
      NEW.credits_used_exact := NEW.credits_used;
    END IF;
  ELSIF NEW.credits_used IS DISTINCT FROM OLD.credits_used
    AND NEW.credits_used_exact IS NOT DISTINCT FROM OLD.credits_used_exact THEN
    IF NEW.credits_used = 0 AND OLD.credits_used <> 0 THEN
      -- Legacy subscription renewal resets the period counter. Applying the
      -- integer delta to a fractional exact value can make it negative.
      NEW.credits_used_exact := 0;
    ELSIF NEW.credits_used > OLD.credits_used THEN
      NEW.credits_used_exact :=
        OLD.credits_used_exact + (NEW.credits_used - OLD.credits_used);
    ELSE
      RAISE EXCEPTION
        'legacy credits_used decrease must reset to zero or update credits_used_exact explicitly';
    END IF;
  END IF;
  RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS trg_sync_legacy_subscription_credits_exact ON subscriptions;
CREATE TRIGGER trg_sync_legacy_subscription_credits_exact
BEFORE INSERT OR UPDATE OF credits_used, credits_used_exact
ON subscriptions
FOR EACH ROW
EXECUTE FUNCTION sync_legacy_subscription_credits_exact();

CREATE TABLE IF NOT EXISTS payment_methods (
  workspace_id         bigint PRIMARY KEY,
  stripe_customer_id   varchar(64) NOT NULL,
  default_card_brand   varchar(32),
  default_card_last4   varchar(4),
  exp_month            smallint,
  exp_year             smallint,
  stripe_customer_name_label   varchar(128),
  stripe_customer_name_version smallint,
  created_at           timestamptz NOT NULL DEFAULT now(),
  updated_at           timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_pm_stripe_customer UNIQUE (stripe_customer_id)
);

CREATE TABLE IF NOT EXISTS billing_records (
  id                 bigint PRIMARY KEY,
  workspace_id       bigint NOT NULL,
  time               timestamptz NOT NULL,
  type               billing_record_type NOT NULL,
  amount_usd_cents   bigint NOT NULL,
  invoice_id         varchar(64),
  status             billing_status NOT NULL,
  note               varchar(512),
  source             varchar(32) NOT NULL,
  source_ref         varchar(128),
  created_at         timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_br_ws_time ON billing_records (workspace_id, time DESC);
CREATE INDEX IF NOT EXISTS idx_br_type_time ON billing_records (type, time DESC);
CREATE INDEX IF NOT EXISTS idx_br_source_ref ON billing_records (source_ref);
CREATE UNIQUE INDEX IF NOT EXISTS uk_br_stripe_refund
  ON billing_records (source, source_ref)
  WHERE type = 'refund' AND source_ref IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_br_workspace_invoice ON billing_records (workspace_id, invoice_id) WHERE invoice_id IS NOT NULL;

-- One T+1 statement row per Workspace-local billing day. Exact Usage facts
-- remain in the physical Usage parents; this table is the durable billing-list
-- projection plus the exact wallet balance at the local day boundary.
CREATE TABLE IF NOT EXISTS workspace_daily_settlements (
  id                    bigint PRIMARY KEY,
  workspace_id          bigint NOT NULL,
  billing_day           date NOT NULL,
  timezone              varchar(64) NOT NULL,
  period_start          timestamptz NOT NULL,
  period_end            timestamptz NOT NULL,
  usage_spend_usd       numeric(38,18) NOT NULL,
  usage_spend_usd_cents bigint NOT NULL,
  balance_after_usd     numeric(38,18) NOT NULL,
  settled_at            timestamptz NOT NULL,
  created_at            timestamptz NOT NULL DEFAULT now(),
  updated_at            timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_workspace_daily_settlement UNIQUE (workspace_id, billing_day),
  CONSTRAINT ck_workspace_daily_settlement_period CHECK (period_start < period_end),
  CONSTRAINT ck_workspace_daily_settlement_spend CHECK (usage_spend_usd > 0),
  CONSTRAINT ck_workspace_daily_settlement_spend_cents CHECK (usage_spend_usd_cents > 0)
);
CREATE INDEX IF NOT EXISTS idx_workspace_daily_settlement_time
  ON workspace_daily_settlements (workspace_id, period_end DESC);

-- The projection is intentionally forward-only. The first v2 writer fixes the
-- global coverage boundary, so pre-feature days are never reconstructed from
-- incomplete wallet history.
CREATE TABLE IF NOT EXISTS workspace_daily_settlement_projection_state (
  id                 smallint PRIMARY KEY,
  history_started_at timestamptz NOT NULL,
  created_at         timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT ck_workspace_daily_settlement_projection_singleton CHECK (id = 1)
);

-- Append-only non-Usage wallet movements used to reverse activity after a
-- billing-day boundary. Usage debits stay in the physical Usage parents.
CREATE TABLE IF NOT EXISTS wallet_balance_events (
  id                bigint PRIMARY KEY,
  workspace_id      bigint NOT NULL,
  kind              varchar(32) NOT NULL,
  delta_usd         numeric(38,18) NOT NULL,
  balance_after_usd numeric(38,18) NOT NULL,
  source_ref        varchar(128),
  occurred_at       timestamptz NOT NULL,
  created_at        timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT ck_wallet_balance_event_delta_nonzero CHECK (delta_usd <> 0),
  CONSTRAINT ck_wallet_balance_event_kind CHECK (
    kind IN ('balance_adjustment', 'topup', 'refund_reserve', 'refund_release', 'refund')
  )
);
CREATE INDEX IF NOT EXISTS idx_wallet_balance_event_workspace_time
  ON wallet_balance_events (workspace_id, occurred_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS topup_sessions (
  id                   bigint PRIMARY KEY,
  workspace_id         bigint NOT NULL,
  stripe_session_id    varchar(128),
  amount_usd_cents     bigint NOT NULL,
  refunded_usd_cents   bigint NOT NULL DEFAULT 0,
  billing_email        varchar(320) NOT NULL,
  tax_id               varchar(128),
  po_number            varchar(128),
  status               topup_status NOT NULL,
  invoice_id           varchar(64),
  posted_at            timestamptz,
  expires_at           timestamptz,
  canceled_at          timestamptz,
  created_at           timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_ts_stripe_session UNIQUE (stripe_session_id),
  CONSTRAINT ck_ts_refunded_amount CHECK (
    refunded_usd_cents >= 0 AND refunded_usd_cents <= amount_usd_cents
  )
);
CREATE INDEX IF NOT EXISTS idx_ts_ws_status ON topup_sessions (workspace_id, status);
CREATE INDEX IF NOT EXISTS idx_ts_workspace_invoice ON topup_sessions (workspace_id, invoice_id) WHERE invoice_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS topup_refund_requests (
  request_id                 varchar(64) PRIMARY KEY,
  workspace_id               bigint NOT NULL,
  topup_session_id           bigint NOT NULL,
  amount_usd_cents           bigint NOT NULL CHECK (amount_usd_cents > 0),
  stripe_refund_id           varchar(128),
  status                     varchar(24) NOT NULL CHECK (status IN ('reserved','pending','succeeded','failed','canceled')),
  wallet_balance_before_usd  numeric(38,18) NOT NULL,
  wallet_balance_after_usd   numeric(38,18) NOT NULL,
  reason                     varchar(500) NOT NULL,
  failure_code               varchar(64),
  created_at                 timestamptz NOT NULL DEFAULT now(),
  updated_at                 timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_topup_refund_stripe_id UNIQUE (stripe_refund_id)
);
CREATE INDEX IF NOT EXISTS idx_topup_refund_active
  ON topup_refund_requests (topup_session_id, status);
CREATE UNIQUE INDEX IF NOT EXISTS uk_topup_refund_one_active
  ON topup_refund_requests (topup_session_id)
  WHERE status IN ('reserved','pending');
ALTER TABLE topup_sessions ALTER COLUMN stripe_session_id DROP NOT NULL;
ALTER TABLE topup_sessions ADD COLUMN IF NOT EXISTS expires_at timestamptz;
ALTER TABLE topup_sessions ADD COLUMN IF NOT EXISTS canceled_at timestamptz;

CREATE TABLE IF NOT EXISTS invoices (
  id                  bigint PRIMARY KEY,
  workspace_id        bigint NOT NULL,
  stripe_invoice_id   varchar(64) NOT NULL,
  amount_usd_cents    bigint NOT NULL,
  status              invoice_status NOT NULL,
  pdf_url             varchar(512),
  hosted_url          varchar(512),
  issued_at           timestamptz NOT NULL,
  created_at          timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_inv_stripe UNIQUE (stripe_invoice_id)
);
CREATE INDEX IF NOT EXISTS idx_inv_ws_issued ON invoices (workspace_id, issued_at DESC);

-- =============================================================================
-- §2.5 Workspace model access
-- =============================================================================
-- Platform-owned virtual product models remain outside the provider catalog.
-- Restricted rows are visible and callable only after entitlement resolution.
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

CREATE TABLE IF NOT EXISTS workspace_model_entitlements (
  id            bigint PRIMARY KEY,
  workspace_id  bigint NOT NULL,
  model_slug    varchar(128) NOT NULL,
  effect        varchar(16) NOT NULL
    CONSTRAINT ck_workspace_model_entitlements_effect CHECK (effect IN ('allow','deny')),
  source        varchar(16) NOT NULL
    CONSTRAINT ck_workspace_model_entitlements_source CHECK (source IN ('manual','plan','rollout','experiment')),
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uq_workspace_model_entitlements_source UNIQUE (workspace_id, model_slug, source)
);
CREATE INDEX IF NOT EXISTS idx_workspace_model_entitlements_workspace
  ON workspace_model_entitlements (workspace_id, model_slug);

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
  workspace_id    bigint NOT NULL,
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
-- CREATE TABLE IF NOT EXISTS does not add columns to an existing installation;
-- keep these additive guards before indexes that reference the new fields.
ALTER TABLE routing_rules
  ADD COLUMN IF NOT EXISTS api_key_scope varchar(16) NOT NULL DEFAULT 'selected',
  ADD COLUMN IF NOT EXISTS priority int NOT NULL DEFAULT 100;
CREATE INDEX IF NOT EXISTS idx_rr_workspace ON routing_rules (workspace_id);
CREATE INDEX IF NOT EXISTS idx_rr_resolution ON routing_rules (workspace_id, status, priority DESC, id ASC);

-- Selected-scope bindings. A policy may target many keys; each key has at most
-- one selected policy, while any number of all-scope policies may also match.
CREATE TABLE IF NOT EXISTS routing_policy_bindings (
  id            bigint PRIMARY KEY,
  policy_id     bigint NOT NULL,
  api_key_id    bigint NOT NULL,
  workspace_id  bigint NOT NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_rpb_apikey UNIQUE (api_key_id)
);
CREATE INDEX IF NOT EXISTS idx_rpb_policy ON routing_policy_bindings (policy_id);
CREATE INDEX IF NOT EXISTS idx_rpb_apikey ON routing_policy_bindings (api_key_id);

CREATE TABLE IF NOT EXISTS routing_rule_events (
  id            bigint PRIMARY KEY,
  rule_id       bigint NOT NULL,
  workspace_id  bigint NOT NULL,
  event         varchar(32) NOT NULL,
  actor_user_id bigint NOT NULL,
  metadata      jsonb,
  created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_rre_rule_time ON routing_rule_events (rule_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_rre_ws_time ON routing_rule_events (workspace_id, created_at DESC);

-- =============================================================================
-- §2.6 Usage & Logs (partitioned + BRIN)
-- =============================================================================
-- Personal and enterprise request details have independent lifecycle parents.
-- Both use UTC-day RANGE children. Readers query the two physical parents
-- directly; migration 041 converts an existing legacy usage_records table.
CREATE TABLE IF NOT EXISTS personal_usage_records (
  request_id           uuid NOT NULL,
  usage_report_schema_version smallint,
  resource_status      varchar(64),
  delivery_status      varchar(32),
  upstream_request_id  varchar(512),
  client_ip            inet,
  is_stream            boolean,
  request_path         varchar(256),
  route_trace          jsonb,
  quota_detail         jsonb,
  workspace_id         bigint NOT NULL,
  api_key_id           bigint NOT NULL,
  member_id            bigint,
  user_id              bigint,
  model                text NOT NULL,
  response_model       text,
  family               text NOT NULL,
  vendor               text NOT NULL,
  billing_type         billing_type NOT NULL,
  first_token_ms       int NOT NULL,
  duration_ms          int NOT NULL,
  input_tokens         int NOT NULL,
  output_tokens        int NOT NULL,
  cached_tokens        int NOT NULL DEFAULT 0,
  reasoning_tokens     int NOT NULL DEFAULT 0,
  cache_write_5m_tokens int NOT NULL DEFAULT 0,
  cache_write_1h_tokens int NOT NULL DEFAULT 0,
  billing_discount_snapshot jsonb,
  original_cost_usd_cents bigint,
  cost_usd_cents       bigint NOT NULL,
  original_cost_usd    numeric(38,18),
  cost_usd             numeric(38,18) NOT NULL DEFAULT 0,
  billing_breakdown    jsonb,
  billing_source       varchar(16),
  billing_event_id     varchar(32),
  billing_schema_version smallint,
  billing_event_payload jsonb,
  billing_discount_off_percent numeric(5,2),
  billing_billed_at    timestamptz,
  billing_settled_at   timestamptz,
  billing_failure_reason varchar(1000),
  billing_status       varchar(32) NOT NULL DEFAULT 'not_applicable',
  credits_charged      bigint NOT NULL DEFAULT 0,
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
  PRIMARY KEY (workspace_id, ts, request_id),
  CONSTRAINT ck_pur_original_cost_cents_nonnegative CHECK (original_cost_usd_cents IS NULL OR original_cost_usd_cents >= 0),
  CONSTRAINT ck_pur_cost_cents_nonnegative CHECK (cost_usd_cents >= 0),
  CONSTRAINT ck_pur_original_cost_nonnegative CHECK (original_cost_usd IS NULL OR original_cost_usd >= 0),
  CONSTRAINT ck_pur_cost_nonnegative CHECK (cost_usd >= 0),
  CONSTRAINT ck_pur_tool_successful_calls_nonnegative CHECK (tool_successful_calls >= 0),
  CONSTRAINT ck_pur_tool_original_cost_nonnegative CHECK (tool_original_cost_usd IS NULL OR tool_original_cost_usd >= 0),
  CONSTRAINT ck_pur_tool_cost_nonnegative CHECK (tool_cost_usd >= 0),
  CONSTRAINT ck_pur_tool_cost_cents_nonnegative CHECK (tool_cost_usd_cents >= 0),
  CONSTRAINT ck_pur_tool_billing_status CHECK (tool_billing_status IN ('waiting_bill','settled','not_applicable')),
  CONSTRAINT ck_pur_billing_status CHECK (billing_status IN ('waiting_bill','settled','failed','unavailable','not_applicable')),
  CONSTRAINT ck_pur_usage_report_schema CHECK (usage_report_schema_version IS NULL OR usage_report_schema_version IN (2,3)),
  CONSTRAINT ck_pur_delivery_status CHECK (delivery_status IS NULL OR delivery_status IN ('completed','cancelled_by_client','interrupted','unknown')),
  CONSTRAINT ck_pur_v2_status_contract CHECK (
    usage_report_schema_version NOT IN (2,3)
    OR (
      resource_status IS NOT NULL
      AND resource_status <> 'cancelled_by_client'
      AND delivery_status IS NOT NULL
    )
  ),
  CONSTRAINT ck_pur_v3_tool_billing_contract CHECK (
    usage_report_schema_version IS DISTINCT FROM 3
    OR (
      (tool_successful_calls = 0 AND tool_billing_status = 'not_applicable' AND tool_pricing_snapshot IS NULL)
      OR (tool_successful_calls > 0 AND tool_billing_status IN ('waiting_bill','settled') AND tool_pricing_snapshot IS NOT NULL)
    )
  ),
  CONSTRAINT ck_pur_credits_charged_nonnegative CHECK (credits_charged >= 0)
) PARTITION BY RANGE (ts);
CREATE INDEX IF NOT EXISTS idx_pur_ts_brin ON personal_usage_records USING brin (ts) WITH (pages_per_range = 32);
CREATE INDEX IF NOT EXISTS idx_pur_ws_model_ts ON personal_usage_records (workspace_id, model, ts DESC);
CREATE INDEX IF NOT EXISTS idx_pur_key_ts ON personal_usage_records (api_key_id, ts DESC);
CREATE INDEX IF NOT EXISTS idx_pur_ws_member_ts ON personal_usage_records (workspace_id, member_id, ts DESC);
CREATE INDEX IF NOT EXISTS idx_pur_ws_ts ON personal_usage_records (workspace_id, ts DESC);
CREATE INDEX IF NOT EXISTS idx_pur_ws_request ON personal_usage_records (workspace_id, request_id);
CREATE INDEX IF NOT EXISTS idx_pur_upstream_request ON personal_usage_records (upstream_request_id);
CREATE INDEX IF NOT EXISTS idx_pur_billing_event ON personal_usage_records (billing_event_id) WHERE billing_event_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS enterprise_usage_records
  (LIKE personal_usage_records INCLUDING ALL)
  PARTITION BY RANGE (ts);
CREATE INDEX IF NOT EXISTS idx_eur_upstream_request ON enterprise_usage_records (upstream_request_id);
ALTER TABLE personal_usage_records ALTER COLUMN member_id DROP NOT NULL;
ALTER TABLE personal_usage_records ALTER COLUMN user_id DROP NOT NULL;
ALTER TABLE enterprise_usage_records ALTER COLUMN member_id DROP NOT NULL;
ALTER TABLE enterprise_usage_records ALTER COLUMN user_id DROP NOT NULL;
CREATE INDEX IF NOT EXISTS idx_eur_billing_event ON enterprise_usage_records (billing_event_id) WHERE billing_event_id IS NOT NULL;

-- Global settlement idempotency is deliberately outside the time-partitioned
-- usage parents: PostgreSQL partition uniqueness must otherwise include ts.
CREATE TABLE IF NOT EXISTS usage_settlement_keys (
  workspace_id bigint NOT NULL,
  request_id   uuid NOT NULL,
  usage_ts     timestamptz NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (workspace_id, request_id)
);

-- Usage rows may only be inserted by the versioned settlement writer after it
-- has claimed the global workspace/request ledger key. Besides protecting
-- manual/direct writes, this fences legacy pods during a rolling deployment:
-- their transaction fails before any wallet or subscription charge commits.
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
    WHERE workspace_id = NEW.workspace_id
      AND request_id = NEW.request_id
      AND usage_ts = NEW.ts
  ) THEN
    RAISE EXCEPTION 'usage settlement ledger claim is required';
  END IF;
  RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_enforce_personal_usage_settlement_claim ON personal_usage_records;
CREATE TRIGGER trg_enforce_personal_usage_settlement_claim
BEFORE INSERT ON personal_usage_records
FOR EACH ROW
EXECUTE FUNCTION enforce_usage_settlement_claim();

DROP TRIGGER IF EXISTS trg_enforce_enterprise_usage_settlement_claim ON enterprise_usage_records;
CREATE TRIGGER trg_enforce_enterprise_usage_settlement_claim
BEFORE INSERT ON enterprise_usage_records
FOR EACH ROW
EXECUTE FUNCTION enforce_usage_settlement_claim();

DO $$
DECLARE
  day_start date := (CURRENT_TIMESTAMP AT TIME ZONE 'UTC')::date;
  parent_name text;
BEGIN
  FOREACH parent_name IN ARRAY ARRAY['personal_usage_records', 'enterprise_usage_records']
  LOOP
    EXECUTE format(
      'CREATE TABLE IF NOT EXISTS %I PARTITION OF %I FOR VALUES FROM (%L) TO (%L)',
      format('%s_%s', parent_name, to_char(day_start, 'YYYYMMDD')),
      parent_name,
      day_start::text || ' 00:00:00+00',
      (day_start + 1)::text || ' 00:00:00+00'
    );
  END LOOP;

END $$;

-- usage_daily_agg: pre-aggregation (usage_daily_aggregator worker, UTC 0:15).
CREATE TABLE IF NOT EXISTS usage_daily_agg (
  workspace_id     bigint NOT NULL,
  day              date NOT NULL,
  api_key_id       bigint NOT NULL DEFAULT 0,
  member_id        bigint NOT NULL DEFAULT 0,
  model            varchar(128) NOT NULL DEFAULT '',
  requests         bigint NOT NULL DEFAULT 0,
  input_tokens     bigint NOT NULL DEFAULT 0,
  output_tokens    bigint NOT NULL DEFAULT 0,
  cost_usd_cents   bigint NOT NULL DEFAULT 0,
  cost_usd         numeric(38,18) NOT NULL DEFAULT 0,
  updated_at       timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (workspace_id, day, api_key_id, member_id, model),
  CONSTRAINT ck_uda_cost_cents_nonnegative CHECK (cost_usd_cents >= 0),
  CONSTRAINT ck_uda_cost_nonnegative CHECK (cost_usd >= 0)
);
CREATE INDEX IF NOT EXISTS idx_uda_ws_day ON usage_daily_agg (workspace_id, day);
CREATE INDEX IF NOT EXISTS idx_uda_day_workspace_usage
ON usage_daily_agg (day, workspace_id)
INCLUDE (requests, input_tokens, output_tokens);

CREATE TABLE IF NOT EXISTS usage_guards (
  workspace_id                  bigint PRIMARY KEY,
  monthly_budget_usd_cents      bigint,
  monthly_budget_notification_percent smallint,
  monthly_budget_notification_interval_hours smallint,
  monthly_budget_notification_max_count smallint,
  premium_model_guard_enabled   boolean NOT NULL DEFAULT false,
  premium_models                jsonb,
  billing_window                varchar(32) NOT NULL DEFAULT 'workspace_calendar_month',
  updated_at                    timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE usage_guards
  ADD COLUMN IF NOT EXISTS monthly_budget_notification_percent smallint;
ALTER TABLE usage_guards
  DROP CONSTRAINT IF EXISTS chk_usage_guards_budget_notification_percent;
ALTER TABLE usage_guards
  ADD CONSTRAINT chk_usage_guards_budget_notification_percent
  CHECK (
    monthly_budget_notification_percent IS NULL
    OR monthly_budget_notification_percent BETWEEN 1 AND 100
  );
ALTER TABLE usage_guards
  ADD COLUMN IF NOT EXISTS monthly_budget_notification_interval_hours smallint,
  ADD COLUMN IF NOT EXISTS monthly_budget_notification_max_count smallint;
ALTER TABLE usage_guards
  ALTER COLUMN billing_window SET DEFAULT 'workspace_calendar_month';
UPDATE usage_guards
SET billing_window = 'workspace_calendar_month'
WHERE billing_window = 'utc_calendar_month';
ALTER TABLE usage_guards
  DROP CONSTRAINT IF EXISTS chk_usage_guards_budget_notification_interval;
ALTER TABLE usage_guards
  ADD CONSTRAINT chk_usage_guards_budget_notification_interval
  CHECK (monthly_budget_notification_interval_hours IS NULL OR monthly_budget_notification_interval_hours BETWEEN 1 AND 168);
ALTER TABLE usage_guards
  DROP CONSTRAINT IF EXISTS chk_usage_guards_budget_notification_max_count;
ALTER TABLE usage_guards
  ADD CONSTRAINT chk_usage_guards_budget_notification_max_count
  CHECK (monthly_budget_notification_max_count IS NULL OR monthly_budget_notification_max_count BETWEEN 1 AND 30);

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

CREATE TABLE IF NOT EXISTS models (
  slug                 varchar(64) PRIMARY KEY,
  family               varchar(64) NOT NULL,
  capabilities         jsonb NOT NULL,
  modality_input       jsonb NOT NULL,
  modality_output      jsonb NOT NULL,
  context_window       int NOT NULL DEFAULT 0,
  status               model_status NOT NULL DEFAULT 'live',
  publish_timestamp    bigint NOT NULL,
  billing_unit         billing_unit NOT NULL,
  pricing_headline     jsonb NOT NULL,
  price_items          jsonb NOT NULL,
  deprecated_at        timestamptz,
  sunset_at            timestamptz,
  updated_at           timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_models_family ON models (family);
CREATE INDEX IF NOT EXISTS idx_models_status ON models (status);
CREATE INDEX IF NOT EXISTS idx_models_capabilities ON models USING gin (capabilities);
CREATE INDEX IF NOT EXISTS idx_models_modality_input ON models USING gin (modality_input);

CREATE TABLE IF NOT EXISTS model_discount_views (
  view                 varchar(16) NOT NULL,
  scope                varchar(16) NOT NULL,
  scope_key            varchar(64) NOT NULL,
  discount_off_percent numeric(5,2) NOT NULL,
  effective_from       timestamptz NOT NULL,
  effective_to         timestamptz,
  updated_at           timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (view, scope, scope_key),
  CONSTRAINT ck_mdv_discount_range CHECK (discount_off_percent BETWEEN 0 AND 100)
);

-- Per-workspace, per-model/series discounts (workspace-specific pricing). Applied to the
-- in-memory catalog at read time for members of the workspace; anonymous /
-- non-member callers see official (undiscounted) prices. Resolution precedence
-- per model: target_type 'model' (slug) > 'family' (family name) > 'all' ('*').
CREATE TABLE IF NOT EXISTS workspace_model_discounts (
  id                    bigint PRIMARY KEY,
  workspace_id          bigint NOT NULL,
  target_type           varchar(16) NOT NULL,   -- 'model' | 'family' | 'all'
  target_key            varchar(128) NOT NULL,  -- model slug | family name | '*'
  discount_off_percent  numeric(5,2) NOT NULL,  -- 0..100
  created_at            timestamptz NOT NULL DEFAULT now(),
  updated_at            timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_wmd_target UNIQUE (workspace_id, target_type, target_key),
  CONSTRAINT ck_wmd_discount_range CHECK (discount_off_percent BETWEEN 0 AND 100)
);
CREATE INDEX IF NOT EXISTS idx_wmd_ws ON workspace_model_discounts (workspace_id);


CREATE TABLE IF NOT EXISTS model_popularity_snapshots (
  "window"             varchar(8) NOT NULL,
  model_slug           varchar(64) NOT NULL,
  rank                 int NOT NULL,
  request_count        bigint NOT NULL,
  updated_at           timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("window", model_slug)
);
CREATE INDEX IF NOT EXISTS idx_mps_window_rank ON model_popularity_snapshots ("window", rank);

-- =============================================================================
-- §2.9 Privacy
-- =============================================================================
CREATE TABLE IF NOT EXISTS privacy_exports (
  id                    bigint PRIMARY KEY,
  workspace_id          bigint NOT NULL,
  user_id               bigint NOT NULL,
  type                  export_type NOT NULL,
  status                export_status NOT NULL DEFAULT 'generating',
  filters               jsonb,
  file_path             varchar(512),
  sha256                char(64),
  size_bytes            bigint,
  download_expires_at   timestamptz,
  error_reason          varchar(1024),
  requested_at          timestamptz NOT NULL DEFAULT now(),
  ready_at              timestamptz
);
CREATE INDEX IF NOT EXISTS idx_pe_ws_requested ON privacy_exports (workspace_id, requested_at DESC);
CREATE INDEX IF NOT EXISTS idx_pe_status ON privacy_exports (status);

-- Billing workbooks are generated asynchronously from immutable request-time
-- pricing snapshots and stored as private S3 objects.
CREATE TABLE IF NOT EXISTS billing_export_jobs (
  id                    bigint PRIMARY KEY,
  workspace_id          bigint NOT NULL,
  requested_by_user_id  bigint NOT NULL,
  retry_of_id           bigint,
  retry_request_hash    char(64),
  period_type           varchar(16) NOT NULL CHECK (period_type IN ('day', 'month', 'year')),
  period                varchar(10) NOT NULL,
  timezone              varchar(128) NOT NULL,
  range_start           timestamptz NOT NULL,
  range_end             timestamptz NOT NULL,
  data_as_of            timestamptz,
  status                varchar(16) NOT NULL DEFAULT 'queued'
                          CHECK (status IN ('queued', 'running', 'ready', 'failed')),
  object_key            varchar(512),
  file_name             varchar(255) NOT NULL,
  sha256                char(64),
  size_bytes            bigint NOT NULL DEFAULT 0 CHECK (size_bytes >= 0),
  request_count         bigint NOT NULL DEFAULT 0 CHECK (request_count >= 0),
  error_reason          varchar(1024),
  attempt               int NOT NULL DEFAULT 0 CHECK (attempt >= 0),
  requested_at          timestamptz NOT NULL DEFAULT now(),
  queued_at             timestamptz NOT NULL DEFAULT now(),
  started_at            timestamptz,
  ready_at              timestamptz,
  updated_at            timestamptz NOT NULL DEFAULT now(),
	storage_locator       jsonb,
  CHECK (range_end > range_start)
);
ALTER TABLE billing_export_jobs
  ADD COLUMN IF NOT EXISTS retry_request_hash char(64),
  ADD COLUMN IF NOT EXISTS queued_at timestamptz;
UPDATE billing_export_jobs SET queued_at = requested_at WHERE queued_at IS NULL;
ALTER TABLE billing_export_jobs ALTER COLUMN queued_at SET DEFAULT now();
ALTER TABLE billing_export_jobs ALTER COLUMN queued_at SET NOT NULL;
CREATE INDEX IF NOT EXISTS idx_bej_workspace_creator_requested
  ON billing_export_jobs (workspace_id, requested_by_user_id, requested_at DESC);
CREATE INDEX IF NOT EXISTS idx_bej_queue_queued_at
  ON billing_export_jobs (queued_at ASC) WHERE status = 'queued';
CREATE INDEX IF NOT EXISTS idx_bej_running
  ON billing_export_jobs (started_at ASC) WHERE status = 'running';

-- =============================================================================
-- §2.11 Notifications
-- =============================================================================
CREATE TABLE IF NOT EXISTS notifications (
  id             bigint PRIMARY KEY,
  user_id        bigint NOT NULL,
  workspace_id   bigint,
  source_ref     varchar(128),
  kind           notification_kind NOT NULL,
  severity       notification_severity NOT NULL DEFAULT 'info',
  title          jsonb NOT NULL,
  body           jsonb NOT NULL,
  cta            jsonb,
  is_read        boolean NOT NULL DEFAULT false,
  read_at        timestamptz,
  created_at     timestamptz NOT NULL DEFAULT now()
);
-- CREATE TABLE IF NOT EXISTS does not add columns to an existing installation.
-- Keep additive columns explicit before any index that references them so the
-- canonical schema can be safely replayed before numbered migrations.
ALTER TABLE notifications ADD COLUMN IF NOT EXISTS source_ref varchar(128);
CREATE INDEX IF NOT EXISTS idx_notif_user_created ON notifications (user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_notif_user_unread ON notifications (user_id, created_at DESC) WHERE is_read = false;
CREATE INDEX IF NOT EXISTS idx_notif_ws ON notifications (workspace_id) WHERE workspace_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uk_notif_broadcast_user
  ON notifications (source_ref, user_id)
  WHERE source_ref IS NOT NULL AND kind = 'system_announcement';
CREATE UNIQUE INDEX IF NOT EXISTS uk_notif_monthly_budget_source_user
  ON notifications (source_ref, user_id)
  WHERE source_ref IS NOT NULL AND kind = 'monthly_budget_threshold';
CREATE UNIQUE INDEX IF NOT EXISTS uk_notif_balance_alert_source_user
  ON notifications (source_ref, user_id)
  WHERE source_ref IS NOT NULL AND kind = 'low_balance';
CREATE TABLE IF NOT EXISTS monthly_budget_notification_issuances (
  workspace_id          bigint NOT NULL,
  period_start          date NOT NULL,
  sequence              smallint NOT NULL DEFAULT 1,
  stage_percent         smallint,
  timezone              varchar(64),
  range_start           timestamptz,
  range_end             timestamptz,
  budget_usd_cents      bigint NOT NULL,
  notification_percent smallint NOT NULL,
  spend_usd_cents       bigint NOT NULL,
  attempt               int NOT NULL DEFAULT 0,
  next_attempt_at       timestamptz NOT NULL DEFAULT now(),
  last_error            varchar(64),
  failed_at             timestamptz,
  created_at            timestamptz NOT NULL DEFAULT now(),
  processed_at          timestamptz,
  PRIMARY KEY (workspace_id, period_start, sequence),
  CONSTRAINT chk_monthly_budget_issuance_percent
    CHECK (notification_percent BETWEEN 1 AND 100),
  CONSTRAINT chk_monthly_budget_issuance_stage
    CHECK (stage_percent IS NULL OR stage_percent IN (80, 100)),
  CONSTRAINT chk_monthly_budget_issuance_snapshot
    CHECK (
      (stage_percent IS NULL AND timezone IS NULL AND range_start IS NULL AND range_end IS NULL)
      OR
      (stage_percent IN (80, 100)
        AND timezone IS NOT NULL AND btrim(timezone) <> ''
        AND range_start IS NOT NULL AND range_end IS NOT NULL
        AND range_end > range_start)
    ),
  CONSTRAINT chk_monthly_budget_issuance_sequence
    CHECK (sequence BETWEEN 1 AND 30 OR sequence IN (80, 100))
);
ALTER TABLE monthly_budget_notification_issuances
  ADD COLUMN IF NOT EXISTS sequence smallint NOT NULL DEFAULT 1,
  ADD COLUMN IF NOT EXISTS stage_percent smallint,
  ADD COLUMN IF NOT EXISTS timezone varchar(64),
  ADD COLUMN IF NOT EXISTS range_start timestamptz,
  ADD COLUMN IF NOT EXISTS range_end timestamptz,
  ADD COLUMN IF NOT EXISTS attempt int NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS next_attempt_at timestamptz NOT NULL DEFAULT now(),
  ADD COLUMN IF NOT EXISTS last_error varchar(64),
  ADD COLUMN IF NOT EXISTS failed_at timestamptz;
ALTER TABLE monthly_budget_notification_issuances
  DROP CONSTRAINT IF EXISTS monthly_budget_notification_issuances_pkey;
ALTER TABLE monthly_budget_notification_issuances
  ADD CONSTRAINT monthly_budget_notification_issuances_pkey
  PRIMARY KEY (workspace_id, period_start, sequence);
ALTER TABLE monthly_budget_notification_issuances
  DROP CONSTRAINT IF EXISTS chk_monthly_budget_issuance_sequence;
ALTER TABLE monthly_budget_notification_issuances
  ADD CONSTRAINT chk_monthly_budget_issuance_sequence
  CHECK (sequence BETWEEN 1 AND 30 OR sequence IN (80, 100));
ALTER TABLE monthly_budget_notification_issuances
  DROP CONSTRAINT IF EXISTS chk_monthly_budget_issuance_stage;
ALTER TABLE monthly_budget_notification_issuances
  ADD CONSTRAINT chk_monthly_budget_issuance_stage
  CHECK (stage_percent IS NULL OR stage_percent IN (80, 100));
ALTER TABLE monthly_budget_notification_issuances
  DROP CONSTRAINT IF EXISTS chk_monthly_budget_issuance_snapshot;
ALTER TABLE monthly_budget_notification_issuances
  ADD CONSTRAINT chk_monthly_budget_issuance_snapshot
  CHECK (
    (stage_percent IS NULL AND timezone IS NULL AND range_start IS NULL AND range_end IS NULL)
    OR
    (stage_percent IN (80, 100)
      AND timezone IS NOT NULL AND btrim(timezone) <> ''
      AND range_start IS NOT NULL AND range_end IS NOT NULL
      AND range_end > range_start)
  );
DROP INDEX IF EXISTS idx_monthly_budget_issuances_pending;
CREATE INDEX idx_monthly_budget_issuances_pending
  ON monthly_budget_notification_issuances (next_attempt_at, created_at, workspace_id)
  WHERE processed_at IS NULL AND failed_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uk_monthly_budget_issuance_stage
  ON monthly_budget_notification_issuances (workspace_id, period_start, stage_percent)
  WHERE stage_percent IS NOT NULL;

UPDATE workspaces
SET settings = jsonb_set(settings, '{billing_window}', '"workspace_calendar_month"', false)
WHERE settings ? 'billing_window'
  AND settings->>'billing_window' = 'utc_calendar_month';

CREATE TABLE IF NOT EXISTS balance_alert_notification_states (
  workspace_id       bigint PRIMARY KEY,
  cycle_no           bigint NOT NULL DEFAULT 0,
  is_below           boolean NOT NULL DEFAULT false,
  notification_count smallint NOT NULL DEFAULT 0,
  last_issued_at      timestamptz,
  updated_at          timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT chk_balance_alert_state_cycle CHECK (cycle_no >= 0),
  CONSTRAINT chk_balance_alert_state_count CHECK (notification_count BETWEEN 0 AND 30)
);

CREATE TABLE IF NOT EXISTS balance_alert_notification_issuances (
  workspace_id            bigint NOT NULL,
  cycle_no                bigint NOT NULL,
  sequence                smallint NOT NULL,
  balance_usd_cents       bigint NOT NULL,
  balance_alert_usd_cents bigint NOT NULL,
  attempt                 int NOT NULL DEFAULT 0,
  next_attempt_at         timestamptz NOT NULL DEFAULT now(),
  last_error              varchar(64),
  failed_at               timestamptz,
  created_at              timestamptz NOT NULL DEFAULT now(),
  processed_at            timestamptz,
  PRIMARY KEY (workspace_id, cycle_no, sequence),
  CONSTRAINT chk_balance_alert_issuance_cycle CHECK (cycle_no > 0),
  CONSTRAINT chk_balance_alert_issuance_sequence CHECK (sequence BETWEEN 1 AND 30)
);
CREATE INDEX IF NOT EXISTS idx_balance_alert_issuances_pending
  ON balance_alert_notification_issuances (next_attempt_at, created_at, workspace_id)
  WHERE processed_at IS NULL AND failed_at IS NULL;

CREATE TABLE IF NOT EXISTS notification_broadcasts (
  broadcast_id  varchar(128) PRIMARY KEY,
  created_at    timestamptz NOT NULL DEFAULT now()
);

-- =============================================================================
-- §2.10 Cross-cutting
-- =============================================================================
CREATE TABLE IF NOT EXISTS event_outbox (
  id              bigint PRIMARY KEY,
  aggregate       varchar(64) NOT NULL,
  aggregate_id    varchar(128) NOT NULL,
  event           varchar(64) NOT NULL,
  payload         jsonb NOT NULL,
  attempt         int NOT NULL DEFAULT 0,
  next_attempt_at timestamptz NOT NULL,
  processed_at    timestamptz,
  failed_at       timestamptz,
  last_error      varchar(512) NOT NULL DEFAULT '',
  created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_eo_pending ON event_outbox (next_attempt_at)
  WHERE processed_at IS NULL AND failed_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_eo_aggregate ON event_outbox (aggregate, aggregate_id);

-- Durable operator-facing mail delivery history owned by tclaw-admin. The
-- outbox remains the queue; these tables deliberately exclude message bodies,
-- template variables, credentials, reset tokens and verification codes.
CREATE TABLE IF NOT EXISTS mail_deliveries (
  id                   bigint PRIMARY KEY,
  outbox_id            bigint UNIQUE,
  kind                 varchar(128) NOT NULL,
  recipient            varchar(320) NOT NULL DEFAULT '',
  recipient_normalized varchar(320) NOT NULL DEFAULT '',
  source_ref           varchar(255) NOT NULL DEFAULT '',
  transport            varchar(32) NOT NULL DEFAULT '',
  status               varchar(16) NOT NULL,
  attempt_count        integer NOT NULL DEFAULT 0,
  last_error           varchar(1000) NOT NULL DEFAULT '',
  queued_at            timestamptz NOT NULL DEFAULT now(),
  last_attempt_at      timestamptz,
  delivered_at         timestamptz,
  created_at           timestamptz NOT NULL DEFAULT now(),
  updated_at           timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT chk_mail_deliveries_status CHECK (
    status IN ('queued','retrying','delivered','failed','expired','invalid')
  )
);
ALTER TABLE mail_deliveries ALTER COLUMN id DROP IDENTITY IF EXISTS;

CREATE INDEX IF NOT EXISTS idx_mail_deliveries_status_queued
  ON mail_deliveries (status, queued_at DESC);
CREATE INDEX IF NOT EXISTS idx_mail_deliveries_kind_queued
  ON mail_deliveries (kind, queued_at DESC);
CREATE INDEX IF NOT EXISTS idx_mail_deliveries_recipient_normalized
  ON mail_deliveries (recipient_normalized, queued_at DESC);

CREATE TABLE IF NOT EXISTS mail_delivery_attempts (
  delivery_id  bigint NOT NULL REFERENCES mail_deliveries(id) ON DELETE CASCADE,
  attempt_no   integer NOT NULL,
  transport    varchar(32) NOT NULL DEFAULT '',
  status       varchar(16) NOT NULL,
  error        varchar(1000) NOT NULL DEFAULT '',
  attempted_at timestamptz NOT NULL,
  finished_at  timestamptz NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (delivery_id, attempt_no),
  CONSTRAINT chk_mail_delivery_attempts_status CHECK (
    status IN ('retrying','delivered','failed','expired','invalid')
  )
);
DO $$ BEGIN
  IF EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_schema = 'public' AND table_name = 'mail_delivery_attempts' AND column_name = 'id'
  ) THEN
    ALTER TABLE mail_delivery_attempts DROP CONSTRAINT IF EXISTS mail_delivery_attempts_pkey;
    ALTER TABLE mail_delivery_attempts DROP CONSTRAINT IF EXISTS uq_mail_delivery_attempt;
    ALTER TABLE mail_delivery_attempts DROP COLUMN id;
    ALTER TABLE mail_delivery_attempts ADD PRIMARY KEY (delivery_id, attempt_no);
  END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_mail_delivery_attempts_delivery
  ON mail_delivery_attempts (delivery_id, attempt_no);

CREATE TABLE IF NOT EXISTS idempotency_keys (
  key_hash        varchar(64) PRIMARY KEY,
  user_id         bigint NOT NULL,
  endpoint        varchar(128) NOT NULL,
  response_status int NOT NULL,
  response_body   bytea NOT NULL,
  created_at      timestamptz NOT NULL DEFAULT now(),
  expires_at      timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_idem_expires ON idempotency_keys (expires_at);

CREATE TABLE IF NOT EXISTS system_configs (
  config_key    varchar(128) PRIMARY KEY,
  value         jsonb NOT NULL,
  updated_by    bigint,
  updated_at    timestamptz NOT NULL DEFAULT now(),
  version       int NOT NULL DEFAULT 1
);

CREATE TABLE IF NOT EXISTS legal_document_drafts (
  singleton_key smallint PRIMARY KEY DEFAULT 1 CHECK (singleton_key = 1),
  version       bigint NOT NULL DEFAULT 1 CHECK (version > 0),
  documents     jsonb NOT NULL CHECK (jsonb_typeof(documents) = 'array'),
  updated_by    bigint,
  updated_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS legal_document_revisions (
  revision      bigint PRIMARY KEY CHECK (revision > 0),
  documents     jsonb NOT NULL CHECK (jsonb_typeof(documents) = 'array'),
  published_by  bigint,
  published_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_legal_document_revisions_published
  ON legal_document_revisions (published_at DESC);

CREATE OR REPLACE FUNCTION reject_legal_document_revision_mutation()
RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'published legal document revisions are immutable';
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_legal_document_revisions_immutable
  ON legal_document_revisions;
CREATE TRIGGER trg_legal_document_revisions_immutable
  BEFORE UPDATE OR DELETE ON legal_document_revisions
  FOR EACH ROW EXECUTE FUNCTION reject_legal_document_revision_mutation();

CREATE TABLE IF NOT EXISTS legal_notification_jobs (
  id                  bigint PRIMARY KEY,
  legal_revision      bigint NOT NULL UNIQUE REFERENCES legal_document_revisions(revision),
  outbox_id           bigint NOT NULL UNIQUE,
  status              varchar(16) NOT NULL DEFAULT 'queued',
  cursor_user_id      bigint NOT NULL DEFAULT 0,
  audience_snapshotted_at timestamptz,
  total_recipients    bigint NOT NULL DEFAULT 0,
  site_notified       bigint NOT NULL DEFAULT 0,
  mail_queued         bigint NOT NULL DEFAULT 0,
  skipped             bigint NOT NULL DEFAULT 0,
  last_error          varchar(1000) NOT NULL DEFAULT '',
  started_at          timestamptz,
  completed_at        timestamptz,
  created_at          timestamptz NOT NULL DEFAULT now(),
  updated_at          timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT chk_legal_notification_job_status
    CHECK (status IN ('queued','running','completed','failed')),
  CONSTRAINT chk_legal_notification_job_counts
    CHECK (
      cursor_user_id >= 0 AND total_recipients >= 0 AND site_notified >= 0
      AND mail_queued >= 0 AND skipped >= 0
    )
);
CREATE INDEX IF NOT EXISTS idx_legal_notification_jobs_pending
  ON legal_notification_jobs (created_at, id)
  WHERE status IN ('queued','running');

CREATE TABLE IF NOT EXISTS legal_notification_audience (
  job_id            bigint NOT NULL REFERENCES legal_notification_jobs(id) ON DELETE CASCADE,
  user_id           bigint NOT NULL,
  email             varchar(320) NOT NULL DEFAULT '',
  email_normalized  varchar(320) NOT NULL DEFAULT '',
  locale            varchar(16) NOT NULL DEFAULT 'en',
  skip_reason       varchar(32) NOT NULL DEFAULT '',
  notification_id   bigint,
  processed_at      timestamptz,
  created_at        timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (job_id, user_id),
  CONSTRAINT chk_legal_notification_audience_skip
    CHECK (skip_reason IN ('','missing_email','duplicate_email'))
);
CREATE INDEX IF NOT EXISTS idx_legal_notification_audience_cursor
  ON legal_notification_audience (job_id, user_id);
CREATE INDEX IF NOT EXISTS idx_legal_notification_audience_email
  ON legal_notification_audience (job_id, email_normalized)
  WHERE email_normalized <> '';

CREATE TABLE IF NOT EXISTS legal_notification_recipients (
  job_id            bigint NOT NULL REFERENCES legal_notification_jobs(id) ON DELETE CASCADE,
  user_id           bigint NOT NULL,
  email             varchar(320) NOT NULL,
  email_normalized  varchar(320) NOT NULL,
  locale            varchar(16) NOT NULL DEFAULT 'en',
  outbox_id         bigint NOT NULL UNIQUE,
  created_at        timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (job_id, email_normalized),
  CONSTRAINT uk_legal_notification_recipient_user UNIQUE (job_id, user_id),
  CONSTRAINT chk_legal_notification_recipient_email CHECK (email_normalized <> '')
);
CREATE INDEX IF NOT EXISTS idx_legal_notification_recipients_job
  ON legal_notification_recipients (job_id, outbox_id);

CREATE TABLE IF NOT EXISTS email_dedupe (
  dedupe_key    varchar(128) PRIMARY KEY,
  sent_at       timestamptz NOT NULL DEFAULT now(),
  expires_at    timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ed_expires ON email_dedupe (expires_at);

WITH recent_legacy_rounds AS (
  SELECT n.workspace_id, max(n.created_at) AS issued_at
  FROM notifications n
  WHERE n.workspace_id IS NOT NULL
    AND n.kind = 'low_balance'
    AND n.created_at >= now() - interval '24 hours'
  GROUP BY n.workspace_id
  UNION ALL
  SELECT split_part(d.dedupe_key, ':', 2)::bigint AS workspace_id,
         max(d.sent_at) AS issued_at
  FROM email_dedupe d
  WHERE d.dedupe_key ~ '^low_balance:[0-9]+:[0-9]+$'
    AND d.sent_at >= now() - interval '24 hours'
  GROUP BY split_part(d.dedupe_key, ':', 2)::bigint
),
latest_legacy_round AS (
  SELECT workspace_id, max(issued_at) AS issued_at
  FROM recent_legacy_rounds
  GROUP BY workspace_id
)
INSERT INTO balance_alert_notification_states (
  workspace_id, cycle_no, is_below, notification_count, last_issued_at, updated_at
)
SELECT w.workspace_id, 1, true, 1, r.issued_at, now()
FROM wallets w
JOIN latest_legacy_round r ON r.workspace_id = w.workspace_id
WHERE w.balance_alert_usd_cents > 0
  AND w.balance_usd_cents < w.balance_alert_usd_cents
ON CONFLICT (workspace_id) DO NOTHING;

CREATE TABLE IF NOT EXISTS audit_logs (
  id              bigint PRIMARY KEY,
  actor_user_id   bigint,
  workspace_id    bigint,
  action          varchar(64) NOT NULL,
  resource_type   varchar(64),
  resource_id     varchar(64),
  ip              varchar(64),
  user_agent      varchar(512),
  metadata        jsonb,
  created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_al_actor_time ON audit_logs (actor_user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_al_ws_time ON audit_logs (workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_al_action_time ON audit_logs (action, created_at DESC);

-- Provider upstreams — real base URLs + API keys for upstream provider families
-- (Anthropic / OpenAI / Google / …). Written into every apikey's rl:apikey:{id}:cfg
-- (upstream_base_url + upstream_api_key) so llm-gateway can proxy directly to
-- the provider without a config-sync roundtrip. Managed via the internal admin
-- API POST /inner/api/v1/admin/provider_upstreams/{set,list}.
CREATE TABLE IF NOT EXISTS provider_upstreams (
  family        varchar(32) PRIMARY KEY,
  base_url      text NOT NULL,
  api_key       text NOT NULL, -- enc:v1 AES-256-GCM ciphertext; legacy plaintext is upgraded on next write
  updated_at    timestamptz NOT NULL DEFAULT now(),
  created_at    timestamptz NOT NULL DEFAULT now()
);

-- Workspace-owned upstream supply catalog. Monetary values are exact USD.
CREATE TABLE IF NOT EXISTS workspace_supply_providers (
    id bigint PRIMARY KEY,
    workspace_id bigint NOT NULL REFERENCES workspaces(id),
    name varchar(120) NOT NULL,
    protocol varchar(32) NOT NULL CHECK (protocol IN ('openai','anthropic','gemini')),
    base_url text NOT NULL,
    api_key_encrypted text NOT NULL,
    enabled boolean NOT NULL DEFAULT true,
    available_balance numeric(38,18) NOT NULL DEFAULT 0 CHECK (available_balance >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, name),
    UNIQUE (workspace_id, id)
);
CREATE INDEX IF NOT EXISTS idx_workspace_supply_providers_workspace
    ON workspace_supply_providers (workspace_id, enabled, id);

CREATE TABLE IF NOT EXISTS workspace_supply_models (
    id bigint PRIMARY KEY,
    workspace_id bigint NOT NULL REFERENCES workspaces(id),
    slug varchar(160) NOT NULL,
    display_name varchar(200) NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, slug),
    UNIQUE (workspace_id, id)
);

CREATE TABLE IF NOT EXISTS workspace_supply_model_offers (
    id bigint PRIMARY KEY,
    workspace_id bigint NOT NULL REFERENCES workspaces(id),
    model_id bigint NOT NULL,
    provider_id bigint NOT NULL,
    upstream_model varchar(200) NOT NULL,
    input_price numeric(38,18) NOT NULL CHECK (input_price >= 0),
    output_price numeric(38,18) NOT NULL CHECK (output_price >= 0),
    cached_input_price numeric(38,18) NOT NULL CHECK (cached_input_price >= 0),
    priority integer NOT NULL DEFAULT 100,
    max_input_tokens bigint NOT NULL CHECK (max_input_tokens > 0),
    max_output_tokens bigint NOT NULL CHECK (max_output_tokens > 0),
    enabled boolean NOT NULL DEFAULT true,
    version bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, model_id, provider_id),
    FOREIGN KEY (workspace_id, model_id) REFERENCES workspace_supply_models(workspace_id, id),
    FOREIGN KEY (workspace_id, provider_id) REFERENCES workspace_supply_providers(workspace_id, id)
);
CREATE INDEX IF NOT EXISTS idx_workspace_supply_offers_selection
    ON workspace_supply_model_offers (workspace_id, model_id, enabled, priority, id);

CREATE TABLE IF NOT EXISTS workspace_supply_reservations (
    id uuid PRIMARY KEY,
    workspace_id bigint NOT NULL REFERENCES workspaces(id),
    api_key_id bigint NOT NULL REFERENCES api_keys(id),
    request_id uuid NOT NULL,
    model_slug varchar(160) NOT NULL,
    provider_id bigint NOT NULL REFERENCES workspace_supply_providers(id),
    offer_id bigint NOT NULL REFERENCES workspace_supply_model_offers(id),
    offer_version bigint NOT NULL,
    protocol varchar(32) NOT NULL,
    upstream_model varchar(200) NOT NULL,
    input_price numeric(38,18) NOT NULL,
    output_price numeric(38,18) NOT NULL,
    cached_input_price numeric(38,18) NOT NULL,
    max_input_tokens bigint NOT NULL,
    max_output_tokens bigint NOT NULL,
    reserved_amount numeric(38,18) NOT NULL CHECK (reserved_amount >= 0),
    settled_amount numeric(38,18),
    status varchar(24) NOT NULL CHECK (status IN ('reserved','settled','released','unknown')),
    outcome varchar(24),
    created_at timestamptz NOT NULL DEFAULT now(),
    settled_at timestamptz,
    UNIQUE (workspace_id, request_id)
);
CREATE INDEX IF NOT EXISTS idx_workspace_supply_reservations_pending
    ON workspace_supply_reservations (workspace_id, status, created_at)
    WHERE status IN ('reserved','unknown');

CREATE TABLE IF NOT EXISTS workspace_supply_ledger (
    id bigint PRIMARY KEY,
    workspace_id bigint NOT NULL REFERENCES workspaces(id),
    provider_id bigint NOT NULL REFERENCES workspace_supply_providers(id),
    kind varchar(24) NOT NULL CHECK (kind IN ('credit','reserve','settle','release','unknown','adjustment')),
    amount numeric(38,18) NOT NULL,
    settled_cost numeric(38,18),
    balance_after numeric(38,18) NOT NULL CHECK (balance_after >= 0),
    idempotency_key varchar(200),
    reservation_id uuid REFERENCES workspace_supply_reservations(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, provider_id, idempotency_key),
    UNIQUE (reservation_id, kind)
);
CREATE INDEX IF NOT EXISTS idx_workspace_supply_ledger_provider
    ON workspace_supply_ledger (workspace_id, provider_id, created_at DESC, id DESC);

-- Admin principals — control-plane identities owned by tclaw-admin. They are
-- deliberately independent from Platform users and Workspace lifecycle.
CREATE TABLE IF NOT EXISTS admin_principals (
  id                  bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
  email               varchar(320) NOT NULL,
  email_normalized    varchar(320) NOT NULL,
  password_hash       varchar(255) NOT NULL,
  name                varchar(128) NOT NULL,
  role                varchar(32) NOT NULL DEFAULT 'admin',
  status              varchar(16) NOT NULL DEFAULT 'active',
  auth_version        integer NOT NULL DEFAULT 1,
  created_by          bigint,
  last_login_at       timestamptz,
  password_changed_at timestamptz NOT NULL DEFAULT now(),
  created_at          timestamptz NOT NULL DEFAULT now(),
  updated_at          timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uk_admin_principals_email UNIQUE (email_normalized),
  CONSTRAINT chk_admin_principals_email_normalized
    CHECK (email_normalized = lower(btrim(email))),
  CONSTRAINT chk_admin_principals_role CHECK (role IN ('admin','super_admin')),
  CONSTRAINT chk_admin_principals_status CHECK (status IN ('active','disabled')),
  CONSTRAINT chk_admin_principals_auth_version CHECK (auth_version > 0)
);
CREATE INDEX IF NOT EXISTS idx_admin_principals_status
  ON admin_principals (status, role);

-- Notification channels — external bot webhook targets (WeCom / Feishu).
-- The dispatcher drains event_outbox rows with aggregate='notification.external',
-- looks up channels whose subscribed_kinds contains the event kind, and POSTs
-- the payload as a bot message. Managed via the internal admin API POST
-- /inner/api/v1/admin/notification-channels/*.
DO $$ BEGIN
  CREATE TYPE notification_channel_kind AS ENUM ('wecom_bot','feishu_bot');
EXCEPTION WHEN duplicate_object THEN NULL; END $$;

CREATE TABLE IF NOT EXISTS notification_channels (
  id               bigint PRIMARY KEY,
  name             varchar(128)              NOT NULL,
  kind             notification_channel_kind NOT NULL,
  webhook_url      text                      NOT NULL,
  secret           text,
  subscribed_kinds text[] NOT NULL DEFAULT '{}',
  enabled          boolean NOT NULL DEFAULT true,
  created_by       bigint,
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_notification_channels_enabled
  ON notification_channels (enabled) WHERE enabled = true;
CREATE INDEX IF NOT EXISTS idx_notification_channels_kinds
  ON notification_channels USING GIN (subscribed_kinds);

-- Long-lived user announcements. Per-user read state remains in notifications;
-- email terminal delivery state remains in tclaw-admin mail_deliveries.
CREATE TABLE IF NOT EXISTS announcements (
  id               bigint PRIMARY KEY,
  slug             varchar(128) NOT NULL UNIQUE,
  category         varchar(32) NOT NULL DEFAULT 'general',
  severity         notification_severity NOT NULL DEFAULT 'info',
  model_slug       varchar(128) NOT NULL DEFAULT '',
  title            jsonb NOT NULL,
  summary          jsonb NOT NULL,
  body             jsonb NOT NULL,
  highlight_title  jsonb NOT NULL DEFAULT '{}'::jsonb,
  highlight_body   jsonb NOT NULL DEFAULT '{}'::jsonb,
  cta_label        jsonb NOT NULL,
  email_subject    jsonb NOT NULL,
  email_preheader  jsonb NOT NULL DEFAULT '{}'::jsonb,
  published_at     timestamptz NOT NULL,
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT chk_announcements_category
    CHECK (category IN ('general','model_launch','maintenance','billing')),
  CONSTRAINT chk_announcements_slug
    CHECK (slug ~ '^[a-z0-9]+(?:-[a-z0-9]+)*$'),
  CONSTRAINT chk_announcements_locales
    CHECK (
      title ?& ARRAY['zh','en']
      AND summary ?& ARRAY['zh','en']
      AND body ?& ARRAY['zh','en']
      AND cta_label ?& ARRAY['zh','en']
      AND email_subject ?& ARRAY['zh','en']
    )
);
CREATE INDEX IF NOT EXISTS idx_announcements_published
  ON announcements (published_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS announcement_delivery_jobs (
  id                       bigint PRIMARY KEY,
  announcement_id          bigint NOT NULL UNIQUE REFERENCES announcements(id) ON DELETE CASCADE,
  outbox_id                bigint NOT NULL UNIQUE,
  status                   varchar(16) NOT NULL DEFAULT 'queued',
  cursor_user_id           bigint NOT NULL DEFAULT 0,
  audience_snapshotted_at  timestamptz,
  total_recipients         bigint NOT NULL DEFAULT 0,
  site_notified            bigint NOT NULL DEFAULT 0,
  mail_queued              bigint NOT NULL DEFAULT 0,
  skipped                  bigint NOT NULL DEFAULT 0,
  last_error               varchar(1000) NOT NULL DEFAULT '',
  started_at               timestamptz,
  completed_at             timestamptz,
  created_at               timestamptz NOT NULL DEFAULT now(),
  updated_at               timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT chk_announcement_delivery_job_status
    CHECK (status IN ('queued','running','completed','failed'))
);
CREATE INDEX IF NOT EXISTS idx_announcement_delivery_jobs_pending
  ON announcement_delivery_jobs (created_at, id)
  WHERE status IN ('queued','running');

CREATE TABLE IF NOT EXISTS announcement_recipients (
  announcement_id  bigint NOT NULL REFERENCES announcements(id) ON DELETE CASCADE,
  user_id           bigint NOT NULL,
  email             varchar(320) NOT NULL DEFAULT '',
  email_normalized  varchar(320) NOT NULL DEFAULT '',
  locale            varchar(16) NOT NULL DEFAULT 'en',
  notification_id   bigint,
  mail_outbox_id    bigint,
  mail_skip_reason  varchar(32) NOT NULL DEFAULT '',
  processed_at      timestamptz,
  created_at        timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (announcement_id, user_id),
  CONSTRAINT chk_announcement_recipient_mail_skip
    CHECK (mail_skip_reason IN ('','missing_email','duplicate_email'))
);
CREATE UNIQUE INDEX IF NOT EXISTS uk_announcement_recipient_mail
  ON announcement_recipients (announcement_id, email_normalized)
  WHERE mail_skip_reason = '';
CREATE INDEX IF NOT EXISTS idx_announcement_recipients_outbox
  ON announcement_recipients (announcement_id, mail_outbox_id)
  WHERE mail_outbox_id IS NOT NULL;

-- Public AI-news aggregation. These posts are independent from product
-- announcements: publishing never creates notifications, mail, or outbox work.
CREATE TABLE IF NOT EXISTS news_posts (
  id               bigint PRIMARY KEY,
  slug             varchar(128) NOT NULL UNIQUE,
  title            varchar(500) NOT NULL,
  summary          text NOT NULL,
  content_origin   varchar(16) NOT NULL,
  content_format   varchar(16) NOT NULL,
  body_markdown    text NOT NULL DEFAULT '',
  source_name      varchar(200) NOT NULL,
  source_author    varchar(200) NOT NULL DEFAULT '',
  source_url       varchar(2048) NOT NULL DEFAULT '',
  source_kind      varchar(16) NOT NULL,
  youtube_video_id varchar(11) NOT NULL DEFAULT '',
  source_published_at timestamptz NOT NULL DEFAULT now(),
  status           varchar(16) NOT NULL DEFAULT 'draft',
  published_at     timestamptz,
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT chk_news_posts_slug
    CHECK (slug ~ '^[a-z0-9]+(?:-[a-z0-9]+)*$'),
  CONSTRAINT chk_news_posts_source_kind
    CHECK (source_kind IN ('youtube','other')),
  CONSTRAINT chk_news_posts_content_origin
    CHECK (content_origin IN ('official','external')),
  CONSTRAINT chk_news_posts_content_format
    CHECK (content_format IN ('article','video')),
  CONSTRAINT chk_news_posts_youtube_id
    CHECK ((source_kind = 'youtube' AND youtube_video_id ~ '^[A-Za-z0-9_-]{11}$')
      OR (source_kind = 'other' AND youtube_video_id = '')),
  CONSTRAINT chk_news_posts_status
    CHECK (status IN ('draft','published','archived')),
  CONSTRAINT chk_news_posts_published_at
    CHECK (status <> 'published' OR published_at IS NOT NULL),
  CONSTRAINT chk_news_posts_content_shape CHECK (
    (content_origin = 'official' AND content_format = 'article' AND source_name = 'ApiGo'
      AND source_url = '' AND source_kind = 'other' AND youtube_video_id = '' AND body_markdown <> '')
    OR (content_format = 'video' AND source_kind = 'youtube' AND source_url <> ''
      AND youtube_video_id ~ '^[A-Za-z0-9_-]{11}$' AND body_markdown = '')
    OR (content_origin = 'external' AND content_format = 'article' AND source_name <> ''
      AND source_url <> '' AND source_kind = 'other' AND youtube_video_id = '' AND body_markdown = '')
  )
);
CREATE INDEX IF NOT EXISTS idx_news_posts_published
  ON news_posts (source_published_at DESC, id DESC)
  WHERE status = 'published';

CREATE TABLE IF NOT EXISTS news_post_models (
  post_id    bigint NOT NULL,
  model_slug varchar(128) NOT NULL,
  model_name varchar(256) NOT NULL,
  family     varchar(128) NOT NULL,
  position   smallint NOT NULL,
  PRIMARY KEY (post_id, model_slug),
  CONSTRAINT uk_news_post_models_position UNIQUE (post_id, position),
  CONSTRAINT chk_news_post_models_position CHECK (position > 0)
);
CREATE INDEX IF NOT EXISTS idx_news_post_models_slug
  ON news_post_models (model_slug, post_id);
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

-- Integration fragment for migrations/001_schema.sql. Fixed-period spend
-- buckets retain their original anchor window when settlement happens later.
CREATE TABLE IF NOT EXISTS spend_budget_buckets (
  workspace_id     bigint NOT NULL,
  scope_type       varchar(16) NOT NULL,
  scope_id         bigint NOT NULL,
  period_days      smallint NOT NULL,
  period_start     timestamptz NOT NULL,
  period_end       timestamptz NOT NULL,
  spent_amount     numeric(38,18) NOT NULL DEFAULT 0,
  reserved_amount  numeric(38,18) NOT NULL DEFAULT 0,
  updated_at       timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (workspace_id, scope_type, scope_id, period_days, period_start),
  CONSTRAINT ck_spend_budget_scope CHECK (scope_type IN ('member', 'apikey')),
  CONSTRAINT ck_spend_budget_period CHECK (period_days IN (1, 7, 30)),
  CONSTRAINT ck_spend_budget_window CHECK (period_end > period_start),
  CONSTRAINT ck_spend_budget_amounts CHECK (spent_amount >= 0 AND reserved_amount >= 0)
);

CREATE TABLE IF NOT EXISTS spend_budget_reservations (
  id               uuid PRIMARY KEY,
  workspace_id     bigint NOT NULL,
  request_id       uuid NOT NULL,
  api_key_id       bigint NOT NULL,
  member_id        bigint,
  reserved_amount  numeric(38,18) NOT NULL,
  actual_amount    numeric(38,18),
  status           varchar(16) NOT NULL DEFAULT 'reserved',
  created_at       timestamptz NOT NULL DEFAULT now(),
  settled_at       timestamptz,
  CONSTRAINT uk_spend_budget_request UNIQUE (workspace_id, request_id),
  CONSTRAINT ck_spend_budget_reservation_status CHECK (status IN ('reserved', 'settled', 'released', 'unknown')),
  CONSTRAINT ck_spend_budget_reservation_amounts CHECK (reserved_amount >= 0 AND (actual_amount IS NULL OR actual_amount >= 0))
);

CREATE TABLE IF NOT EXISTS spend_budget_allocations (
  reservation_id   uuid NOT NULL,
  workspace_id     bigint NOT NULL,
  scope_type       varchar(16) NOT NULL,
  scope_id         bigint NOT NULL,
  period_days      smallint NOT NULL,
  period_start     timestamptz NOT NULL,
  period_end       timestamptz NOT NULL,
  reserved_amount  numeric(38,18) NOT NULL,
  settled_amount   numeric(38,18) NOT NULL DEFAULT 0,
  PRIMARY KEY (reservation_id, scope_type, scope_id, period_days),
  CONSTRAINT fk_spend_budget_allocation_reservation FOREIGN KEY (reservation_id) REFERENCES spend_budget_reservations(id),
  CONSTRAINT ck_spend_budget_allocation_scope CHECK (scope_type IN ('member', 'apikey')),
  CONSTRAINT ck_spend_budget_allocation_period CHECK (period_days IN (1, 7, 30)),
  CONSTRAINT ck_spend_budget_allocation_amounts CHECK (reserved_amount >= 0 AND settled_amount >= 0)
);

CREATE INDEX IF NOT EXISTS idx_spend_budget_reservations_key
  ON spend_budget_reservations (workspace_id, api_key_id, created_at DESC);
