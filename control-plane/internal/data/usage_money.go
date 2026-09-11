package data

import "github.com/shopspring/decimal"

// decimalCents projects exact usage amounts into integer display cents.
func decimalCents(raw string) int64 {
	d, err := decimal.NewFromString(raw)
	if err != nil || d.IsZero() {
		return 0
	}
	return d.Mul(decimal.NewFromInt(100)).Ceil().IntPart()
}
