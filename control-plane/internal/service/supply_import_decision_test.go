package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/gin-gonic/gin"
)

func TestParseSupplyImportEntriesPreservesDecisionFields(t *testing.T) {
	var models []supplyImportModelRequest
	if err := json.Unmarshal([]byte(`[
		{"model_slug":"missing","upstream_model":"m","input_price":"1","output_price":"0","cached_input_price":"0","max_input_tokens":100,"max_output_tokens":1},
		{"model_slug":"unknown","upstream_model":"m","input_price":"1","output_price":"0","cached_input_price":"0","cache_write_price":null,"max_billable_input_tokens":0,"max_input_tokens":100,"max_output_tokens":1},
		{"model_slug":"free","upstream_model":"m","input_price":"1","output_price":"0","cached_input_price":"0","cache_write_price":"0","max_billable_input_tokens":100,"max_input_tokens":100,"max_output_tokens":1}
	]`), &models); err != nil {
		t.Fatal(err)
	}
	entries, err := parseSupplyImportEntries(models)
	if err != nil || len(entries) != 3 {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
	missing, unknown, free := entries[0].SupplyOffer, entries[1].SupplyOffer, entries[2].SupplyOffer
	if missing.CacheWritePriceSet || missing.CacheWritePrice != nil || missing.MaxBillableInputTokens != nil {
		t.Fatal("omitted decision fields lost their absent state")
	}
	if !unknown.CacheWritePriceSet || unknown.CacheWritePrice != nil || unknown.MaxBillableInputTokens == nil || *unknown.MaxBillableInputTokens != 0 {
		t.Fatal("null write price or explicit zero ceiling was collapsed")
	}
	if !free.CacheWritePriceSet || free.CacheWritePrice == nil || free.CacheWritePrice.String() != "0" ||
		free.MaxBillableInputTokens == nil || *free.MaxBillableInputTokens != 100 {
		t.Fatal("explicit zero write price or positive ceiling was lost")
	}
}

func TestParseSupplyImportEntriesPreservesCatalogProtocolSelection(t *testing.T) {
	var models []supplyImportModelRequest
	if err := json.Unmarshal([]byte(`[
		{"model_slug":"auto","upstream_model":"auto","input_price":"0","output_price":"0","cached_input_price":"0","from_catalog":true},
		{"model_slug":"empty","upstream_model":"empty","input_price":"0","output_price":"0","cached_input_price":"0","from_catalog":true,"protocols":[]},
		{"model_slug":"unknown","upstream_model":"unknown","input_price":"0","output_price":"0","cached_input_price":"0","from_catalog":true,"protocols":["openai_responses"],"unverified_protocols":["openai_responses"],"catalog_revision":"ignored"},
		{"model_slug":"manual","upstream_model":"manual","input_price":"0","output_price":"0","cached_input_price":"0"}
	]`), &models); err != nil {
		t.Fatal(err)
	}
	entries, err := parseSupplyImportEntries(models)
	if err != nil {
		t.Fatal(err)
	}
	if !entries[0].FromCatalog || entries[0].Protocols != nil || !entries[1].FromCatalog || entries[1].Protocols == nil ||
		len(entries[2].UnverifiedProtocols) != 1 || entries[2].UnverifiedProtocols[0] != "openai_responses" ||
		entries[2].CatalogRevision != "" || entries[3].FromCatalog {
		t.Fatalf("catalog fields changed during parse: %+v", entries)
	}
}

func TestParseSupplyImportEntriesRejectsInvalidWritePrice(t *testing.T) {
	for _, raw := range []string{`"-1"`, `"invalid"`, `1`} {
		var models []supplyImportModelRequest
		payload := `[{"upstream_model":"m","input_price":"1","output_price":"0","cached_input_price":"0","cache_write_price":` + raw + `}]`
		if err := json.Unmarshal([]byte(payload), &models); err != nil {
			t.Fatal(err)
		}
		if _, err := parseSupplyImportEntries(models); err == nil {
			t.Fatalf("invalid write price %s was accepted", raw)
		}
	}
}

func TestParseSupplyImportEntriesPreservesManualModelFields(t *testing.T) {
	var models []supplyImportModelRequest
	if err := json.Unmarshal([]byte(`[
		{"model_slug":"legacy","upstream_model":"m","input_price":"1","output_price":"2","cached_input_price":"0","max_input_tokens":100,"max_output_tokens":1},
		{"model_slug":"manual","upstream_model":"m","input_price":"1","output_price":"2","cached_input_price":"0","max_input_tokens":100,"max_output_tokens":1,"model_modalities":["text","image"],"employee_input_price":"0","employee_output_price":"3","employee_cached_input_price":"0","employee_cache_write_price":null},
		{"model_slug":"write","upstream_model":"m","input_price":"1","output_price":"2","cached_input_price":"0","max_input_tokens":100,"max_output_tokens":1,"employee_cache_write_price":"0"}
	]`), &models); err != nil {
		t.Fatal(err)
	}
	entries, err := parseSupplyImportEntries(models)
	if err != nil {
		t.Fatal(err)
	}
	if entries[0].ModelModalities != nil || entries[0].EmployeeInputPrice != nil || entries[0].EmployeeCacheWritePriceSet {
		t.Fatal("omitted model fields lost absence")
	}
	if len(entries[1].ModelModalities) != 2 || entries[1].EmployeeInputPrice == nil || entries[1].EmployeeInputPrice.String() != "0" ||
		entries[1].EmployeeOutputPrice == nil || entries[1].EmployeeOutputPrice.String() != "3" ||
		entries[1].EmployeeCachedInputPrice == nil || entries[1].EmployeeCachedInputPrice.String() != "0" ||
		!entries[1].EmployeeCacheWritePriceSet || entries[1].EmployeeCacheWritePrice != nil {
		t.Fatal("manual model fields changed during parse")
	}
	if !entries[2].EmployeeCacheWritePriceSet || entries[2].EmployeeCacheWritePrice == nil || entries[2].EmployeeCacheWritePrice.String() != "0" {
		t.Fatal("zero write price lost")
	}
	for _, field := range []string{"employee_input_price", "employee_output_price", "employee_cached_input_price"} {
		var invalid []supplyImportModelRequest
		payload := `[{"input_price":"1","output_price":"2","cached_input_price":"0","` + field + `":null}]`
		if err := json.Unmarshal([]byte(payload), &invalid); err != nil {
			t.Fatal(err)
		}
		if _, err := parseSupplyImportEntries(invalid); err == nil {
			t.Fatalf("%s null accepted", field)
		}
	}
}

func TestSupplyInnerFailPreservesProtocolRejection(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	supplyInnerFail(c, apierr.New(apierr.ModelProtocolUnsupported, "model protocol is not exposed"))
	var body struct {
		Code    apierr.Code
		Details struct{ Reason string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusForbidden || body.Code != apierr.ModelProtocolUnsupported || body.Details.Reason != "model_protocol_unsupported" {
		t.Fatalf("unexpected protocol rejection: %d %s", w.Code, w.Body)
	}
}
