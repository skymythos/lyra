package data

import (
	"os"
	"strings"
	"testing"
)

func TestCanonicalSchemaDoesNotCreateLegacyUsageRecords(t *testing.T) {
	raw, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "CREATE VIEW usage_records AS") {
		t.Fatal("canonical schema still creates retired usage_records view")
	}
}

func TestUsageAggregatorDoesNotReadLegacyUsageRecords(t *testing.T) {
	raw, err := os.ReadFile("usage_aggregator.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "FROM usage_records") {
		t.Fatal("usage aggregator still reads retired usage_records view")
	}
}
