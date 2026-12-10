//go:build integration

package data

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/data/apikeycache"
	"github.com/google/uuid"
)

func TestSupplyDiscoveryProjectionAndMetadata(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	ctx := context.Background()
	statements := []string{
		`INSERT INTO supply_providers(id,name,slug,protocol,base_url,base_urls,api_key_encrypted,enabled,available_balance) VALUES
 (1,'good-a','good-a','openai','https://example.com','{"openai":"https://example.com"}','key',true,1),
 (2,'good-b','good-b','openai','https://example.com','{"openai":"https://example.com"}','key',true,1),
 (3,'disabled','disabled','openai','https://example.com','{"openai":"https://example.com"}','key',false,1),
 (4,'keyless','keyless','openai','https://example.com','{"openai":"https://example.com"}','',true,1),
 (5,'empty','empty','openai','https://example.com','{"openai":"https://example.com"}','key',true,0),
 (6,'mismatch','mismatch','anthropic','https://example.com','{"anthropic":"https://example.com"}','key',true,1),
 (7,'disabled-offer','disabled-offer','openai','https://example.com','{"openai":"https://example.com"}','key',true,1),
 (8,'legacy','legacy','openai','https://example.com','{"openai":"https://example.com"}','key',true,1),
 (9,'zero-protocol','zero-protocol','anthropic','https://example.com','{"anthropic":"https://example.com"}','key',true,1)`,
		`DO $$ DECLARE c record; BEGIN FOR c IN SELECT conname FROM pg_constraint WHERE conrelid = 'supply_providers'::regclass AND contype = 'c' AND pg_get_constraintdef(oid) LIKE '%base_urls%' LOOP EXECUTE format('ALTER TABLE supply_providers DROP CONSTRAINT %I', c.conname); END LOOP; END $$`,
		`UPDATE supply_providers SET base_url='', base_urls='{}' WHERE id=8`,
		`INSERT INTO supply_models(id,slug,display_name,context_window,manufacturer,employee_input_price,employee_output_price,employee_cached_input_price) VALUES
 (1,'visible','Visible',5000,'Supply',1.123456789012345678,2.123456789012345678,0),
 (2,'fallback','Fallback',0,'Supply',1,2,0), (3,'zero','Zero',0,'Supply',1,2,0),
 (4,'lyra/same','Lyra',0,'Supply',1,2,0), (5,'outside','Outside',0,'Supply',1,2,0),
 (6,'mismatch-only','Mismatch',0,'Supply',1,2,0), (7,'legacy-empty','Legacy',0,'Supply',1,2,0)`,
		`INSERT INTO supply_model_offers(id,model_id,provider_id,upstream_model,input_price,output_price,cached_input_price,protocols,weight,max_input_tokens,max_output_tokens,enabled) VALUES
 (1,1,1,'x',9,9,9,'["openai_chat_completions"]',1,1000,800,true),
 (2,1,2,'x',9,9,9,'["openai_chat_completions"]',1,900,700,true),
 (3,1,3,'x',9,9,9,'["openai_chat_completions"]',1,10,10,true),
 (4,1,4,'x',9,9,9,'["openai_chat_completions"]',1,11,11,true),
 (5,1,5,'x',9,9,9,'["openai_chat_completions"]',1,12,12,true),
 (6,1,6,'x',9,9,9,'["openai_chat_completions"]',1,13,13,true),
 (7,1,7,'x',9,9,9,'["openai_chat_completions"]',1,14,14,false),
 (8,2,1,'x',9,9,9,'["openai_chat_completions"]',1,600,400,true),
 (9,3,1,'x',9,9,9,'["openai_chat_completions"]',0,500,300,true),
 (10,4,1,'x',9,9,9,'["openai_chat_completions"]',1,100,100,true),
 (11,6,6,'x',9,9,9,'["openai_chat_completions"]',1,100,100,true),
 (12,7,8,'x',9,9,9,'[]',1,100,100,true),
 (13,1,9,'x',9,9,9,'["anthropic_messages"]',0,15,15,true)`,
	}
	for _, statement := range statements {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	projection := func() map[string][]string {
		enabled, slugs, protocols, err := port.(*supplyRepo).SupplyProjection(ctx)
		if err != nil || !enabled {
			t.Fatalf("projection: enabled=%v err=%v", enabled, err)
		}
		if len(slugs) != len(protocols) {
			t.Fatalf("slugs and protocols differ: %v / %v", slugs, protocols)
		}
		for _, slug := range slugs {
			if len(protocols[slug]) == 0 {
				t.Fatalf("slug without protocols: %q", slug)
			}
		}
		return protocols
	}
	inventory := projection()
	if _, ok := inventory["zero"]; ok {
		t.Fatal("zero-weight model visible")
	}
	if _, ok := inventory["outside"]; ok {
		t.Fatal("model without offers visible")
	}
	for _, slug := range []string{"mismatch-only", "legacy-empty"} {
		if _, ok := inventory[slug]; ok {
			t.Fatalf("model without a routable protocol visible: %s", slug)
		}
	}
	if !reflect.DeepEqual(inventory["visible"], []string{"openai_chat_completions"}) {
		t.Fatalf("protocols: %v", inventory)
	}
	lyra := apikeycache.ModelMetadata{OwnedBy: "Lyra", ContextWindow: 123}
	metadata := map[string]apikeycache.ModelMetadata{"visible": {OwnedBy: "Catalog", TimeZone: "UTC", UTCOffset: "+00:00", TimeRangePrices: []apikeycache.ModelTimeRangePrice{{Name: "catalog"}}}, "lyra/same": lyra}
	writer := &APIKeyCacheWriter{data: &Data{primary: db, analytics: db}}
	if err := writer.supplyModelMetadata(ctx, inventory, metadata); err != nil {
		t.Fatal(err)
	}
	got := metadata["visible"]
	if got.OwnedBy != "Supply" || got.ContextWindow != 5000 || got.MaxInputTokens != 900 || got.MaxOutputTokens != 700 {
		t.Fatalf("visible metadata: %+v", got)
	}
	if got := metadata["fallback"]; got.ContextWindow != 600 || got.MaxInputTokens != 600 || got.MaxOutputTokens != 400 {
		t.Fatalf("fallback metadata: %+v", got)
	}
	if !reflect.DeepEqual(metadata["lyra/same"], lyra) {
		t.Fatal("Lyra metadata overwritten")
	}
	if _, ok := metadata["outside"]; ok {
		t.Fatal("metadata leaked outside inventory")
	}
	if got.TimeZone != "" || got.UTCOffset != "" || len(got.TimeRangePrices) != 0 {
		t.Fatalf("catalog pricing schedule retained: %+v", got)
	}
	var prices map[string]json.RawMessage
	if err := json.Unmarshal(got.PricingHeadline, &prices); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"input_usd_per_1m": "1.123456789012345678", "output_usd_per_1m": "2.123456789012345678", "cached_input_usd_per_1m": "0", "effective_input_usd_per_1m": "1.123456789012345678", "effective_output_usd_per_1m": "2.123456789012345678", "effective_cached_input_usd_per_1m": "0"} {
		if string(prices[key]) != want {
			t.Fatalf("%s = %s, want %s", key, prices[key], want)
		}
	}
	var items []struct {
		ID    string          `json:"id"`
		Price json.RawMessage `json:"price"`
	}
	if err := json.Unmarshal(got.PriceItems, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("price items: %s", got.PriceItems)
	}
	expected := map[string]string{"input": "1.123456789012345678", "output": "2.123456789012345678", "cached_input": "0"}
	for _, item := range items {
		if string(item.Price) != expected[item.ID] {
			t.Fatalf("price item: %+v", item)
		}
		delete(expected, item.ID)
	}
	if len(expected) != 0 {
		t.Fatalf("missing price items: %v", expected)
	}
	if err := db.Exec(`UPDATE supply_model_offers SET weight = CASE WHEN id=9 THEN 1 ELSE 0 END WHERE id IN (1,2,9)`).Error; err != nil {
		t.Fatal(err)
	}
	inventory = projection()
	if _, ok := inventory["visible"]; ok {
		t.Fatal("model remained after eligible weights became zero")
	}
	if _, ok := inventory["zero"]; !ok {
		t.Fatal("model did not enter after weight became positive")
	}
	if err := db.Exec(`UPDATE supply_model_offers SET weight=1 WHERE id=13`).Error; err != nil {
		t.Fatal(err)
	}
	inventory = projection()
	if !reflect.DeepEqual(inventory["visible"], []string{"anthropic_messages"}) {
		t.Fatalf("restored protocol: %v", inventory)
	}
	refreshed := map[string]apikeycache.ModelMetadata{}
	if err := writer.supplyModelMetadata(ctx, inventory, refreshed); err != nil {
		t.Fatal(err)
	}
	if got := refreshed["visible"]; got.MaxInputTokens != 15 || got.MaxOutputTokens != 15 {
		t.Fatalf("restored limits: %+v", got)
	}
	if err := db.Exec(`UPDATE supply_model_offers SET weight=0 WHERE id=13`).Error; err != nil {
		t.Fatal(err)
	}
	inventory = projection()
	if _, ok := inventory["visible"]; ok {
		t.Fatal("model remained after restored offer disabled")
	}
}

func TestLyraAutoDiscoveryDropsFrozenRouterAfterNativeOfferChanges(t *testing.T) {
	db, _ := newGatewaySupplyCostIntegrationDB(t)
	ctx := context.Background()
	for _, statement := range []string{
		`INSERT INTO supply_providers(id,name,slug,protocol,base_url,base_urls,api_key_encrypted,enabled,available_balance) VALUES
 (1,'provider','provider','openai','https://example.com','{"openai":"https://example.com"}','key',true,1)`,
		`INSERT INTO supply_models(id,slug,display_name,exposed_protocols,employee_input_price,employee_output_price,employee_cached_input_price) VALUES
 (1,'router','Router','["openai_chat_completions"]',1,1,1),(2,'other','Other','["openai_chat_completions"]',1,1,1)`,
		`INSERT INTO supply_model_offers(id,model_id,provider_id,upstream_model,input_price,output_price,cached_input_price,protocols,weight,max_input_tokens,max_output_tokens,enabled) VALUES
 (1,1,1,'router',1,1,1,'["openai_chat_completions"]',1,4096,2048,true),
 (2,2,1,'other',1,1,1,'["openai_chat_completions"]',1,4096,2048,true)`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	repo := &lyraRepo{data: &Data{primary: db, analytics: db}}
	chat := biz.LyraProtocolChat
	model, err := repo.UpsertLyraModel(ctx, biz.LyraModel{
		Slug: "lyra/test-auto", Name: "Test Auto", Mode: "auto", Enabled: true,
		APIProtocols: []string{chat}, RouterModels: map[string]string{chat: "router"},
	})
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := repo.GetLyraModel(ctx, model.Slug)
	if err != nil {
		t.Fatal(err)
	}
	definitions, protocols, err := repo.EnabledLyraDefinitions(ctx)
	if err != nil || !reflect.DeepEqual(protocols[model.Slug], []string{chat}) || string(definitions[model.Slug]) != string(frozen.Definition) {
		t.Fatalf("initial discovery: protocols=%v definitions=%v err=%v", protocols, definitions, err)
	}
	if err := db.Exec(`UPDATE supply_model_offers SET protocols='["openai_responses"]' WHERE id=1`).Error; err != nil {
		t.Fatal(err)
	}
	available, err := repo.AvailableLyraCandidates(ctx)
	if err != nil || len(available[chat]) != 1 || available[chat][0].Model != "other" {
		t.Fatalf("native Chat candidates after offer update: %v err=%v", available, err)
	}
	definitions, protocols, err = repo.EnabledLyraDefinitions(ctx)
	if err != nil || len(definitions[model.Slug]) != 0 || len(protocols[model.Slug]) != 0 {
		t.Fatalf("conversion-only frozen router remained in discovery: protocols=%v definitions=%v err=%v", protocols, definitions, err)
	}
	stored, err := repo.GetLyraModel(ctx, model.Slug)
	if err != nil || string(stored.Definition) != string(frozen.Definition) {
		t.Fatalf("supply change rewrote the frozen definition: %v", err)
	}
}

func TestSupplyDiscoveryLegacyEmptyProtocolsMatchesRouting(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	encrypted, err := repo.crypt.Encrypt("legacy-secret")
	if err != nil {
		t.Fatal(err)
	}
	statements := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO supply_providers(id,name,slug,protocol,base_url,base_urls,api_key_encrypted,enabled,available_balance) VALUES (1,'legacy-multi','legacy-multi','openai','https://openai.example.com','{"openai":"https://openai.example.com","anthropic":"https://anthropic.example.com"}',?,true,1)`, []any{encrypted}},
		{`INSERT INTO supply_models(id,slug,display_name,employee_input_price,employee_output_price,employee_cached_input_price) VALUES (1,'legacy-multi','Legacy',1,1,0)`, nil},
		{`INSERT INTO supply_model_offers(id,model_id,provider_id,upstream_model,input_price,output_price,cached_input_price,protocols,weight,max_input_tokens,max_output_tokens,enabled) VALUES (1,1,1,'x',1,1,0,'[]',1,100,100,true)`, nil},
	}
	for _, statement := range statements {
		if err := db.Exec(statement.query, statement.args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	_, slugs, protocols, err := repo.SupplyProjection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"openai_chat_completions", "openai_responses", "openai_embeddings"}
	if !reflect.DeepEqual(slugs, []string{"legacy-multi"}) || !reflect.DeepEqual(protocols["legacy-multi"], want) {
		t.Fatalf("legacy projection: slugs=%v protocols=%v", slugs, protocols)
	}
	for _, protocol := range append(append([]string{}, want...), "anthropic_messages") {
		reservation, err := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 12, RequestID: uuid.NewString(), Model: "legacy-multi", Protocol: protocol})
		if protocol == "anthropic_messages" {
			if err == nil {
				t.Fatalf("unprojected protocol was routed: %+v", reservation)
			}
		} else if err != nil || reservation == nil || reservation.BaseURL != "https://openai.example.com" {
			t.Fatalf("projected protocol %s failed routing: %+v %v", protocol, reservation, err)
		}
	}
}
