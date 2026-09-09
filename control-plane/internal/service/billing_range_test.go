package service

import (
	"testing"
	"time"
)

func TestParseDateRangeNormalizesRFC3339InstantsToUTC(t *testing.T) {
	from, to, err := parseDateRange(
		"2026-07-25T08:15:30+08:00",
		"2026-07-25T09:15:30+08:00",
	)
	if err != nil {
		t.Fatal(err)
	}
	if from == nil || from.Format(time.RFC3339) != "2026-07-25T00:15:30Z" {
		t.Fatalf("from = %v", from)
	}
	if to == nil || to.Format(time.RFC3339) != "2026-07-25T01:15:30Z" {
		t.Fatalf("to = %v", to)
	}
}

func TestParseDateRangeKeepsLegacyDateAndPartialFilters(t *testing.T) {
	from, to, err := parseDateRange("2026-07-25", "2026-07-26")
	if err != nil {
		t.Fatal(err)
	}
	if from == nil || to == nil ||
		from.Format(time.RFC3339) != "2026-07-25T00:00:00Z" ||
		to.Format(time.RFC3339) != "2026-07-27T00:00:00Z" {
		t.Fatalf("range = %v..%v", from, to)
	}
	from, to, err = parseDateRange("2026-07-25T00:00:00Z", "")
	if err != nil || from == nil || to != nil {
		t.Fatalf("partial range = %v..%v, err=%v", from, to, err)
	}
}

func TestParseDateRangeRejectsInvalidAndInvertedRanges(t *testing.T) {
	for _, values := range [][2]string{
		{"bad", "2026-07-26"},
		{"2026-07-26T00:00:00Z", "2026-07-25T00:00:00Z"},
		{"2026-06-01T00:00:00Z", "2026-07-02T00:00:00Z"},
	} {
		if _, _, err := parseDateRange(values[0], values[1]); err == nil {
			t.Fatalf("range %q..%q unexpectedly accepted", values[0], values[1])
		}
	}
}
