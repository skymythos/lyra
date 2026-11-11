package data

import "testing"

func TestDecodeExposedProtocolsDistinguishesUnsetAndEmpty(t *testing.T) {
	unset, err := decodeExposedProtocols(nil)
	if err != nil || unset != nil {
		t.Fatalf("unset: %#v, %v", unset, err)
	}
	empty, err := decodeExposedProtocols([]byte(`[]`))
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty: %#v, %v", empty, err)
	}
	if _, err := decodeExposedProtocols([]byte(`null`)); err == nil {
		t.Fatal("JSON null must not masquerade as SQL NULL")
	}
	if _, err := decodeExposedProtocols([]byte(`{}`)); err == nil {
		t.Fatal("expected invalid data error")
	}
}
