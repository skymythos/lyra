package service

import (
	"testing"
	"time"
)

func TestAuditRangeAcceptsExactRFC3339Window(t *testing.T) {
	from, to, err := auditRange(
		"custom",
		"2026-07-24T02:48:24+08:00",
		"2026-07-25T02:48:24+08:00",
	)
	if err != nil {
		t.Fatalf("auditRange() error = %v", err)
	}
	if want := "2026-07-23T18:48:24Z"; from.Format(time.RFC3339) != want {
		t.Fatalf("from = %s, want %s", from.Format(time.RFC3339), want)
	}
	if want := "2026-07-24T18:48:24Z"; to.Format(time.RFC3339) != want {
		t.Fatalf("to = %s, want %s", to.Format(time.RFC3339), want)
	}
}

func TestAuditRangeRejectsInvalidCustomWindow(t *testing.T) {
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
			if _, _, err := auditRange("custom", tt.from, tt.to); err == nil {
				t.Fatal("auditRange() error = nil, want validation error")
			}
		})
	}
}
