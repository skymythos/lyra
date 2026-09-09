package data

import (
	"os"
	"strings"
	"testing"
)

func TestAdminPrincipalSchemaOwnsIndependentControlPlaneIdentity(t *testing.T) {
	schema, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(schema)
	for _, required := range []string{
		"email_normalized",
		"password_hash",
		"password_changed_at",
		"uk_admin_principals_email",
		"chk_admin_principals_email_normalized",
	} {
		if !strings.Contains(sql, required) {
			t.Fatalf("canonical schema is missing %q", required)
		}
	}

	adminBlock := between(sql, "CREATE TABLE IF NOT EXISTS admin_principals (", ");")
	for _, forbidden := range []string{"user_id", "REFERENCES users(id)"} {
		if strings.Contains(adminBlock, forbidden) {
			t.Fatalf("independent admin_principals still contains %q", forbidden)
		}
	}
}
