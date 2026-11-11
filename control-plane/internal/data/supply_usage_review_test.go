package data

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestScrubReviewUsagePreservesAllowlistedNulls(t *testing.T) {
	raw := json.RawMessage(`{"total_tokens":null,"input_tokens":null,"input_tokens_details":{"cached_tokens":null,"cache_write_tokens":null},"private":null,"account_id":"private-id"}`)
	clean, redacted, err := scrubReviewUsage(raw, true)
	if err != nil || redacted != 2 {
		t.Fatalf("scrubbed=%s redacted=%d err=%v", clean, redacted, err)
	}
	var usage map[string]any
	if err := json.Unmarshal(clean, &usage); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"total_tokens", "input_tokens"} {
		value, exists := usage[key]
		if !exists || value != nil {
			t.Fatalf("%s null was lost: %s", key, clean)
		}
	}
	details, ok := usage["input_tokens_details"].(map[string]any)
	if !ok {
		t.Fatalf("details lost: %s", clean)
	}
	for _, key := range []string{"cached_tokens", "cache_write_tokens"} {
		value, exists := details[key]
		if !exists || value != nil {
			t.Fatalf("%s null was lost: %s", key, clean)
		}
	}
	if _, exists := usage["private"]; exists {
		t.Fatalf("private null leaked: %s", clean)
	}
	if _, exists := usage["account_id"]; exists {
		t.Fatalf("private value leaked: %s", clean)
	}
	if _, exists := usage["output_tokens"]; exists {
		t.Fatalf("missing field materialized: %s", clean)
	}
	if _, _, err := scrubReviewUsage(json.RawMessage(`{"total_tokens":"`+strings.Repeat("1", maxReviewUsageBytes)+`"}`), true); err == nil {
		t.Fatal("oversized usage accepted")
	}
}
