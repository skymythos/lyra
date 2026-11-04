#!/usr/bin/env python3
"""Prepare or apply the additive Lyra schema upgrade to the Compose database."""
import argparse
from pathlib import Path
import re
import subprocess

ROOT = Path(__file__).resolve().parent.parent
SCHEMA = ROOT / "control-plane/migrations/001_schema.sql"
TABLES = ("lyra_models", "lyra_model_versions", "lyra_execution_reports")


def migration_sql(schema: str = None) -> str:
    schema = SCHEMA.read_text() if schema is None else schema
    statements = ["BEGIN;", "SELECT pg_advisory_xact_lock(hashtext('ai-gateway-lyra-schema-v1'));"]
    for name in TABLES:
        found = re.search(r"CREATE TABLE IF NOT EXISTS " + name + r" \([\s\S]*?\n\);", schema)
        if not found:
            raise RuntimeError("canonical Lyra table is missing: " + name)
        statements.append(found.group())
    for name in ("lyra_execution_id", "lyra_parent_request_id"):
        found = re.search(r"(?m)^  " + name + r"\s+([^\n,]+),?$", schema)
        if not found:
            raise RuntimeError("canonical usage association is missing: " + name)
        statements.append("ALTER TABLE usage_records ADD COLUMN IF NOT EXISTS " + name + " " + found.group(1).rstrip(",") + ";")
    indexes = re.findall(r"CREATE INDEX IF NOT EXISTS (?:idx_lyra_[a-z_]+|idx_ur_lyra_execution)\s+[\s\S]*?;", schema)
    if len(indexes) < 3:
        raise RuntimeError("canonical Lyra indexes are incomplete")
    statements.extend(indexes)
    statements.append("COMMIT;")
    return "\n".join(statements) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--apply", action="store_true", help="apply to the existing Compose PostgreSQL service")
    args = parser.parse_args()
    sql = migration_sql()
    if not args.apply:
        print(sql, end="")
        return
    subprocess.run(["docker", "compose", "--env-file", str(ROOT / ".env"), "-f", str(ROOT / "deploy/compose.yaml"),
                    "exec", "-T", "postgres", "psql", "-U", "controlplane", "-d", "controlplane", "-v", "ON_ERROR_STOP=1"],
                   input=sql, text=True, check=True)
    print("Lyra additive schema upgrade complete; existing records and settings retained.")


if __name__ == "__main__":
    main()
