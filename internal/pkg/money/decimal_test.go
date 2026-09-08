package money

import (
	"encoding/json"
	"testing"
)

func TestDecimalPreservesConfiguredDigits(t *testing.T) {
	value, err := ParseDecimal("123456789012345.123456")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := value.String(), "123456789012345.123456"; got != want {
		t.Fatalf("decimal = %q, want %q", got, want)
	}
}

func TestDecimalCanonicalizesScientificNotationExactly(t *testing.T) {
	value, err := ParseDecimal("5.0445e-2")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := value.String(), "0.050445"; got != want {
		t.Fatalf("decimal = %q, want %q", got, want)
	}
}

func TestDecimalJSONAcceptsNumberAndStringWithoutFloat(t *testing.T) {
	for _, input := range []string{`123456789012345.123456`, `"123456789012345.123456"`} {
		var value Decimal
		if err := json.Unmarshal([]byte(input), &value); err != nil {
			t.Fatalf("unmarshal %s: %v", input, err)
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := string(encoded), "123456789012345.123456"; got != want {
			t.Fatalf("encoded = %q, want %q", got, want)
		}
	}
}

func TestDecimalDatabaseRoundTripUsesExactText(t *testing.T) {
	var value Decimal
	if err := value.Scan([]byte("123456789012345.123456")); err != nil {
		t.Fatal(err)
	}
	stored, err := value.Value()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := stored, any("123456789012345.123456"); got != want {
		t.Fatalf("database value = %#v, want %#v", got, want)
	}
}

func TestDecimalRejectsAmbiguousOrUnboundedInput(t *testing.T) {
	for _, input := range []string{"1 2", "1e39", "NaN", "Infinity"} {
		if _, err := ParseDecimal(input); err == nil {
			t.Fatalf("ParseDecimal(%q) must fail", input)
		}
	}
}

func TestDecimalFitsPostgresNumericContract(t *testing.T) {
	tests := []struct {
		raw       string
		precision int
		scale     int
		want      bool
	}{
		{raw: "0.1234", precision: 4, scale: 4, want: true},
		{raw: "999.99", precision: 5, scale: 2, want: true},
		{raw: "1000", precision: 5, scale: 2, want: false},
		{raw: "0.001", precision: 5, scale: 2, want: false},
	}
	for _, tt := range tests {
		value, err := ParseDecimal(tt.raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := value.FitsNumeric(tt.precision, tt.scale); got != tt.want {
			t.Fatalf("%s FitsNumeric(%d,%d) = %v, want %v", tt.raw, tt.precision, tt.scale, got, tt.want)
		}
	}
}
