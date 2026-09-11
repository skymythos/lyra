package biz

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/shopspring/decimal"
	"strings"
)

func jsonNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func opaqueBillingRequestID(value string) bool {
	return value != "" && len([]rune(value)) <= maxUpstreamRequestIDRunes && !strings.ContainsRune(value, '\x00')
}

func billingDecimal(raw string) (decimal.Decimal, error) {
	if !decimalText(raw) {
		return decimal.Zero, errors.New("decimal must be a non-empty canonical string")
	}
	d, err := decimal.NewFromString(raw)
	if err != nil || d.IsNegative() {
		return decimal.Zero, errors.New("decimal must be non-negative")
	}
	// PostgreSQL numeric(38,18) permits at most 20 integer digits and 18
	// fractional digits. A 38-digit integer therefore does not fit even though
	// its standalone precision is 38.
	if d.Exponent() < -18 || !d.LessThan(decimal.New(1, 20)) {
		return decimal.Zero, errors.New("decimal exceeds numeric(38,18)")
	}
	return d, nil
}

func decimalText(v string) bool {
	if v == "" || strings.TrimSpace(v) != v {
		return false
	}
	dot := false
	digits := 0
	for _, r := range v {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '.' && !dot:
			dot = true
		default:
			return false
		}
	}
	return digits > 0 && v[0] != '.' && v[len(v)-1] != '.'
}
