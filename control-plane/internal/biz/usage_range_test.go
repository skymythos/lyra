package biz

import (
	"testing"
	"time"
)

func TestResolveRangeAcceptsExactRFC3339CustomWindow(t *testing.T) {
	got, err := ResolveRange(
		"custom",
		"2026-07-24T02:48:24+08:00",
		"2026-07-25T02:48:24+08:00",
	)
	if err != nil {
		t.Fatalf("ResolveRange() error = %v", err)
	}
	if want := "2026-07-23T18:48:24Z"; got.From.Format(time.RFC3339) != want {
		t.Fatalf("From = %s, want %s", got.From.Format(time.RFC3339), want)
	}
	if want := "2026-07-24T18:48:24Z"; got.To.Format(time.RFC3339) != want {
		t.Fatalf("To = %s, want %s", got.To.Format(time.RFC3339), want)
	}
}

func TestResolveRangeNormalizesLegacyDateOnlyWindowToExclusiveUTCBoundary(t *testing.T) {
	got, err := ResolveRange("custom", "2026-07-01", "2026-07-02")
	if err != nil {
		t.Fatal(err)
	}
	if got.From.Format(time.RFC3339) != "2026-07-01T00:00:00Z" ||
		got.To.Format(time.RFC3339) != "2026-07-03T00:00:00Z" {
		t.Fatalf("range = [%s, %s)", got.From, got.To)
	}
}

func TestResolveRangeRejectsInvalidCustomWindows(t *testing.T) {
	tests := []struct {
		name string
		from string
		to   string
	}{
		{name: "reverse", from: "2026-07-02T00:00:00Z", to: "2026-07-01T00:00:00Z"},
		{name: "over thirty days", from: "2026-06-01T00:00:00Z", to: "2026-07-02T00:00:01Z"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ResolveRange("custom", tt.from, tt.to); err == nil {
				t.Fatal("ResolveRange() error = nil, want validation error")
			}
		})
	}
}
