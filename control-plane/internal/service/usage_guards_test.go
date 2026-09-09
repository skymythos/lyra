package service

import (
	"encoding/json"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestParseMonthlyBudgetUpdateDistinguishesOmittedClearAndSet(t *testing.T) {
	tests := []struct {
		name      string
		raw       json.RawMessage
		wantSet   bool
		wantCents *int64
		wantErr   bool
	}{
		{name: "omitted"},
		{name: "clear", raw: json.RawMessage("null"), wantSet: true},
		{name: "set", raw: json.RawMessage("12.34"), wantSet: true, wantCents: int64Ptr(1234)},
		{name: "zero", raw: json.RawMessage("0"), wantErr: true},
		{name: "negative", raw: json.RawMessage("-1"), wantErr: true},
		{name: "too large", raw: json.RawMessage("1e20"), wantErr: true},
		{name: "wrong type", raw: json.RawMessage(`"10"`), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			set, cents, err := parseMonthlyBudgetUpdate(tt.raw)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if set != tt.wantSet {
				t.Fatalf("set = %v, want %v", set, tt.wantSet)
			}
			if !equalInt64Ptr(cents, tt.wantCents) {
				t.Fatalf("cents = %v, want %v", cents, tt.wantCents)
			}
		})
	}
}

func TestParseNotificationCadenceUpdateDistinguishesOmittedInheritedAndOverride(t *testing.T) {
	tests := []struct {
		name    string
		raw     json.RawMessage
		field   string
		max     int
		wantSet bool
		want    *int
		wantErr bool
	}{
		{name: "omitted", field: "interval", max: 168},
		{name: "inherit", raw: json.RawMessage("null"), field: "interval", max: 168, wantSet: true},
		{name: "minimum", raw: json.RawMessage("1"), field: "interval", max: 168, wantSet: true, want: intPtr(1)},
		{name: "maximum", raw: json.RawMessage("168"), field: "interval", max: 168, wantSet: true, want: intPtr(168)},
		{name: "zero", raw: json.RawMessage("0"), field: "interval", max: 168, wantErr: true},
		{name: "too high", raw: json.RawMessage("31"), field: "max_count", max: 30, wantErr: true},
		{name: "fraction", raw: json.RawMessage("1.5"), field: "interval", max: 168, wantErr: true},
		{name: "string", raw: json.RawMessage(`"24"`), field: "interval", max: 168, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			set, got, err := parseNotificationCadenceUpdate(tt.raw, tt.field, tt.max)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil && (set != tt.wantSet || !equalIntPtr(got, tt.want)) {
				t.Fatalf("set, value = %v, %v; want %v, %v", set, got, tt.wantSet, tt.want)
			}
		})
	}
}

func TestGuardsViewExposesFixedMonthlyBudgetStagesWithoutLegacyCadence(t *testing.T) {
	view := toGuardsView(&biz.GuardsReadResult{Guards: &biz.UsageGuards{
		BillingWindow: biz.WorkspaceCalendarMonth,
	}})
	stages, ok := view["monthly_budget_notification_stages"].([]int)
	if !ok || len(stages) != 2 || stages[0] != 80 || stages[1] != 100 {
		t.Fatalf("fixed stages = %#v", view["monthly_budget_notification_stages"])
	}
	for _, retired := range []string{
		"monthly_budget_notification_percent",
		"monthly_budget_notification_interval_hours",
		"monthly_budget_notification_max_count",
	} {
		if _, exists := view[retired]; exists {
			t.Fatalf("retired field %q remains public: %#v", retired, view)
		}
	}
}

func int64Ptr(v int64) *int64 { return &v }
func intPtr(v int) *int       { return &v }

func equalInt64Ptr(left, right *int64) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func equalIntPtr(left, right *int) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}
