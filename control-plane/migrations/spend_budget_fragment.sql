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
