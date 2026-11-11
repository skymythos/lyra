package service

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestParseExposedProtocolsPreservesOmittedNullAndEmpty(t *testing.T) {
	tests := []struct {
		name    string
		raw     json.RawMessage
		want    []string
		set     bool
		invalid bool
	}{
		{name: "omitted"},
		{name: "reset", raw: json.RawMessage(`null`), set: true},
		{name: "disabled", raw: json.RawMessage(`[]`), want: []string{}, set: true},
		{name: "explicit", raw: json.RawMessage(`["openai_responses"]`), want: []string{"openai_responses"}, set: true},
		{name: "invalid", raw: json.RawMessage(`{}`), invalid: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, set, err := parseExposedProtocols(tc.raw)
			if (err != nil) != tc.invalid || set != tc.set || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, set %v, err %v", got, set, err)
			}
		})
	}
}
