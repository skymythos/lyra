"""Regression checks for the published database boundary."""

import unittest
from pathlib import Path

from check_schema import check_schema_text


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

    def test_rejects_loss_of_supply_reservations(self):
        errors = check_schema_text(self.schema.replace("CREATE TABLE IF NOT EXISTS supply_reservations", "CREATE TABLE IF NOT EXISTS removed_reservations"))
        self.assertTrue(any("missing core table: supply_reservations" in error for error in errors))


if __name__ == "__main__":
    unittest.main()
