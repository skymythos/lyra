package data

import (
	"os"
	"strings"
	"testing"
)

func TestUsageDailyAggregateDayIndexSchemaContract(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	for _, fragment := range []string{
		"CREATE INDEX IF NOT EXISTS idx_uda_day_workspace_usage",
		"ON usage_daily_agg (day, workspace_id)",
		"INCLUDE (requests, input_tokens, output_tokens)",
	} {
		if !strings.Contains(sql, fragment) {
			t.Fatalf("canonical schema missing %q", fragment)
		}
	}
}
