package data

import (
	"os"
	"strings"
	"testing"
)

func TestMonthlyBudgetTimezoneStageSchemaContract(t *testing.T) {
	raw, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	for _, required := range []string{
		"stage_percent",
		"timezone varchar(64)",
		"range_start timestamptz",
		"range_end timestamptz",
		"stage_percent IN (80, 100)",
		"sequence BETWEEN 1 AND 30 OR sequence IN (80, 100)",
		"uk_monthly_budget_issuance_stage",
		"workspace_calendar_month",
	} {
		if !strings.Contains(sql, required) {
			t.Fatalf("canonical schema missing %q", required)
		}
	}
}
