package data

import (
	"os"
	"strings"
	"testing"
)

func TestExactCodingPlanCreditsSchema(t *testing.T) {
	content, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "credits_used_exact") ||
		!strings.Contains(string(content), "numeric(38,18)") {
		t.Fatal("canonical schema does not define exact coding-plan credits")
	}
}

func TestBillingSettlementInvariantSchema(t *testing.T) {
	canonical, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(canonical)
	if !strings.Contains(sql, "credits_charged      bigint") {
		t.Fatal("canonical schema does not define credits_charged as bigint")
	}
	for _, required := range []string{
		"usage_settlement_keys",
		"PRIMARY KEY (workspace_id, request_id)",
		"ck_subscriptions_credits_used_exact_nonnegative",
		"ck_wmd_discount_range",
		"enforce_usage_settlement_claim",
		"usage settlement ledger claim is required",
		"trg_enforce_personal_usage_settlement_claim",
		"trg_enforce_enterprise_usage_settlement_claim",
	} {
		if !strings.Contains(sql, required) {
			t.Fatalf("canonical schema does not contain %q", required)
		}
	}
}
