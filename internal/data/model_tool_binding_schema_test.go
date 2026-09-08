package data

import (
	"os"
	"strings"
	"testing"
)

func TestModelToolBindingsStayAlignedAcrossSchemaSources(t *testing.T) {
	raw, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	source := string(raw)
	for _, required := range []string{
		"CREATE TABLE IF NOT EXISTS model_tool_bindings",
		"PRIMARY KEY (model_slug, tool_type)",
		"tool_type IN ('web_search')",
	} {
		if !strings.Contains(source, required) {
			t.Fatalf("canonical schema missing %q", required)
		}
	}
}
