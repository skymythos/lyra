//go:build integration

package data

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestSupplyExposedProtocolsPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("PLATFORM_TEST_POSTGRES_DSN is required")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("exposed_%d", time.Now().UnixNano())
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error })
	db, err := gorm.Open(postgres.Open(withSearchPath(t, dsn, schema)), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../../migrations/001_schema.sql", "../../migrations/004_supply_exposed_protocols.sql", "../../migrations/004_supply_exposed_protocols.sql"} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(string(raw)).Error; err != nil {
			t.Fatal(err)
		}
	}
	repo := NewSupplyRepo(&Data{primary: db, analytics: db}, configcrypt.New(strings.Repeat("11", 32)))
	ctx := context.Background()
	model, err := repo.UpsertModel(ctx, biz.SupplyModel{Slug: "test-model", DisplayName: "Test"})
	if err != nil || model.ExposedProtocols != nil {
		t.Fatalf("create: %+v %v", model, err)
	}
	model.ExposedProtocols = []string{}
	model, err = repo.UpsertModel(ctx, *model)
	if err != nil || model.ExposedProtocols == nil || len(model.ExposedProtocols) != 0 {
		t.Fatalf("empty: %+v %v", model, err)
	}
	model.ExposedProtocols = []string{"openai_decisions"}
	model, err = repo.UpsertModel(ctx, *model)
	if err != nil || len(model.ExposedProtocols) != 1 || model.ExposedProtocols[0] != "openai_decisions" {
		t.Fatalf("set: %+v %v", model, err)
	}
	model.ExposedProtocols = nil
	model, err = repo.UpsertModel(ctx, *model)
	if err != nil || len(model.ExposedProtocols) != 1 || model.ExposedProtocols[0] != "openai_decisions" {
		t.Fatalf("omitted: %+v %v", model, err)
	}
	model.ExposedProtocols = nil
	model.ExposedProtocolsSet = true
	model, err = repo.UpsertModel(ctx, *model)
	if err != nil || model.ExposedProtocols != nil {
		t.Fatalf("reset: %+v %v", model, err)
	}
	model.ExposedProtocols = []string{"openai_decisions"}
	model, err = repo.UpsertModel(ctx, *model)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO supply_providers(id,name,slug,protocol,base_url,base_urls,api_key_encrypted,enabled,available_balance) VALUES (1,'p','p','openai','https://example.com','{"openai":"https://example.com"}','key',true,1)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO supply_model_offers(id,model_id,provider_id,upstream_model,input_price,output_price,cached_input_price,protocols,weight,max_input_tokens,max_output_tokens,enabled) VALUES (1,?,1,'up',1,1,0,'["openai_chat_completions","openai_responses"]',1,1000,1000,true)`, model.ID).Error; err != nil {
		t.Fatal(err)
	}
	projection := func() map[string][]string {
		_, _, protocols, err := repo.(*supplyRepo).SupplyProjection(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return protocols
	}
	if len(projection()[model.Slug]) != 0 {
		t.Fatal("decision protocol must not expose an unimplemented path")
	}
	for _, tc := range []struct {
		raw  string
		want int
	}{{`NULL`, 2}, {`'[]'`, 0}, {`'["openai_responses"]'`, 1}} {
		if err := db.Exec(`UPDATE supply_models SET exposed_protocols=`+tc.raw+` WHERE id=?`, model.ID).Error; err != nil {
			t.Fatal(err)
		}
		if got := len(projection()[model.Slug]); got != tc.want {
			t.Fatalf("projection %s: %d", tc.raw, got)
		}
	}

	if err := db.Exec(`INSERT INTO users(id,email,email_normalized,password_hash,name,status,role) VALUES (1,'a@example.com','a@example.com','x','A','active','member')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO api_keys(id,scope_type,scope_id,name,secret_hash,secret_prefix,status,limits_anchor) VALUES (12,'user',1,'k','h','sk','active',now())`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE supply_models SET exposed_protocols='[]' WHERE id=?`, model.ID).Error; err != nil {
		t.Fatal(err)
	}
	_, err = repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 12, Model: model.Slug, Protocol: "openai_chat_completions", RequestID: "00000000-0000-0000-0000-000000000001"})
	if err == nil || apierr.From(err).Code != apierr.ModelProtocolUnsupported {
		t.Fatalf("reserve did not reject exposed protocol: %v", err)
	}

}
