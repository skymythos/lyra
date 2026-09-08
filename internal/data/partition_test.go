package data

import (
	"testing"
	"time"
)

func TestUsageDailyPartitionSpecsUseUTCDateForBothWorkspaceTables(t *testing.T) {
	now := time.Date(2026, 7, 24, 23, 30, 0, 0, time.FixedZone("UTC+8", 8*60*60))

	specs := usageDailyPartitionSpecs(now, 1)

	if len(specs) != 4 {
		t.Fatalf("len(specs) = %d, want 4", len(specs))
	}
	got := []string{specs[0].child, specs[1].child, specs[2].child, specs[3].child}
	want := []string{
		"personal_usage_records_20260724",
		"enterprise_usage_records_20260724",
		"personal_usage_records_20260725",
		"enterprise_usage_records_20260725",
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("child[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestUsagePartitionExpirationUsesIndependentDayRetention(t *testing.T) {
	now := time.Date(2026, 7, 24, 10, 0, 0, 0, time.UTC)

	if !usagePartitionExpired(time.Date(2026, 5, 24, 0, 0, 0, 0, time.UTC), now, 60) {
		t.Fatal("personal partition ending before the 60-day cutoff should expire")
	}
	if usagePartitionExpired(time.Date(2026, 5, 25, 0, 0, 0, 0, time.UTC), now, 60) {
		t.Fatal("personal partition at the 60-day cutoff should be retained")
	}
	if usagePartitionExpired(time.Date(2026, 1, 25, 0, 0, 0, 0, time.UTC), now, 180) {
		t.Fatal("enterprise partition at the 180-day cutoff should be retained")
	}
}
