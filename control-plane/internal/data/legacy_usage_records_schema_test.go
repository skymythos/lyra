package data

import (
	"os"
	"strings"
	"testing"
)

func TestCanonicalSchemaCreatesUnifiedUsageRecordsTable(t *testing.T) {
	raw, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "CREATE TABLE IF NOT EXISTS usage_records") {
		t.Fatal("canonical schema does not create unified usage_records table")
	}
}
