package data

import (
	"os"
	"strings"
	"testing"
)

func TestUsageSettlementInvariantSchema(t *testing.T) {
	canonical, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(canonical)
	for _, required := range []string{
		"usage_settlement_keys",
		"PRIMARY KEY (api_key_id, request_id)",
		"enforce_usage_settlement_claim",
		"usage settlement ledger claim is required",
		"trg_enforce_usage_settlement_claim",
	} {
		if !strings.Contains(sql, required) {
			t.Fatalf("canonical schema does not contain %q", required)
		}
	}
}
