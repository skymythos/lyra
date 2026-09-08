package data

import (
	"os"
	"strings"
	"testing"
)

func TestOrdinaryUsageToolFactsSchemaStaysAligned(t *testing.T) {
	raw, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "tool_facts") {
		t.Fatal("canonical schema does not define ordinary Usage tool_facts")
	}
}

func TestOrdinaryUsageToolBillingSchemaStaysAligned(t *testing.T) {
	raw, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{
		"tool_successful_calls", "tool_original_cost_usd", "tool_cost_usd",
		"tool_cost_usd_cents", "tool_billing_breakdown", "tool_billing_status",
		"tool_billing_settled_at", "settled','not_applicable",
	} {
		if !strings.Contains(string(raw), required) {
			t.Errorf("canonical schema missing %s", required)
		}
	}
}

func TestUsageDeliveryStatusSchemaStaysAligned(t *testing.T) {
	raw, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{
		"usage_report_schema_version", "resource_status", "delivery_status",
		"cancelled_by_client", "ck_pur_v2_status_contract", "CREATE TABLE IF NOT EXISTS enterprise_usage_records\n  (LIKE personal_usage_records INCLUDING ALL)",
	} {
		if !strings.Contains(string(raw), required) {
			t.Errorf("canonical schema missing %s", required)
		}
	}
}

func TestUsageV3DeferredToolBillingSchemaStaysAligned(t *testing.T) {
	raw, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"tool_pricing_snapshot", "waiting_bill','settled','not_applicable", "usage_report_schema_version IN (2,3)", "v3_tool_billing_contract"} {
		if !strings.Contains(string(raw), required) {
			t.Errorf("canonical schema missing %s", required)
		}
	}
}
