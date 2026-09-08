package data

import (
	"os"
	"strings"
	"testing"
)

func TestNotificationCadenceSchemaContract(t *testing.T) {
	raw, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	for _, fragment := range []string{
		"balance_alert_notification_interval_hours",
		"balance_alert_notification_max_count",
		"monthly_budget_notification_interval_hours",
		"monthly_budget_notification_max_count",
		"BETWEEN 1 AND 168",
		"BETWEEN 1 AND 30",
		"balance_alert_notification_states",
		"balance_alert_notification_issuances",
		"recent_legacy_rounds",
		"ON CONFLICT (workspace_id) DO NOTHING",
		"PRIMARY KEY (workspace_id, cycle_no, sequence)",
		"PRIMARY KEY (workspace_id, period_start, sequence)",
		"uk_notif_balance_alert_source_user",
	} {
		if !strings.Contains(sql, fragment) {
			t.Fatalf("canonical schema missing %q", fragment)
		}
	}
}
