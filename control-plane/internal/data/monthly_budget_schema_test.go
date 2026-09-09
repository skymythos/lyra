package data

import (
	"os"
	"strings"
	"testing"
)

func TestMonthlyBudgetNotificationSchemaContract(t *testing.T) {
	schema, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(schema)
	required := []string{
		"monthly_budget_notification_percent",
		"BETWEEN 1 AND 100",
		"monthly_budget_threshold",
		"monthly_budget_notification_issuances",
		"WHERE processed_at IS NULL",
		"failed_at IS NULL",
		"next_attempt_at",
		"last_error",
		"uk_notif_monthly_budget_source_user",
	}
	for _, fragment := range required {
		if !strings.Contains(sql, fragment) {
			t.Fatalf("canonical schema missing %q", fragment)
		}
	}
}
