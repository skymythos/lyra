//go:build integration

package data

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestObservabilityScopeRepoUsesExactProviderModelJoins(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("PLATFORM_TEST_POSTGRES_DSN is required")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("observability_scope_%d", time.Now().UnixNano())
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error })
	db, err := gorm.Open(postgres.Open(withSearchPath(t, dsn, schema)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`CREATE TABLE supply_providers (id bigint PRIMARY KEY)`,
		`CREATE TABLE supply_models (id bigint PRIMARY KEY, slug text NOT NULL)`,
		`CREATE TABLE supply_model_offers (id bigint PRIMARY KEY, model_id bigint NOT NULL, provider_id bigint NOT NULL)`,
		`INSERT INTO supply_providers (id) VALUES (21),(22),(31)`,
		`INSERT INTO supply_models (id,slug) VALUES (41,'supplier/a'),(42,'supplier/b'),(51,'other/c')`,
		`INSERT INTO supply_model_offers (id,model_id,provider_id) VALUES (61,41,21),(62,42,21),(63,42,22),(71,51,31)`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	repo := NewObservabilityScopeRepo(&Data{primary: db})
	got, err := repo.ListProviderModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ProviderID != 21 || len(got[0].ModelIDs) != 2 ||
		got[0].ModelIDs[0] != "supplier/a" || got[0].ModelIDs[1] != "supplier/b" ||
		got[1].ProviderID != 22 || len(got[1].ModelIDs) != 1 || got[1].ModelIDs[0] != "supplier/b" ||
		got[2].ProviderID != 31 || len(got[2].ModelIDs) != 1 || got[2].ModelIDs[0] != "other/c" {
		t.Fatalf("provider mappings = %#v", got)
	}
}
