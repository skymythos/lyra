package data

import (
	"os"
	"strings"
	"testing"
)

func TestWorkspaceDailySettlementCanonicalAndMigrationContracts(t *testing.T) {
	raw, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	for _, fragment := range []string{
		"CREATE TABLE IF NOT EXISTS workspace_daily_settlements",
		"UNIQUE (workspace_id, billing_day)",
		"usage_spend_usd       numeric(38,18) NOT NULL",
		"balance_after_usd     numeric(38,18) NOT NULL",
		"period_start < period_end",
	} {
		if !strings.Contains(sql, fragment) {
			t.Fatalf("canonical schema is missing %q", fragment)
		}
	}
	for _, fragment := range []string{
		"CREATE TABLE IF NOT EXISTS workspace_daily_settlement_projection_state",
		"history_started_at timestamptz NOT NULL",
		"CREATE TABLE IF NOT EXISTS wallet_balance_events",
		"delta_usd         numeric(38,18) NOT NULL",
		"balance_after_usd numeric(38,18) NOT NULL",
		"idx_wallet_balance_event_workspace_time",
	} {
		if !strings.Contains(sql, fragment) {
			t.Fatalf("canonical schema is missing %q", fragment)
		}
	}
}
