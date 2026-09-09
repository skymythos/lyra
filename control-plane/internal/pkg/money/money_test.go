package money

import "testing"

func TestCentsToUSD(t *testing.T) {
	cases := map[int64]float64{
		0:     0,
		100:   1.0,
		21842: 218.42,
		-500:  -5.0,
	}
	for cents, want := range cases {
		if got := CentsToUSD(cents); got != want {
			t.Fatalf("CentsToUSD(%d) = %v, want %v", cents, got, want)
		}
	}
}
