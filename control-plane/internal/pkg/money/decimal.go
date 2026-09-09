package money

import (
	"bytes"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"strconv"
	"strings"
)

// Decimal is an exact base-10 value used at financial input and persistence
// boundaries. Its zero value is numeric zero. The private representation keeps
// invalid decimal text from entering settlement through direct construction.
// JSON is emitted as a number to preserve existing API contracts.
type Decimal struct {
	text string
}

// ZeroDecimal returns exact numeric zero.
func ZeroDecimal() Decimal {
	return Decimal{}
}

// DecimalFromInt64 constructs an exact integer Decimal.
func DecimalFromInt64(value int64) Decimal {
	return Decimal{text: strconv.FormatInt(value, 10)}
}

// DecimalFromCoefficient constructs coefficient / 10^scale exactly.
func DecimalFromCoefficient(coefficient int64, scale uint8) Decimal {
	if coefficient == 0 {
		return ZeroDecimal()
	}
	denominator := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil)
	value, _ := DecimalFromRat(new(big.Rat).SetFrac(big.NewInt(coefficient), denominator))
	return value
}

// ParseDecimal parses a JSON-compatible decimal number without using float64.
func ParseDecimal(raw string) (Decimal, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Decimal{}, fmt.Errorf("decimal is empty")
	}
	if len(raw) > 128 {
		return Decimal{}, fmt.Errorf("decimal is too long")
	}
	if exponentAt := strings.LastIndexAny(raw, "eE"); exponentAt >= 0 {
		exponent, err := strconv.ParseInt(raw[exponentAt+1:], 10, 16)
		if err != nil || exponent < -38 || exponent > 38 {
			return Decimal{}, fmt.Errorf("decimal exponent is out of range")
		}
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return Decimal{}, fmt.Errorf("invalid decimal %q: %w", raw, err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return Decimal{}, fmt.Errorf("invalid decimal %q", raw)
	}
	number, ok := value.(json.Number)
	if !ok {
		return Decimal{}, fmt.Errorf("decimal must be a JSON number")
	}
	rat, ok := new(big.Rat).SetString(number.String())
	if !ok {
		return Decimal{}, fmt.Errorf("invalid decimal %q", raw)
	}
	text, ok := formatTerminatingDecimal(rat)
	if !ok {
		return Decimal{}, fmt.Errorf("decimal %q is not terminating", raw)
	}
	return Decimal{text: text}, nil
}

// String returns the canonical base-10 representation.
func (d Decimal) String() string {
	if d.text == "" {
		return "0"
	}
	return d.text
}

// Rat returns an independent exact rational representation.
func (d Decimal) Rat() *big.Rat {
	rat, ok := new(big.Rat).SetString(d.String())
	if !ok {
		return new(big.Rat)
	}
	return rat
}

// Float64 returns a lossy compatibility projection. It must not be used for
// settlement calculations.
func (d Decimal) Float64() float64 {
	value, _ := d.Rat().Float64()
	return value
}

// Sign reports whether d is negative, zero or positive.
func (d Decimal) Sign() int {
	return d.Rat().Sign()
}

// Cmp compares two exact decimals.
func (d Decimal) Cmp(other Decimal) int {
	return d.Rat().Cmp(other.Rat())
}

// MulInt64 multiplies an exact Decimal by an integer without rounding.
func (d Decimal) MulInt64(multiplier int64) Decimal {
	value, _ := DecimalFromRat(new(big.Rat).Mul(d.Rat(), big.NewRat(multiplier, 1)))
	return value
}

// DecimalFromRat converts a terminating rational value to an exact Decimal.
func DecimalFromRat(value *big.Rat) (Decimal, error) {
	text, ok := formatTerminatingDecimal(value)
	if !ok {
		return Decimal{}, fmt.Errorf("rational value has no finite decimal representation")
	}
	return Decimal{text: text}, nil
}

// Scale returns the number of base-10 fractional digits in canonical form.
func (d Decimal) Scale() int {
	text := d.String()
	if dot := strings.IndexByte(text, '.'); dot >= 0 {
		return len(text) - dot - 1
	}
	return 0
}

// FitsNumeric reports whether d can be represented by numeric(precision, scale).
func (d Decimal) FitsNumeric(precision, scale int) bool {
	if precision <= 0 || scale < 0 || scale > precision || d.Scale() > scale {
		return false
	}
	text := strings.TrimPrefix(d.String(), "-")
	if dot := strings.IndexByte(text, '.'); dot >= 0 {
		text = text[:dot]
	}
	integerDigits := len(strings.TrimLeft(text, "0"))
	return integerDigits <= precision-scale
}

// MarshalJSON keeps the wire representation numeric for backward
// compatibility while retaining every configured decimal digit.
func (d Decimal) MarshalJSON() ([]byte, error) {
	return []byte(d.String()), nil
}

// UnmarshalJSON accepts either a JSON number or a quoted decimal string. The
// string form is useful for callers whose JSON runtime cannot safely represent
// high-significance numeric literals.
func (d *Decimal) UnmarshalJSON(data []byte) error {
	if d == nil {
		return fmt.Errorf("cannot unmarshal decimal into nil receiver")
	}
	raw := strings.TrimSpace(string(data))
	if len(raw) > 0 && raw[0] == '"' {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		raw = text
	}
	value, err := ParseDecimal(raw)
	if err != nil {
		return err
	}
	*d = value
	return nil
}

// Value writes Decimal to PostgreSQL numeric columns as exact text.
func (d Decimal) Value() (driver.Value, error) {
	return d.String(), nil
}

// Scan reads PostgreSQL numeric values without converting through float64.
func (d *Decimal) Scan(src any) error {
	if d == nil {
		return fmt.Errorf("cannot scan decimal into nil receiver")
	}
	var raw string
	switch value := src.(type) {
	case string:
		raw = value
	case []byte:
		raw = string(bytes.Clone(value))
	case nil:
		return fmt.Errorf("cannot scan NULL decimal")
	default:
		return fmt.Errorf("unsupported decimal database type %T", src)
	}
	parsed, err := ParseDecimal(raw)
	if err != nil {
		return err
	}
	*d = parsed
	return nil
}

func formatTerminatingDecimal(value *big.Rat) (string, bool) {
	if value == nil || value.Sign() == 0 {
		return "0", true
	}
	denominator := new(big.Int).Set(value.Denom())
	two := big.NewInt(2)
	five := big.NewInt(5)
	remainder := new(big.Int)
	twos, fives := 0, 0
	for {
		remainder.Mod(denominator, two)
		if remainder.Sign() != 0 {
			break
		}
		denominator.Quo(denominator, two)
		twos++
	}
	for {
		remainder.Mod(denominator, five)
		if remainder.Sign() != 0 {
			break
		}
		denominator.Quo(denominator, five)
		fives++
	}
	if denominator.Cmp(big.NewInt(1)) != 0 {
		return "", false
	}
	scale := max(twos, fives)
	text := value.FloatString(scale)
	if strings.Contains(text, ".") {
		text = strings.TrimRight(strings.TrimRight(text, "0"), ".")
	}
	if text == "-0" {
		return "0", true
	}
	return text, true
}
