package biz

import "testing"

func TestValidateExposedProtocols(t *testing.T) {
	for _, tc := range []struct {
		name      string
		protocols []string
		valid     bool
	}{
		{"unset", nil, true}, {"empty", []string{}, true},
		{"decisions", []string{"openai_decisions", "typesafe_systemone"}, true},
		{"unknown", []string{"unknown"}, false}, {"duplicate", []string{"openai_responses", "openai_responses"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if (validateExposedProtocols(tc.protocols) == nil) != tc.valid {
				t.Fatal("unexpected validation result")
			}
		})
	}
}
