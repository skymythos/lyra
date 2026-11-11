#!/bin/sh
# An explicit operator command, never an application startup migration.
set -eu
: "${PGDATABASE:?PGDATABASE must contain the PostgreSQL connection string}"
mode=${1:-}
case "$mode" in
  initialize) schema=/usr/share/ai-gateway/migrations/001_schema.sql ;;
  upgrade) schema=/usr/share/ai-gateway/migrations/003_platform_integration.sql ;;
  *) printf '%s\n' 'Usage: ai-gateway-migrate initialize|upgrade' >&2; exit 2 ;;
esac
test -f "$schema"
# Validation and migration share one session and advisory lock; shell tracing stays off.
{
  printf '%s\n' "SET lock_timeout = '30s';" 'SELECT pg_advisory_lock(1296122195, 1);'
  if [ "$mode" = initialize ]; then
    printf '%s\n' 'DO $$ BEGIN IF EXISTS (SELECT 1 FROM pg_tables WHERE schemaname = '\''public'\'') THEN RAISE EXCEPTION '\''Refusing to initialize a nonempty database'\''; END IF; END $$;'
  else
    printf '%s\n' 'DO $$ BEGIN IF to_regclass('\''public.users'\'') IS NULL THEN RAISE EXCEPTION '\''Refusing to upgrade without the existing users table'\''; END IF; END $$;'
  fi
  if [ "$mode" = initialize ]; then printf '%s\n' 'BEGIN;'; fi
  printf '\\i %s\n' "$schema"
  if [ "$mode" = upgrade ]; then
    printf '%s\n' '\i /usr/share/ai-gateway/migrations/004_supply_exposed_protocols.sql'
    printf '%s\n' '\i /usr/share/ai-gateway/migrations/005_supply_reservation_entry_protocol.sql'
    printf '%s\n' '\i /usr/share/ai-gateway/migrations/006_supply_reservation_v2.sql'
    printf '%s\n' '\i /usr/share/ai-gateway/migrations/007_decisions_cache_write.sql'
    printf '%s\n' '\i /usr/share/ai-gateway/migrations/008_supply_usage_review_facts.sql'
    printf '%s\n' '\i /usr/share/ai-gateway/migrations/009_decision_input_budget.sql'
    printf '%s\n' '\i /usr/share/ai-gateway/migrations/010_supply_upstream_request_review.sql'
    printf '%s\n' '\i /usr/share/ai-gateway/migrations/011_text_cache_write_flat.sql'
    printf '%s\n' '\i /usr/share/ai-gateway/migrations/012_text_cache_write_ttl.sql'
  fi
  if [ "$mode" = initialize ]; then printf '%s\n' 'COMMIT;'; fi
  printf '%s\n' 'SELECT pg_advisory_unlock(1296122195, 1);'
} | psql -X --set=ON_ERROR_STOP=1 --dbname="$PGDATABASE"
