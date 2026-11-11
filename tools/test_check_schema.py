"""Regression checks for the published database boundary."""

import unittest
from pathlib import Path

from check_schema import check_schema_text, check_integration_upgrade, check_protocol_upgrade, check_reservation_upgrade, check_reservation_v2_upgrade, check_decisions_cache_upgrade, check_usage_review_upgrade, check_decision_budget_upgrade, check_upstream_review_upgrade, check_text_cache_write_flat_upgrade, check_text_cache_write_ttl_upgrade


class SchemaPublicationTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.schema = (Path(__file__).resolve().parent.parent / "control-plane/migrations/001_schema.sql").read_text()

    def test_current_schema_preserves_core_without_commercial_definitions(self):
        self.assertEqual(check_schema_text(self.schema), [])

    def test_rejects_payment_table_and_customer_identifier(self):
        errors = check_schema_text(self.schema + "\nCREATE TABLE payment_methods (stripe_customer_id text);")
        self.assertTrue(any("payment_methods" in error for error in errors))
        self.assertTrue(any("stripe_customer_id" in error for error in errors))

    def test_rejects_content_discount_and_split_usage_tables(self):
        for name in ("legal_document_drafts", "news_posts", "announcements", "workspace_model_discounts", "personal_usage_records", "enterprise_usage_records"):
            with self.subTest(table=name):
                errors = check_schema_text(self.schema + f"\nCREATE TABLE {name} (id bigint);")
                self.assertTrue(any(name in error for error in errors))

    def test_rejects_tenant_tables_and_identity_columns(self):
        for name in ("workspaces", "platform_contexts", "workspace_members", "workspace_audit_policies", "workspace_log_policies"):
            with self.subTest(table=name):
                errors = check_schema_text(self.schema + f"\nCREATE TABLE {name} (id bigint);")
                self.assertTrue(any(name in error for error in errors))
        for column in ("workspace_id", "workspace_type", "member_id", "owner_user_id", "owner_kind", "default_workspace_id"):
            with self.subTest(column=column):
                errors = check_schema_text(self.schema + f"\nCREATE TABLE unexpected_identity ({column} bigint);")
                self.assertTrue(any(column in error for error in errors))

    def test_rejects_removed_auth_wallet_and_job_tables(self):
        for name in ("oauth_accounts", "oauth_states", "user_mfa_factors", "user_mfa_recovery_codes", "mfa_login_challenges", "wallets", "billing_records", "daily_settlements", "notifications", "event_outbox", "usage_daily_agg", "privacy_exports"):
            with self.subTest(table=name):
                errors = check_schema_text(self.schema + f"\nCREATE TABLE {name} (id bigint);")
                self.assertTrue(any(name in error for error in errors))

    def test_rejects_sample_account_data(self):
        errors = check_schema_text(self.schema + "\nINSERT INTO users (id) VALUES (1);")
        self.assertTrue(any("sample rows" in error for error in errors))

    def test_additive_integration_upgrade_matches_canonical_and_rejects_backfills(self):
        upgrade = (Path(__file__).resolve().parent.parent / "control-plane/migrations/003_platform_integration.sql").read_text()
        self.assertEqual(check_integration_upgrade(self.schema, upgrade), [])
        for extra in ("DELETE FROM users;", "DROP TABLE api_keys;", "CREATE TABLE archive (id bigint);", "UPDATE users SET role = 'admin';"):
            with self.subTest(extra=extra):
                self.assertTrue(check_integration_upgrade(self.schema, upgrade + extra))
        self.assertTrue(check_integration_upgrade(self.schema, upgrade.replace("subject varchar(255)", "subject varchar(64)")))

    def test_rejects_loss_of_supply_reservations(self):
        errors = check_schema_text(self.schema.replace("CREATE TABLE IF NOT EXISTS supply_reservations", "CREATE TABLE IF NOT EXISTS removed_reservations"))
        self.assertTrue(any("missing core table: supply_reservations" in error for error in errors))

    def test_protocol_upgrade_is_additive_and_matches_canonical(self):
        upgrade = (Path(__file__).resolve().parent.parent / "control-plane/migrations/004_supply_exposed_protocols.sql").read_text()
        self.assertEqual(check_protocol_upgrade(self.schema, upgrade), [])
        self.assertTrue(check_protocol_upgrade(self.schema, upgrade + "\nDROP TABLE users;"))
        self.assertTrue(check_protocol_upgrade(self.schema.replace("exposed_protocols jsonb", "other_protocols jsonb"), upgrade))

    def test_reservation_upgrade_is_additive_and_matches_canonical(self):
        upgrade = (Path(__file__).resolve().parent.parent / "control-plane/migrations/005_supply_reservation_entry_protocol.sql").read_text()
        self.assertEqual(check_reservation_upgrade(self.schema, upgrade), [])
        self.assertTrue(check_reservation_upgrade(self.schema, upgrade + "\nDROP TABLE users;"))
        self.assertTrue(check_reservation_upgrade(self.schema.replace("entry_protocol varchar(64)", "other_protocol varchar(64)"), upgrade))

    def test_reservation_v2_upgrade_is_additive_and_matches_canonical(self):
        upgrade = (Path(__file__).resolve().parent.parent / "control-plane/migrations/006_supply_reservation_v2.sql").read_text()
        self.assertEqual(check_reservation_v2_upgrade(self.schema, upgrade), [])
        self.assertTrue(check_reservation_v2_upgrade(self.schema, upgrade + "\nDROP TABLE users;"))
        self.assertTrue(check_reservation_v2_upgrade(self.schema.replace("candidate_protocols jsonb", "other_protocols jsonb"), upgrade))

    def test_decisions_cache_upgrade_is_additive_and_matches_canonical(self):
        upgrade = (Path(__file__).resolve().parent.parent / "control-plane/migrations/007_decisions_cache_write.sql").read_text()
        self.assertEqual(check_decisions_cache_upgrade(self.schema, upgrade), [])
        self.assertTrue(check_decisions_cache_upgrade(self.schema, upgrade + "\nDROP TABLE users;"))
        self.assertTrue(check_decisions_cache_upgrade(self.schema.replace("cache_write_tokens   integer", "other_tokens   integer"), upgrade))

    def test_usage_review_upgrade_is_additive_and_matches_canonical(self):
        upgrade = (Path(__file__).resolve().parent.parent / "control-plane/migrations/008_supply_usage_review_facts.sql").read_text()
        self.assertEqual(check_usage_review_upgrade(self.schema, upgrade), [])
        self.assertTrue(check_usage_review_upgrade(self.schema, upgrade + "\nDROP TABLE users;"))
        self.assertTrue(check_usage_review_upgrade(self.schema.replace("reason varchar(100)", "reason varchar(20)"), upgrade))

    def test_decision_budget_upgrade_is_additive_and_matches_canonical(self):
        upgrade = (Path(__file__).resolve().parent.parent / "control-plane/migrations/009_decision_input_budget.sql").read_text()
        self.assertEqual(check_decision_budget_upgrade(self.schema, upgrade), [])
        self.assertTrue(check_decision_budget_upgrade(self.schema, upgrade + "\nDROP TABLE users;"))
        self.assertTrue(check_decision_budget_upgrade(self.schema.replace("max_billable_input_tokens bigint", "other_tokens bigint"), upgrade))
        self.assertTrue(check_decision_budget_upgrade(self.schema.replace("'gemini','typesafe'", "'gemini'"), upgrade))

    def test_upstream_review_upgrade_matches_canonical(self):
        upgrade = (Path(__file__).resolve().parent.parent / "control-plane/migrations/010_supply_upstream_request_review.sql").read_text()
        self.assertEqual(check_upstream_review_upgrade(self.schema, upgrade), [])
        self.assertTrue(check_upstream_review_upgrade(self.schema, upgrade + "\nDROP TABLE users;"))
        self.assertTrue(check_upstream_review_upgrade(self.schema.replace(",'supply_upstream_request_id_untrusted'", ""), upgrade))

    def test_text_cache_write_flat_upgrade_matches_canonical(self):
        upgrade = (Path(__file__).resolve().parent.parent / "control-plane/migrations/011_text_cache_write_flat.sql").read_text()
        self.assertEqual(check_text_cache_write_flat_upgrade(self.schema, upgrade), [])
        self.assertTrue(check_text_cache_write_flat_upgrade(self.schema, upgrade + "\nDROP TABLE users;"))
        self.assertTrue(check_text_cache_write_flat_upgrade(self.schema.replace("employee_cache_write_flat_price numeric(38,18)", "other_price numeric(38,18)"), upgrade))

    def test_text_cache_write_ttl_upgrade_matches_canonical(self):
        upgrade = (Path(__file__).resolve().parent.parent / "control-plane/migrations/012_text_cache_write_ttl.sql").read_text()
        self.assertEqual(check_text_cache_write_ttl_upgrade(self.schema, upgrade), [])
        self.assertTrue(check_text_cache_write_ttl_upgrade(self.schema, upgrade + "\nDROP TABLE users;"))
        self.assertTrue(check_text_cache_write_ttl_upgrade(self.schema.replace("employee_cache_write_12h_price numeric(38,18)", "other_price numeric(38,18)"), upgrade))
        self.assertTrue(check_text_cache_write_ttl_upgrade(self.schema.replace("'flat_total_v1', 'ttl_split_v1'", "'flat_total_v1'"), upgrade))


if __name__ == "__main__":
    unittest.main()
