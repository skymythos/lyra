package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

func exactUSDCents(amount *money.Decimal, field string, requirePositive bool) (int64, error) {
	if amount == nil {
		return 0, fmt.Errorf("%s is required", field)
	}
	if amount.Sign() < 0 || (requirePositive && amount.Sign() == 0) {
		if requirePositive {
			return 0, fmt.Errorf("%s must be positive", field)
		}
		return 0, fmt.Errorf("%s must be non-negative", field)
	}
	if amount.Scale() > 2 {
		return 0, fmt.Errorf("%s must not contain fractional cents", field)
	}
	scaled := new(big.Rat).Mul(amount.Rat(), big.NewRat(100, 1))
	if !scaled.IsInt() || !scaled.Num().IsInt64() {
		return 0, fmt.Errorf("%s exceeds supported range", field)
	}
	return scaled.Num().Int64(), nil
}

func parseOptionalUSDCents(raw json.RawMessage, field string) (*int64, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	// Public limit inputs retain their JSON-number-only contract. Decimal's
	// quoted-string support is reserved for internal precision boundaries.
	if raw[0] == '"' {
		return nil, fmt.Errorf("%s must be a number or null", field)
	}
	var amount money.Decimal
	if err := json.Unmarshal(raw, &amount); err != nil {
		return nil, fmt.Errorf("%s must be a number or null", field)
	}
	cents, err := exactUSDCents(&amount, field, false)
	if err != nil {
		return nil, err
	}
	return &cents, nil
}

func parseRequiredUSDCents(raw json.RawMessage, field string, requirePositive bool) (int64, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) || raw[0] == '"' {
		return 0, fmt.Errorf("%s must be a number", field)
	}
	var amount money.Decimal
	if err := json.Unmarshal(raw, &amount); err != nil {
		return 0, fmt.Errorf("%s must be a number", field)
	}
	return exactUSDCents(&amount, field, requirePositive)
}
