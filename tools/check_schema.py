#!/usr/bin/env python3
"""Validate the PostgreSQL publication boundary for the open-source product."""

from __future__ import annotations

import re
from pathlib import Path


CANONICAL_SCHEMA = Path("control-plane/migrations/001_schema.sql")
REQUIRED_TABLES = {
    "users", "sessions", "platform_settings",
    "api_keys", "usage_records",
    "usage_settlement_keys", "supply_providers", "supply_models",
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


def check_schema(root: Path) -> list[str]:
    schema = root / CANONICAL_SCHEMA
    if not schema.is_file():
        return [f"missing canonical schema: {CANONICAL_SCHEMA}"]
    errors = check_schema_text(schema.read_text(encoding="utf-8"))
    for path in sorted((root / "control-plane/migrations").glob("*.sql")):
        if path != schema:
            errors.append(f"unexpected duplicate or historical SQL artifact: {path.relative_to(root)}")
    return errors


if __name__ == "__main__":
    failures = check_schema(Path(__file__).resolve().parent.parent)
    if failures:
        raise SystemExit("\n".join(failures))
    print("Open-source schema checks passed.")
