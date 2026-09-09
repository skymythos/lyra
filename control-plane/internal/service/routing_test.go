package service

import (
	"encoding/json"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/pagination"
)

func TestRoutingMetricsFreshnessReflectsPrometheusSource(t *testing.T) {
	if routingMetricsFreshness != "prometheus" {
		t.Fatalf("routing metrics freshness = %q, want prometheus", routingMetricsFreshness)
	}
}

func TestToPolicyViewIncludesBoundAPIKeyIDs(t *testing.T) {
	view := toPolicyView(&biz.RoutingPolicy{
		ID:             9,
		WorkspaceID:    100,
		AllowedModels:  []string{"gpt-4o"},
		FallbackMode:   biz.FallbackModeAuto,
		APIKeyScope:    biz.RoutingAPIKeyScopeSelected,
		Priority:       250,
		BoundAPIKeyIDs: []int64{101, 202},
	})
	if view.APIKeyScope != biz.RoutingAPIKeyScopeSelected || view.Priority != 250 {
		t.Fatalf("scope/priority = %q/%d", view.APIKeyScope, view.Priority)
	}

	want := []string{
		idcodec.Encode(idcodec.PrefixAPIKey, 101),
		idcodec.Encode(idcodec.PrefixAPIKey, 202),
	}
	if len(view.BoundAPIKeyIDs) != len(want) {
		t.Fatalf("bound api keys = %v, want %v", view.BoundAPIKeyIDs, want)
	}
	for index := range want {
		if view.BoundAPIKeyIDs[index] != want[index] {
			t.Fatalf("bound api keys = %v, want %v", view.BoundAPIKeyIDs, want)
		}
	}
}

func TestDecodeAPIKeyIDsDeduplicatesAndRejectsWrongPrefix(t *testing.T) {
	one := idcodec.Encode(idcodec.PrefixAPIKey, 101)
	ids, err := decodeAPIKeyIDs([]string{one, one})
	if err != nil || len(ids) != 1 || ids[0] != 101 {
		t.Fatalf("decode ids = (%v, %v)", ids, err)
	}
	if _, err := decodeAPIKeyIDs([]string{idcodec.Encode(idcodec.PrefixWorkspace, 101)}); err == nil {
		t.Fatal("wrong id prefix was accepted")
	}
}

func TestDecodeOptionalRoutingPolicyIDPreservesLegacyUnbind(t *testing.T) {
	id, err := decodeOptionalRoutingPolicyID("")
	if err != nil || id != 0 {
		t.Fatalf("legacy omitted policy id = (%d, %v), want (0, nil)", id, err)
	}

	encoded := idcodec.Encode(idcodec.PrefixRoutingRule, 42)
	id, err = decodeOptionalRoutingPolicyID(encoded)
	if err != nil || id != 42 {
		t.Fatalf("canonical policy id = (%d, %v), want (42, nil)", id, err)
	}
	if _, err := decodeOptionalRoutingPolicyID(idcodec.Encode(idcodec.PrefixAPIKey, 42)); err == nil {
		t.Fatal("wrong policy id prefix was accepted")
	}
}

func TestToPolicyViewExposesCanonicalFallbackChains(t *testing.T) {
	view := toPolicyView(&biz.RoutingPolicy{
		ID: 9, WorkspaceID: 100, AllowedModels: []string{"gpt-a"},
		FallbackMode:   biz.FallbackModeExplicit,
		FallbackChains: []biz.FallbackChain{{PrimaryModel: "gpt-a", FallbackModels: []string{"gpt-b"}}},
	})
	if len(view.FallbackChains) != 1 || view.FallbackChains[0].PrimaryModel != "gpt-a" || view.FallbackChains[0].FallbackModels[0] != "gpt-b" {
		t.Fatalf("fallback chains = %#v", view.FallbackChains)
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatalf("marshal view: %v", err)
	}
	var topLevel map[string]json.RawMessage
	if err := json.Unmarshal(raw, &topLevel); err != nil {
		t.Fatalf("decode view: %v", err)
	}
	if _, exists := topLevel["fallback_models"]; exists {
		t.Fatalf("policy view exposed legacy top-level field: %s", raw)
	}
	if _, exists := topLevel["fallback_chains"]; !exists {
		t.Fatalf("policy view omitted canonical field: %s", raw)
	}
}

func TestDecodeFallbackChainsInputPreservesFieldPresence(t *testing.T) {
	chains, present, err := decodeFallbackChainsInput(nil)
	if err != nil || present || chains != nil {
		t.Fatalf("omitted field = (%#v, %v, %v), want absent", chains, present, err)
	}
	chains, present, err = decodeFallbackChainsInput(json.RawMessage(`[]`))
	if err != nil || !present || len(chains) != 0 {
		t.Fatalf("empty canonical field = (%#v, %v, %v), want present empty", chains, present, err)
	}
	if _, present, err = decodeFallbackChainsInput(json.RawMessage(`null`)); err == nil || !present {
		t.Fatalf("null canonical field = (present %v, err %v), want present validation error", present, err)
	}
}

func TestRoutingListResponseKeepsLegacyShapeAndAddsExplicitPageMetadata(t *testing.T) {
	views := []policyView{{Name: "Production"}}
	legacy := routingListResponse(views, 3, pagination.Params{}, false).(map[string]any)
	if _, exists := legacy["total"]; exists {
		t.Fatalf("legacy response unexpectedly paginated: %#v", legacy)
	}
	if len(legacy["items"].([]policyView)) != 1 {
		t.Fatalf("legacy items = %#v", legacy["items"])
	}

	paged := routingListResponse(views, 3, pagination.Params{Page: 2, PageSize: 1}, true).(pagination.Page[policyView])
	if paged.Total != 3 || paged.Page != 2 || paged.PageSize != 1 || !paged.HasNext {
		t.Fatalf("paged response = %+v", paged)
	}
}
