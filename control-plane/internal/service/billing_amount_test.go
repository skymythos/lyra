package service

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

func TestTopupAmountCentsRequiresExactCentAmount(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    int64
		wantErr bool
	}{
		{name: "exact cents", raw: "10.01", want: 1001},
		{name: "integer", raw: "10", want: 1000},
		{name: "scientific exact", raw: "1e1", want: 1000},
		{name: "fractional cent", raw: "10.005", wantErr: true},
		{name: "negative", raw: "-1", wantErr: true},
		{name: "overflow", raw: "92233720368547758.08", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			value, err := money.ParseDecimal(tt.raw)
			if err != nil {
				t.Fatal(err)
			}
			got, err := topupAmountCents(&value)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("topupAmountCents(%s) error = nil", tt.raw)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("topupAmountCents(%s) = %d, %v; want %d", tt.raw, got, err, tt.want)
			}
		})
	}
	if _, err := topupAmountCents(nil); err == nil {
		t.Fatal("omitted amount must be rejected")
	}
}
