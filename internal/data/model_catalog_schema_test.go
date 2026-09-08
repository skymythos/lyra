package data

import (
	"os"
	"strings"
	"testing"
)

func TestModelCatalogSchemaUsesFamilyOnly(t *testing.T) {
	schema, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	modelsBlock := between(string(schema), "CREATE TABLE IF NOT EXISTS models (", ");")
	if modelsBlock == "" {
		t.Fatal("models table not found in canonical schema")
	}
	if strings.Contains(modelsBlock, "vendor") {
		t.Fatalf("canonical models table still contains vendor:\n%s", modelsBlock)
	}

}

func between(value, start, end string) string {
	startAt := strings.Index(value, start)
	if startAt < 0 {
		return ""
	}
	value = value[startAt+len(start):]
	endAt := strings.Index(value, end)
	if endAt < 0 {
		return ""
	}
	return value[:endAt]
}
