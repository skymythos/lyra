package biz

import (
	"testing"
	"time"
)

func TestResolveWorkspaceMonthUsesLocalMonthAcrossUTCBoundary(t *testing.T) {
	now := time.Date(2026, 7, 31, 16, 30, 0, 0, time.UTC)
	shanghai, err := ResolveWorkspaceMonth(now, "Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	if shanghai.PeriodStart != time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC) ||
		shanghai.RangeStart != time.Date(2026, 7, 31, 16, 0, 0, 0, time.UTC) ||
		shanghai.RangeEnd != time.Date(2026, 8, 31, 16, 0, 0, 0, time.UTC) {
		t.Fatalf("Shanghai month = %+v", shanghai)
	}

	newYork, err := ResolveWorkspaceMonth(now, "America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	if newYork.PeriodStart != time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC) ||
		newYork.RangeStart != time.Date(2026, 7, 1, 4, 0, 0, 0, time.UTC) ||
		newYork.RangeEnd != time.Date(2026, 8, 1, 4, 0, 0, 0, time.UTC) {
		t.Fatalf("New York month = %+v", newYork)
	}
}

func TestResolveWorkspaceMonthHandlesDSTOffsetsAtBothBoundaries(t *testing.T) {
	march, err := ResolveWorkspaceMonth(
		time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC), "America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	if march.RangeStart != time.Date(2026, 3, 1, 5, 0, 0, 0, time.UTC) ||
		march.RangeEnd != time.Date(2026, 4, 1, 4, 0, 0, 0, time.UTC) {
		t.Fatalf("spring DST month = %+v", march)
	}

	november, err := ResolveWorkspaceMonth(
		time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC), "America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	if november.RangeStart != time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC) ||
		november.RangeEnd != time.Date(2026, 12, 1, 5, 0, 0, 0, time.UTC) {
		t.Fatalf("fall DST month = %+v", november)
	}
}

func TestResolveWorkspaceMonthTimezoneChangeKeepsCivilIdentityWithinMonth(t *testing.T) {
	now := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	shanghai, err := ResolveWorkspaceMonth(now, "Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	newYork, err := ResolveWorkspaceMonth(now, "America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	if shanghai.PeriodStart != newYork.PeriodStart {
		t.Fatalf("same civil month changed identity: %v vs %v", shanghai.PeriodStart, newYork.PeriodStart)
	}
	if shanghai.RangeStart == newYork.RangeStart || shanghai.RangeEnd == newYork.RangeEnd {
		t.Fatalf("timezone change did not immediately change boundaries: %+v vs %+v", shanghai, newYork)
	}
}
