package idcodec

import "testing"

func TestNewIsMonotonicAndUnique(t *testing.T) {
	seen := make(map[int64]struct{}, 10000)
	var prev int64
	for i := 0; i < 10000; i++ {
		id := New()
		if id <= 0 {
			t.Fatalf("New() returned non-positive id %d", id)
		}
		if _, dup := seen[id]; dup {
			t.Fatalf("New() produced duplicate id %d", id)
		}
		seen[id] = struct{}{}
		if id < prev {
			t.Fatalf("New() not monotonic: %d < %d", id, prev)
		}
		prev = id
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	cases := []struct {
		prefix string
		id     int64
	}{
		{PrefixUser, 1},
		{PrefixWorkspace, 123456789},
		{PrefixBillingExport, 987654321},
		{PrefixAPIKey, New()},
	}
	for _, c := range cases {
		enc := Encode(c.prefix, c.id)
		got, err := Decode(c.prefix, enc)
		if err != nil {
			t.Fatalf("Decode(%q) error = %v", enc, err)
		}
		if got != c.id {
			t.Fatalf("round-trip mismatch: %d -> %q -> %d", c.id, enc, got)
		}
	}
}

func TestDecodeRejectsWrongPrefix(t *testing.T) {
	enc := Encode(PrefixUser, 42)
	if _, err := Decode(PrefixWorkspace, enc); err == nil {
		t.Fatalf("Decode with wrong prefix should error, got nil for %q", enc)
	}
}

func TestDecodeRejectsMalformed(t *testing.T) {
	for _, bad := range []string{"", "nounderscore", "u_", "_123", "u_zzz!!"} {
		if _, err := Decode("", bad); err == nil {
			t.Fatalf("Decode(%q) should error", bad)
		}
	}
}
