#!/usr/bin/env python3
"""Exercise the explicit migration runner only against a new disposable database."""
import argparse
import sys
from pathlib import Path
import secrets
import subprocess
import tempfile
import time
import unittest

import yaml

ROOT = Path(__file__).resolve().parents[1]

# The previous release has no managed-identity exception in the creator trigger.
LEGACY_CREATOR_FUNCTION = """
CREATE OR REPLACE FUNCTION protect_platform_creator() RETURNS trigger AS $$
DECLARE creator_id bigint;
BEGIN
  SELECT creator_user_id INTO creator_id FROM platform_settings WHERE id = 1;
  IF OLD.id = creator_id THEN
    IF TG_OP = 'DELETE' THEN
      RAISE EXCEPTION 'platform creator cannot be deleted';
    END IF;
    IF NEW.id IS DISTINCT FROM OLD.id OR NEW.role <> 'admin' OR
       NEW.status <> 'active' OR NEW.access_status <> 'active' OR NEW.removed_at IS NOT NULL THEN
      RAISE EXCEPTION 'platform creator must remain active admin';
    END IF;
  END IF;
  IF TG_OP = 'DELETE' THEN RETURN OLD; ELSE RETURN NEW; END IF;
END;
$$ LANGUAGE plpgsql;
"""


def run(command, check=True, **kwargs):
    return subprocess.run(command, check=check, text=True, capture_output=True, **kwargs)


class MigrationRunnerTests(unittest.TestCase):
    configured_image = None

    @classmethod
    def setUpClass(cls):
        cls.name = "ai-gateway-migrations-" + secrets.token_hex(5)
        cls.image = cls.configured_image
        if not cls.image:
            cls.image = cls.name + ":test"
            run(["docker", "build", "-f", str(ROOT / "deploy/migrations.Dockerfile"), "-t", cls.image, str(ROOT)])
            cls.addClassCleanup(run, ["docker", "image", "rm", cls.image])
        else:
            run(["docker", "image", "inspect", cls.image])
        cls.label = "ai-gateway.migration-test=" + cls.name
        cls.volume = cls.name + "-dsn"
        run(["docker", "volume", "create", "--label", cls.label, cls.volume])
        cls.addClassCleanup(run, ["docker", "volume", "rm", cls.volume])
        with tempfile.TemporaryDirectory() as directory:
            dsn = Path(directory) / "postgres-dsn"
            dsn.write_text("postgresql://postgres@127.0.0.1/review\n")
            dsn.chmod(0o600)
            install_dsn = (
                "cp /fixture/postgres-dsn /destination/postgres-dsn; "
                "chgrp 70 /destination/postgres-dsn; chmod 0440 /destination/postgres-dsn"
            )
            run(["docker", "run", "--rm", "--user", "0:0",
                 "-v", str(dsn) + ":/fixture/postgres-dsn:ro", "-v", cls.volume + ":/destination",
                 "--entrypoint", "sh", "postgres:16-alpine", "-ec", install_dsn])
        run(["docker", "run", "-d", "--name", cls.name, "--label", cls.label,
             "-e", "POSTGRES_HOST_AUTH_METHOD=trust", "-e", "POSTGRES_DB=review",
             "postgres:16-alpine"])
        cls.addClassCleanup(cls.cleanup)
        for _ in range(120):
            if cls.sql("SELECT 1", check=False).returncode == 0:
                return
            time.sleep(0.25)
        raise RuntimeError("disposable PostgreSQL did not become ready")

    @classmethod
    def cleanup(cls):
        label = run(["docker", "inspect", "-f", '{{index .Config.Labels "ai-gateway.migration-test"}}', cls.name]).stdout.strip()
        if label != cls.name:
            raise RuntimeError("refusing to delete an unrelated container")
        run(["docker", "rm", "-f", cls.name])

    @classmethod
    def sql(cls, statement, check=True):
        return run(["docker", "exec", cls.name, "psql", "-X", "-U", "postgres", "-d", "review",
                    "-v", "ON_ERROR_STOP=1", "-Atc", statement], check=check)

    def migrate(self, mode):
        return run(["docker", "run", "--rm", "--network", "container:" + self.name,
                    "-v", self.volume + ":/run/secrets/lyra:ro", self.image, mode], check=False)

    def test_initialize_upgrade_and_data_retention(self):
        empty_upgrade = self.migrate("upgrade")
        self.assertNotEqual(empty_upgrade.returncode, 0)
        self.assertIn("existing users table", empty_upgrade.stderr)
        initial = self.migrate("initialize")
        self.assertEqual(initial.returncode, 0, initial.stderr)
        function_sql = "SELECT pg_get_functiondef('protect_platform_creator()'::regprocedure)"
        canonical_function = self.sql(function_sql).stdout
        self.sql(LEGACY_CREATOR_FUNCTION)
        self.assertNotEqual(self.sql(function_sql).stdout, canonical_function)
        # Reproduce the previous schema, then retain actual account and credential rows.
        self.sql("DROP TABLE IF EXISTS platform_identities, integration_projects")
        self.sql("DROP TABLE IF EXISTS supply_usage_review_facts")
        for table, prefixes in (("supply_models", ("employee_",)), ("supply_model_offers", ("",)),
                                ("supply_reservations", ("", "employee_"))):
            for prefix in prefixes:
                for ttl in ("5m", "1h", "30m", "12h"):
                    self.sql(f"ALTER TABLE {table} DROP COLUMN {prefix}cache_write_{ttl}_price")
        self.sql("ALTER TABLE usage_records DROP COLUMN cache_write_30m_tokens, DROP COLUMN cache_write_12h_tokens")
        self.sql("ALTER TABLE supply_models DROP COLUMN exposed_protocols")
        self.sql("ALTER TABLE supply_models DROP COLUMN employee_cache_write_price")
        self.sql("ALTER TABLE supply_models DROP COLUMN employee_cache_write_flat_price")
        self.sql("ALTER TABLE supply_model_offers DROP COLUMN cache_write_price")
        self.sql("ALTER TABLE supply_model_offers DROP COLUMN cache_write_flat_price, DROP COLUMN cache_write_pricing_contract")
        self.sql("ALTER TABLE supply_model_offers DROP COLUMN max_billable_input_tokens")
        self.sql("ALTER TABLE supply_providers DROP CONSTRAINT supply_providers_protocol_check, ADD CONSTRAINT supply_providers_protocol_check CHECK (protocol IN ('openai','anthropic','gemini'))")
        self.sql("ALTER TABLE supply_providers DROP CONSTRAINT supply_providers_base_urls_check, ADD CONSTRAINT supply_providers_base_urls_check CHECK (jsonb_typeof(base_urls) = 'object' AND base_urls - ARRAY['openai','anthropic','gemini']::text[] = '{}'::jsonb)")
        self.sql("ALTER TABLE supply_reservations DROP COLUMN employee_cache_write_price, DROP COLUMN cache_write_price")
        self.sql("ALTER TABLE supply_reservations DROP COLUMN cache_write_flat_price, DROP COLUMN employee_cache_write_flat_price, DROP COLUMN cache_write_pricing_contract")
        self.sql("ALTER TABLE usage_records DROP COLUMN cache_write_tokens")
        self.sql("ALTER TABLE supply_reservations DROP CONSTRAINT supply_reservations_decision_output_check, DROP CONSTRAINT supply_reservations_v2_contract, DROP COLUMN contract_version, DROP COLUMN candidate_protocols, DROP COLUMN request_contract, DROP COLUMN upstream_protocol, DROP COLUMN target_base_url, DROP COLUMN target_credential_digest")
        self.sql("ALTER TABLE supply_reservations DROP COLUMN entry_protocol")
        self.sql("INSERT INTO users(id,email,email_normalized,password_hash,name,role) VALUES (1,'admin@example.test','admin@example.test','test-only-hash','Existing administrator','admin')")
        self.sql("INSERT INTO platform_settings(id,creator_user_id,label) VALUES (1,1,'Existing platform')")
        self.sql("INSERT INTO api_keys(id,scope_type,scope_id,name,secret_hash,secret_prefix,secret_encrypted) VALUES (2,'user',1,'personal',repeat('a',64),'test-only','existing-ciphertext')")
        self.sql("CREATE TABLE migration_retention_probe(value text); INSERT INTO migration_retention_probe VALUES ('preserve-me')")
        snapshot_sql = "SELECT json_build_object('user',(SELECT row_to_json(u) FROM users u WHERE id=1),'key',(SELECT row_to_json(k) FROM api_keys k WHERE id=2),'platform',(SELECT row_to_json(p) FROM platform_settings p WHERE id=1))"
        before = self.sql(snapshot_sql).stdout.strip()
        refusal = self.migrate("initialize")
        self.assertNotEqual(refusal.returncode, 0)
        self.assertIn("nonempty database", refusal.stderr)
        for _ in range(2):
            result = self.migrate("upgrade")
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(self.sql("SELECT value FROM migration_retention_probe").stdout.strip(), "preserve-me")
            self.assertEqual(self.sql(snapshot_sql).stdout.strip(), before)
            self.assertEqual(self.sql("SELECT to_regclass('public.platform_identities') IS NOT NULL").stdout.strip(), "t")
            self.assertEqual(self.sql("SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='supply_models' AND column_name='exposed_protocols'").stdout.strip(), "1")
            self.assertEqual(self.sql("SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='supply_reservations' AND column_name='entry_protocol'").stdout.strip(), "1")
            self.assertEqual(self.sql("SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='supply_reservations' AND column_name='contract_version'").stdout.strip(), "1")
            self.assertEqual(self.sql("SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='usage_records' AND column_name='cache_write_tokens'").stdout.strip(), "1")
            self.assertEqual(self.sql("SELECT to_regclass('public.supply_usage_review_facts') IS NOT NULL").stdout.strip(), "t")
            self.assertEqual(self.sql("SELECT count(*) FROM pg_constraint WHERE conrelid='supply_usage_review_facts'::regclass AND conname='supply_usage_review_reason' AND pg_get_constraintdef(oid) LIKE '%supply_upstream_request_id_untrusted%'").stdout.strip(), "1")
            self.assertEqual(self.sql("SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='supply_model_offers' AND column_name='max_billable_input_tokens'").stdout.strip(), "1")
            self.assertEqual(self.sql("SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND ((table_name='supply_models' AND column_name='employee_cache_write_flat_price') OR (table_name='supply_model_offers' AND column_name IN ('cache_write_flat_price','cache_write_pricing_contract')) OR (table_name='supply_reservations' AND column_name IN ('cache_write_flat_price','employee_cache_write_flat_price','cache_write_pricing_contract')))").stdout.strip(), "6")
            self.assertEqual(self.sql("SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND ((table_name='supply_models' AND column_name LIKE 'employee_cache_write_%_price' AND column_name NOT IN ('employee_cache_write_flat_price')) OR (table_name='supply_model_offers' AND column_name LIKE 'cache_write_%_price' AND column_name NOT IN ('cache_write_flat_price')) OR (table_name='supply_reservations' AND (column_name LIKE 'cache_write_%_price' OR column_name LIKE 'employee_cache_write_%_price') AND column_name NOT IN ('cache_write_flat_price','employee_cache_write_flat_price')) OR (table_name='usage_records' AND column_name IN ('cache_write_30m_tokens','cache_write_12h_tokens')))").stdout.strip(), "18")
            self.assertEqual(self.sql("SELECT count(*) FROM pg_constraint WHERE conname IN ('supply_model_offers_cache_write_pricing_contract_check','supply_reservations_cache_write_pricing_contract_check') AND pg_get_constraintdef(oid) LIKE '%ttl_split_v1%'").stdout.strip(), "2")
            self.assertEqual(self.sql("SELECT count(*) FROM pg_constraint WHERE conrelid='supply_providers'::regclass AND conname IN ('supply_providers_base_urls_check','supply_providers_protocol_check') AND pg_get_constraintdef(oid) LIKE '%typesafe%'").stdout.strip(), "2")
            self.assertEqual(self.sql(function_sql).stdout, canonical_function)
        self.assert_creator_permissions()
        self.assertNotEqual(self.migrate("reset").returncode, 0)

    def assert_creator_permissions(self):
        for statement in ("DELETE FROM users WHERE id=1", "UPDATE users SET role='member' WHERE id=1",
                          "UPDATE users SET access_status='suspended' WHERE id=1"):
            self.assert_refused(statement, "platform creator")
        sync = "BEGIN; SELECT set_config('app.managed_identity_sync','1',true); "
        mutation = "UPDATE users SET role='member',access_status='suspended' WHERE id=1; "
        self.assert_refused(sync + mutation + "ROLLBACK", "platform creator")
        self.sql("INSERT INTO platform_identities(installation_id,external_id,issuer,subject,user_id) VALUES ('test','user-1','https://identity.example.test/oidc','user-1',1)")
        wrong_user = "BEGIN; SELECT set_config('app.managed_identity_sync','2',true); "
        self.assert_refused(wrong_user + mutation + "ROLLBACK", "platform creator")
        result = self.sql(sync + mutation + "SELECT role||':'||access_status FROM users WHERE id=1; ROLLBACK")
        self.assertIn("member:suspended", result.stdout)
        for statement in ("DELETE FROM users WHERE id=1", "UPDATE users SET status='closing' WHERE id=1",
                          "UPDATE users SET removed_at=now() WHERE id=1"):
            self.assert_refused(sync + statement + "; ROLLBACK", "platform creator")
        self.assertEqual(self.sql("SELECT role||':'||access_status FROM users WHERE id=1").stdout.strip(), "admin:active")

    def assert_refused(self, statement, reason):
        result = self.sql(statement, check=False)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(reason, result.stderr)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config", type=Path)
    args, remaining = parser.parse_known_args()
    if args.config is not None:
        try:
            options = yaml.safe_load(args.config.read_text()) or {}
            if not isinstance(options, dict):
                raise ValueError()
            image = options.get("migration_image")
            if image is not None and (not isinstance(image, str) or not image.strip() or image.startswith("-")):
                raise ValueError()
        except (OSError, ValueError, yaml.YAMLError):
            parser.error("Expected a YAML mapping with an optional migration_image reference")
        MigrationRunnerTests.configured_image = image
    unittest.main(argv=[sys.argv[0], *remaining])
