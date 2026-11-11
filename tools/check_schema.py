#!/usr/bin/env python3
"""Validate the PostgreSQL publication boundary for the open-source product."""

from __future__ import annotations

import re
from pathlib import Path


CANONICAL_SCHEMA = Path("control-plane/migrations/001_schema.sql")
INTEGRATION_UPGRADE = Path("control-plane/migrations/003_platform_integration.sql")
PROTOCOL_UPGRADE = Path("control-plane/migrations/004_supply_exposed_protocols.sql")
RESERVATION_UPGRADE = Path("control-plane/migrations/005_supply_reservation_entry_protocol.sql")
RESERVATION_V2_UPGRADE = Path("control-plane/migrations/006_supply_reservation_v2.sql")
DECISIONS_CACHE_UPGRADE = Path("control-plane/migrations/007_decisions_cache_write.sql")
USAGE_REVIEW_UPGRADE = Path("control-plane/migrations/008_supply_usage_review_facts.sql")
DECISION_BUDGET_UPGRADE = Path("control-plane/migrations/009_decision_input_budget.sql")
UPSTREAM_REVIEW_UPGRADE = Path("control-plane/migrations/010_supply_upstream_request_review.sql")
TEXT_CACHE_WRITE_FLAT_UPGRADE = Path("control-plane/migrations/011_text_cache_write_flat.sql")
TEXT_CACHE_WRITE_TTL_UPGRADE = Path("control-plane/migrations/012_text_cache_write_ttl.sql")
REQUIRED_TABLES = {
    "platform_identities", "integration_projects",
    "users", "sessions", "platform_settings",
    "api_keys", "usage_records",
    "usage_settlement_keys", "supply_providers", "supply_models",
    "supply_usage_review_facts",
    "supply_model_offers", "supply_affinities",
    "supply_offer_cooldowns", "supply_reservations",
    "supply_ledger", "spend_budget_buckets", "spend_budget_reservations",
    "spend_budget_allocations",
}
REMOVED_TABLES = {
    'oauth_accounts', 'oauth_states', 'password_reset_tokens', 'user_mfa_factors', 'user_mfa_recovery_codes', 'mfa_login_challenges', 'account_closure_requests', 'wallets', 'billing_records', 'daily_settlements', 'daily_settlement_projection_state', 'wallet_balance_events', 'usage_daily_agg', 'privacy_exports', 'notifications', 'monthly_budget_notification_issuances', 'balance_alert_notification_states', 'balance_alert_notification_issuances', 'event_outbox', 'email_dedupe',
    "workspaces", "platform_contexts", "workspace_members",
    "workspace_audit_policies", "workspace_log_policies",
    "audit_logs", "admin_principals", "mail_deliveries", "mail_delivery_attempts",
    "routing_rule_events", "model_discount_views", "model_popularity_snapshots",
    "idempotency_keys", "subscriptions", "payment_methods", "topup_sessions",
    "topup_refund_requests", "invoices", "enterprise_applications",
    "enterprise_approval_notification_issuances", "billing_export_jobs",
    "legal_document_drafts", "legal_document_revisions", "legal_notification_jobs",
    "legal_notification_audience", "legal_notification_recipients",
    "news_posts", "news_post_models", "announcements", "announcement_delivery_jobs",
    "announcement_recipients", "notification_broadcasts", "workspace_model_discounts",
    "personal_usage_records", "enterprise_usage_records", "models", "notification_channels", "workspace_invites",
}
COMMERCIAL_IDENTIFIERS = re.compile(
    r"\b(?:stripe_\w*|subscription\w*|coding_plan|buyonce_\w*|topup_\w*|"
    r"invoice_\w*|refund\w*|credits_charged|billing_email|tax_id|\w*discount\w*)\b", re.IGNORECASE
)


def check_schema_text(content: str) -> list[str]:
    errors: list[str] = []
    sql = re.sub(r"(?m)^\s*--[^\n]*", "", content)
    tables = set(re.findall(
        r"\bCREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-z_][a-z_0-9]*)",
        sql, re.IGNORECASE,
    ))
    for name in sorted(REQUIRED_TABLES - tables):
        errors.append(f"canonical schema is missing core table: {name}")
    for name in sorted(REMOVED_TABLES & tables):
        errors.append(f"removed table must not be published: {name}")
    for name in sorted({match.group().lower() for match in COMMERCIAL_IDENTIFIERS.finditer(sql)}):
        errors.append(f"commercial database identifier must not be published: {name}")
    for name in sorted(set(re.findall(r"\b(?:workspace_id|workspace_type|member_id|owner_user_id|owner_kind|default_workspace_id)\b", sql, re.IGNORECASE))):
        errors.append(f"obsolete tenant identity must not be published: {name}")
    if re.search(r"(?mi)^\s*(?:INSERT\s+INTO|UPDATE\s+|DELETE\s+FROM|COPY\s+)", sql):
        errors.append("canonical schema must not contain sample rows or historical data backfills")
    if re.search(r"\bALTER\s+TABLE\b", sql, re.IGNORECASE):
        errors.append("define the final empty-installation table shape directly, without historical ALTER guards")
    return errors


def check_integration_upgrade(canonical: str, content: str) -> list[str]:
    """Allow only the two additive identity definitions, identical to the empty-install schema."""
    sql = re.sub(r"(?m)^\s*--[^\n]*", "", content)
    definitions = re.compile(r"CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+(platform_identities|integration_projects)\s*\(.*?\);", re.IGNORECASE | re.DOTALL)
    normalize = lambda value: re.sub(r"\s+", "", value).lower()
    expected = {name: normalize(statement.group()) for statement in definitions.finditer(canonical) for name in [statement.group(1)]}
    actual = {statement.group(1): normalize(statement.group()) for statement in definitions.finditer(sql)}
    function = re.compile(r"CREATE OR REPLACE FUNCTION protect_platform_creator\(\) RETURNS trigger AS \$\$.*?\$\$ LANGUAGE plpgsql;", re.DOTALL)
    canonical_function = function.search(canonical)
    upgrade_function = function.search(sql)
    if canonical_function is None or upgrade_function is None or normalize(canonical_function.group()) != normalize(upgrade_function.group()):
        return ["integration upgrade creator protection must match the canonical function"]
    remainder = function.sub("", definitions.sub("", sql))
    if normalize(remainder) != "begin;commit;" or actual != expected or len(list(definitions.finditer(sql))) != 2:
        return ["integration upgrade must only add canonical identity tables and their creator protection in one transaction"]
    return []


def check_protocol_upgrade(canonical: str, content: str) -> list[str]:
    """Permit only the idempotent additive protocol-configuration upgrade."""
    normalize = lambda value: re.sub(r"\s+", "", re.sub(r"(?m)^\s*--[^\n]*", "", value)).lower()
    expected = """ALTER TABLE supply_models ADD COLUMN IF NOT EXISTS exposed_protocols jsonb;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'supply_models_exposed_protocols_array' AND conrelid = 'supply_models'::regclass) THEN
    ALTER TABLE supply_models ADD CONSTRAINT supply_models_exposed_protocols_array CHECK (exposed_protocols IS NULL OR jsonb_typeof(exposed_protocols) = 'array');
  END IF;
END $$;"""
    column = "exposed_protocols jsonb CONSTRAINT supply_models_exposed_protocols_array CHECK (exposed_protocols IS NULL OR jsonb_typeof(exposed_protocols) = 'array')"
    if normalize(column) not in normalize(canonical) or normalize(content) != normalize(expected):
        return ["protocol upgrade must only add the canonical exposed_protocols column and constraint"]
    return []


def check_reservation_upgrade(canonical: str, content: str) -> list[str]:
    """Require the exact additive, idempotent reservation protocol upgrade."""
    normalize = lambda value: re.sub(r"\s+", "", re.sub(r"(?m)^\s*--[^\n]*", "", value)).lower()
    expected = "ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS entry_protocol varchar(64);"
    if normalize("entry_protocol varchar(64)") not in normalize(canonical) or normalize(content) != normalize(expected):
        return ["reservation upgrade must only add the canonical entry_protocol column"]
    return []


def check_reservation_v2_upgrade(canonical: str, content: str) -> list[str]:
    """Permit only the additive v2 reservation contract."""
    normalize = lambda value: re.sub(r"\s+", "", re.sub(r"(?m)^\s*--[^\n]*", "", value)).lower()
    expected = """ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS contract_version integer NOT NULL DEFAULT 1;
ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS candidate_protocols jsonb;
ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS request_contract jsonb;
ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS upstream_protocol varchar(64);
ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS target_base_url text;
ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS target_credential_digest varchar(64);
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'supply_reservations_v2_contract' AND conrelid = 'supply_reservations'::regclass) THEN
    ALTER TABLE supply_reservations ADD CONSTRAINT supply_reservations_v2_contract CHECK (
      (contract_version = 1 AND candidate_protocols IS NULL AND request_contract IS NULL AND upstream_protocol IS NULL AND target_base_url IS NULL AND target_credential_digest IS NULL)
      OR (contract_version = 2 AND entry_protocol IS NOT NULL AND candidate_protocols IS NOT NULL AND jsonb_typeof(candidate_protocols) = 'array' AND request_contract IS NOT NULL AND jsonb_typeof(request_contract) = 'object' AND upstream_protocol IS NOT NULL AND target_base_url IS NOT NULL AND target_credential_digest IS NOT NULL)
    );
  END IF;
END $$;"""
    constraint = """CONSTRAINT supply_reservations_v2_contract CHECK (
      (contract_version = 1 AND candidate_protocols IS NULL AND request_contract IS NULL AND upstream_protocol IS NULL AND target_base_url IS NULL AND target_credential_digest IS NULL)
      OR (contract_version = 2 AND entry_protocol IS NOT NULL AND candidate_protocols IS NOT NULL AND jsonb_typeof(candidate_protocols) = 'array' AND request_contract IS NOT NULL AND jsonb_typeof(request_contract) = 'object' AND upstream_protocol IS NOT NULL AND target_base_url IS NOT NULL AND target_credential_digest IS NOT NULL)
    )"""
    required = ("contract_version integer NOT NULL DEFAULT 1", "candidate_protocols jsonb", "request_contract jsonb", "upstream_protocol varchar(64)", "target_base_url text", "target_credential_digest varchar(64)", constraint)
    if normalize(content) != normalize(expected) or any(normalize(part) not in normalize(canonical) for part in required):
        return ["reservation v2 upgrade must match the canonical additive contract"]
    return []


def check_decisions_cache_upgrade(canonical: str, content: str) -> list[str]:
    """Permit only the nullable cache-write prices and disjoint usage bucket."""
    normalize = lambda value: re.sub(r"\s+", "", re.sub(r"(?m)^\s*--[^\n]*", "", value)).lower()
    fields = (
        ("supply_models", "employee_cache_write_price numeric(38,18) CHECK (employee_cache_write_price >= 0)"),
        ("supply_model_offers", "cache_write_price numeric(38,18) CHECK (cache_write_price >= 0)"),
        ("supply_reservations", "employee_cache_write_price numeric(38,18) CHECK (employee_cache_write_price >= 0)"),
        ("supply_reservations", "cache_write_price numeric(38,18) CHECK (cache_write_price >= 0)"),
        ("usage_records", "cache_write_tokens integer NOT NULL DEFAULT 0 CHECK (cache_write_tokens >= 0)"),
    )
    expected = "\n".join(f"ALTER TABLE {table} ADD COLUMN IF NOT EXISTS {field};" for table, field in fields)
    if normalize(content) != normalize(expected):
        return ["decisions cache upgrade must only add the canonical prices and usage bucket"]
    for table, field in fields:
        match = re.search(rf"CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+{table}\s*\(.*?\n\);", canonical, re.IGNORECASE | re.DOTALL)
        if match is None or normalize(field) not in normalize(match.group()):
            return [f"canonical {table} must contain the decisions cache field"]
    return []


def check_usage_review_upgrade(canonical: str, content: str) -> list[str]:
    """Allow only the canonical review fact table and its pending index."""
    normalize = lambda value: re.sub(r"\s+", "", re.sub(r"(?m)^\s*--[^\n]*", "", value)).lower()
    table = re.compile(r"CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+supply_usage_review_facts\s*\(.*?\n\);", re.IGNORECASE | re.DOTALL)
    index = re.compile(r"CREATE\s+INDEX\s+IF\s+NOT\s+EXISTS\s+idx_supply_usage_review_pending\s+ON\s+supply_usage_review_facts\s*\(received_at,\s*reservation_id\)\s+WHERE\s+resolved_at\s+IS\s+NULL;", re.IGNORECASE)
    expected_table, expected_index = table.search(canonical), index.search(canonical)
    actual_table, actual_index = table.search(content), index.search(content)
    if not all((expected_table, expected_index, actual_table, actual_index)):
        return ["usage review upgrade must contain the canonical table and index"]
    legacy_table = expected_table.group().replace(",'supply_upstream_request_id_untrusted'", "")
    if normalize(legacy_table) != normalize(actual_table.group()) or normalize(expected_index.group()) != normalize(actual_index.group()):
        return ["usage review upgrade must match the canonical table and index"]
    remainder = index.sub("", table.sub("", content))
    if normalize(remainder):
        return ["usage review upgrade must not contain additional statements"]
    return []


def check_upstream_review_upgrade(canonical: str, content: str) -> list[str]:
    """Allow the additional untrusted provider identity review reason only."""
    normalize = lambda value: re.sub(r"\s+", "", re.sub(r"(?m)^\s*--[^\n]*", "", value)).lower()
    expected = """ALTER TABLE supply_usage_review_facts
    DROP CONSTRAINT IF EXISTS supply_usage_review_reason;
ALTER TABLE supply_usage_review_facts
    ADD CONSTRAINT supply_usage_review_reason CHECK (reason IN (
        'usage_pricing_unsupported',
        'supply_usage_family_mismatch',
        'supply_upstream_request_id_untrusted'
    ));"""
    canonical_constraint = "CONSTRAINT supply_usage_review_reason CHECK (reason IN ('usage_pricing_unsupported','supply_usage_family_mismatch','supply_upstream_request_id_untrusted'))"
    if normalize(content) != normalize(expected) or normalize(canonical_constraint) not in normalize(canonical):
        return ["upstream identity review upgrade must match the canonical review reason constraint"]
    return []


def check_decision_budget_upgrade(canonical: str, content: str) -> list[str]:
    """Allow only the decision provider, input ceiling and v2 output changes."""
    normalize = lambda value: re.sub(r"\s+", "", re.sub(r"(?m)^\s*--[^\n]*", "", value)).lower()
    expected = """ALTER TABLE supply_providers DROP CONSTRAINT IF EXISTS supply_providers_base_urls_check;
ALTER TABLE supply_providers
    ADD CONSTRAINT supply_providers_base_urls_check CHECK (
        jsonb_typeof(base_urls) = 'object'
        AND base_urls - ARRAY['openai', 'anthropic', 'gemini', 'typesafe']::text[] = '{}'::jsonb
        AND (NOT base_urls ? 'openai' OR jsonb_typeof(base_urls -> 'openai') = 'string')
        AND (NOT base_urls ? 'anthropic' OR jsonb_typeof(base_urls -> 'anthropic') = 'string')
        AND (NOT base_urls ? 'gemini' OR jsonb_typeof(base_urls -> 'gemini') = 'string')
        AND (NOT base_urls ? 'typesafe' OR jsonb_typeof(base_urls -> 'typesafe') = 'string')
        AND COALESCE(NULLIF(btrim(base_urls ->> 'openai'), ''),
                     NULLIF(btrim(base_urls ->> 'anthropic'), ''),
                     NULLIF(btrim(base_urls ->> 'gemini'), ''),
                     NULLIF(btrim(base_urls ->> 'typesafe'), '')) IS NOT NULL
    );
ALTER TABLE supply_providers DROP CONSTRAINT IF EXISTS supply_providers_protocol_check;
ALTER TABLE supply_providers
    ADD CONSTRAINT supply_providers_protocol_check CHECK (protocol IN ('openai','anthropic','gemini','typesafe'));
ALTER TABLE supply_model_offers
    ADD COLUMN IF NOT EXISTS max_billable_input_tokens bigint;
ALTER TABLE supply_model_offers
    DROP CONSTRAINT IF EXISTS supply_model_offers_max_billable_input_tokens_check;
ALTER TABLE supply_model_offers
    ADD CONSTRAINT supply_model_offers_max_billable_input_tokens_check
    CHECK (max_billable_input_tokens IS NULL OR max_billable_input_tokens > 0);
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'supply_reservations_decision_output_check'
                   AND conrelid = 'supply_reservations'::regclass) THEN
        ALTER TABLE supply_reservations
            ADD CONSTRAINT supply_reservations_decision_output_check
            CHECK (contract_version <> 2 OR
                   CASE WHEN request_contract->>'budget_mode' = 'decision_input'
                        THEN max_output_tokens = 0 ELSE max_output_tokens > 0 END);
    END IF;
END $$;"""
    required = (
        "base_urls - ARRAY['openai', 'anthropic', 'gemini', 'typesafe']::text[] = '{}'::jsonb",
        "NOT base_urls ? 'typesafe' OR jsonb_typeof(base_urls -> 'typesafe') = 'string'",
        "NULLIF(btrim(base_urls ->> 'typesafe'), '')",
        "protocol varchar(32) NOT NULL CHECK (protocol IN ('openai','anthropic','gemini','typesafe'))",
        "max_billable_input_tokens bigint CONSTRAINT supply_model_offers_max_billable_input_tokens_check CHECK (max_billable_input_tokens IS NULL OR max_billable_input_tokens > 0)",
        "CONSTRAINT supply_reservations_decision_output_check CHECK (contract_version <> 2 OR CASE WHEN request_contract->>'budget_mode' = 'decision_input' THEN max_output_tokens = 0 ELSE max_output_tokens > 0 END)",
    )
    if normalize(content) != normalize(expected) or any(normalize(part) not in normalize(canonical) for part in required):
        return ["decision budget upgrade must match the canonical input ceiling and output invariant"]
    return []


def check_text_cache_write_flat_upgrade(canonical: str, content: str) -> list[str]:
    """Allow only the explicitly priced flat cache-write contract and snapshots."""
    normalize = lambda value: re.sub(r"\s+", "", re.sub(r"(?m)^\s*--[^\n]*", "", value)).lower()
    fields = (
        ("supply_models", "employee_cache_write_flat_price numeric(38,18) CHECK (employee_cache_write_flat_price >= 0)"),
        ("supply_model_offers", "cache_write_flat_price numeric(38,18) CHECK (cache_write_flat_price >= 0)"),
        ("supply_model_offers", "cache_write_pricing_contract text NOT NULL DEFAULT '' CHECK (cache_write_pricing_contract IN ('', 'flat_total_v1'))"),
        ("supply_reservations", "cache_write_flat_price numeric(38,18) CHECK (cache_write_flat_price >= 0)"),
        ("supply_reservations", "employee_cache_write_flat_price numeric(38,18) CHECK (employee_cache_write_flat_price >= 0)"),
        ("supply_reservations", "cache_write_pricing_contract text NOT NULL DEFAULT '' CHECK (cache_write_pricing_contract IN ('', 'flat_total_v1'))"),
    )
    expected = "\n".join(f"ALTER TABLE {table} ADD COLUMN IF NOT EXISTS {field};" for table, field in fields)
    if normalize(content) != normalize(expected):
        return ["flat cache-write upgrade must only add the canonical contract and price fields"]
    for table, field in fields:
        match = re.search(rf"CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+{table}\s*\(.*?\n\);", canonical, re.IGNORECASE | re.DOTALL)
        canonical_field = field.replace("'flat_total_v1'))", "'flat_total_v1', 'ttl_split_v1'))")
        if match is None or normalize(canonical_field) not in normalize(match.group()):
            return [f"canonical {table} must contain the flat cache-write contract field"]
    return []


def check_text_cache_write_ttl_upgrade(canonical: str, content: str) -> list[str]:
    """Check the TTL prices, usage counters, and pricing contract upgrade."""
    normalize = lambda value: re.sub(r"\s+", "", re.sub(r"(?m)^\s*--[^\n]*", "", value)).lower()
    fields = []
    for table, prefix in (("supply_models", "employee_"), ("supply_model_offers", ""),
                          ("supply_reservations", ""), ("supply_reservations", "employee_")):
        for tier in ("5m", "1h", "30m", "12h"):
            name = f"{prefix}cache_write_{tier}_price"
            fields.append((table, f"{name} numeric(38,18) CHECK ({name} >= 0)"))
    for tier in ("30m", "12h"):
        name = f"cache_write_{tier}_tokens"
        fields.append(("usage_records", f"{name} integer NOT NULL DEFAULT 0 CHECK ({name} >= 0)"))
    statements = [f"ALTER TABLE {table} ADD COLUMN IF NOT EXISTS {field};" for table, field in fields]
    for table in ("supply_model_offers", "supply_reservations"):
        name = f"{table}_cache_write_pricing_contract_check"
        statements.extend((f"ALTER TABLE {table} DROP CONSTRAINT IF EXISTS {name};",
                           f"ALTER TABLE {table} ADD CONSTRAINT {name} CHECK (cache_write_pricing_contract IN ('', 'flat_total_v1', 'ttl_split_v1'));"))
    if normalize(content) != normalize("\n".join(statements)):
        return ["TTL cache-write upgrade must match the canonical prices, counters, and contract"]
    for table, field in fields:
        match = re.search(rf"CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+{table}\s*\(.*?\n\);", canonical, re.IGNORECASE | re.DOTALL)
        if match is None or normalize(field) not in normalize(match.group()):
            return [f"canonical {table} must contain the TTL cache-write field"]
    contract = "cache_write_pricing_contract text NOT NULL DEFAULT '' CHECK (cache_write_pricing_contract IN ('', 'flat_total_v1', 'ttl_split_v1'))"
    for table in ("supply_model_offers", "supply_reservations"):
        match = re.search(rf"CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+{table}\s*\(.*?\n\);", canonical, re.IGNORECASE | re.DOTALL)
        if match is None or normalize(contract) not in normalize(match.group()):
            return [f"canonical {table} must contain the TTL cache-write contract"]
    return []


def check_schema(root: Path) -> list[str]:
    schema = root / CANONICAL_SCHEMA
    if not schema.is_file():
        return [f"missing canonical schema: {CANONICAL_SCHEMA}"]
    errors = check_schema_text(schema.read_text(encoding="utf-8"))
    for path in sorted((root / "control-plane/migrations").glob("*.sql")):
        if path == root / INTEGRATION_UPGRADE:
            errors.extend(check_integration_upgrade(schema.read_text(encoding="utf-8"), path.read_text(encoding="utf-8")))
        elif path == root / PROTOCOL_UPGRADE:
            errors.extend(check_protocol_upgrade(schema.read_text(encoding="utf-8"), path.read_text(encoding="utf-8")))
        elif path == root / RESERVATION_UPGRADE:
            errors.extend(check_reservation_upgrade(schema.read_text(encoding="utf-8"), path.read_text(encoding="utf-8")))
        elif path == root / RESERVATION_V2_UPGRADE:
            errors.extend(check_reservation_v2_upgrade(schema.read_text(encoding="utf-8"), path.read_text(encoding="utf-8")))
        elif path == root / DECISIONS_CACHE_UPGRADE:
            errors.extend(check_decisions_cache_upgrade(schema.read_text(encoding="utf-8"), path.read_text(encoding="utf-8")))
        elif path == root / USAGE_REVIEW_UPGRADE:
            errors.extend(check_usage_review_upgrade(schema.read_text(encoding="utf-8"), path.read_text(encoding="utf-8")))
        elif path == root / DECISION_BUDGET_UPGRADE:
            errors.extend(check_decision_budget_upgrade(schema.read_text(encoding="utf-8"), path.read_text(encoding="utf-8")))
        elif path == root / UPSTREAM_REVIEW_UPGRADE:
            errors.extend(check_upstream_review_upgrade(schema.read_text(encoding="utf-8"), path.read_text(encoding="utf-8")))
        elif path == root / TEXT_CACHE_WRITE_FLAT_UPGRADE:
            errors.extend(check_text_cache_write_flat_upgrade(schema.read_text(encoding="utf-8"), path.read_text(encoding="utf-8")))
        elif path == root / TEXT_CACHE_WRITE_TTL_UPGRADE:
            errors.extend(check_text_cache_write_ttl_upgrade(schema.read_text(encoding="utf-8"), path.read_text(encoding="utf-8")))
        elif path != schema:
            errors.append(f"unexpected duplicate or historical SQL artifact: {path.relative_to(root)}")
    return errors


if __name__ == "__main__":
    failures = check_schema(Path(__file__).resolve().parent.parent)
    if failures:
        raise SystemExit("\n".join(failures))
    print("Open-source schema checks passed.")
