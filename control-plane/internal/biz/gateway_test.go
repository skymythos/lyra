package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

type gatewayTestRepo struct {
	enqueued []*OutboxEvent
	err      error
}

type gatewayKeyLookupStub struct{ key *APIKey }

func (s gatewayKeyLookupStub) LookupByID(context.Context, int64) (*APIKey, error) { return s.key, nil }

type gatewayCatalogStub struct {
	models map[string]*CatalogModel
	looked []string
}

func (s *gatewayCatalogStub) Get(_ context.Context, slug string) (*CatalogModel, error) {
	s.looked = append(s.looked, slug)
	if model := s.models[slug]; model != nil {
		return model, nil
	}
	return nil, apierr.New(apierr.ResourceNotFound, "model not found")
}

type gatewayDiscountStub struct {
	rules []DiscountRule
}

func (s gatewayDiscountStub) RulesForWorkspace(context.Context, int64) ([]DiscountRule, error) {
	return s.rules, nil
}

var _ GatewayRepo = (*gatewayTestRepo)(nil)

func (r *gatewayTestRepo) EnqueueUsage(_ context.Context, e *OutboxEvent) error {
	if r.err != nil {
		return r.err
	}
	r.enqueued = append(r.enqueued, e)
	return nil
}

func (r *gatewayTestRepo) EnqueueUsageBatch(_ context.Context, events []*OutboxEvent) ([]error, error) {
	if r.err != nil {
		return nil, r.err
	}
	r.enqueued = append(r.enqueued, events...)
	return make([]error, len(events)), nil
}

func newGatewayUC(repo *gatewayTestRepo) *GatewayUsecase {
	return NewGatewayUsecase(repo, nil, nil, nil, log.NewStdLogger(io.Discard))
}

func TestReportUsageEnqueuesPendingOfficialBillingFact(t *testing.T) {
	repo := &gatewayTestRepo{}
	uc := newGatewayUC(repo)
	const upstreamRequestID = "002012345678901234567"
	err := uc.ReportUsage(context.Background(), GatewayReportInput{
		RequestID: "11111111-1111-1111-1111-111111111111", WorkspaceID: 2,
		UpstreamRequestID: upstreamRequestID, OK: true, BillingType: "credit_balance",
		DiscountSnapshot: []DiscountRule{{TargetType: DiscountTargetAll, TargetKey: "*", DiscountOffPercent: money.DecimalFromInt64(50)}},
	})
	if err != nil {
		t.Fatalf("ReportUsage error = %v", err)
	}
	if len(repo.enqueued) != 1 {
		t.Fatalf("expected 1 outbox event, got %d", len(repo.enqueued))
	}
	var payload GatewayReportInput
	if err := json.Unmarshal(repo.enqueued[0].Payload, &payload); err != nil {
		t.Fatalf("payload not valid json: %v", err)
	}
	if payload.CostUsdCents != 0 || payload.OriginalCostUsdCents != nil || payload.Billing != nil {
		t.Fatalf("gateway must not price pending official usage: %+v", payload)
	}
	if payload.UpstreamRequestID != upstreamRequestID {
		t.Fatalf("payload upstream request id mismatch: %q", payload.UpstreamRequestID)
	}
	if repo.enqueued[0].Event != LegacyUsageReportedEvent {
		t.Fatalf("usage event = %q", repo.enqueued[0].Event)
	}
	if len(payload.DiscountSnapshot) != 1 || payload.DiscountSnapshot[0].DiscountOffPercent.String() != "50" {
		t.Fatalf("discount snapshot mismatch: %+v", payload.DiscountSnapshot)
	}
}

func TestReportUsageRequiresRequestID(t *testing.T) {
	uc := newGatewayUC(&gatewayTestRepo{})
	err := uc.ReportUsage(context.Background(), GatewayReportInput{WorkspaceID: 2})
	if apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("expected VALIDATION_FAILED for missing request_id")
	}
}

func TestReportUsageRejectsOversizedUpstreamRequestID(t *testing.T) {
	uc := newGatewayUC(&gatewayTestRepo{})
	err := uc.ReportUsage(context.Background(), GatewayReportInput{
		RequestID: "11111111-1111-1111-1111-111111111111", UpstreamRequestID: strings.Repeat("上", 600),
		WorkspaceID: 2, CostUSD: "0",
	})
	if apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("ReportUsage error = %v, want validation failure", err)
	}
}

func TestValidateUsageOutboxPayloadV2BillingFollowsResourceStatus(t *testing.T) {
	valid := &GatewayReportInput{
		RequestID:           "11111111-1111-1111-1111-111111111111",
		WorkspaceID:         2,
		BillingType:         "credit_balance",
		ReportSchemaVersion: 2,
		ResourceStatus:      "success",
		DeliveryStatus:      "cancelled_by_client",
		OK:                  true,
	}
	if err := ValidateUsageOutboxPayload(LegacyUsageReportedEvent, valid); err != nil {
		t.Fatalf("valid v2 report rejected: %v", err)
	}
	invalid := *valid
	invalid.OK = false
	if err := ValidateUsageOutboxPayload(LegacyUsageReportedEvent, &invalid); err == nil {
		t.Fatal("resource success with non-billable outcome must be rejected")
	}
}

func TestProcessUsageDefersPricingAndPersistsFallbackEffectiveModel(t *testing.T) {
	repo := &gatewayTestRepo{}
	primary := &CatalogModel{Slug: "gpt-primary", Family: "OpenAI", PriceItems: []byte(`[
		{"id":"input","price":1,"unit":"/1M"},
		{"id":"output","price":1,"unit":"/1M"}
	]`)}
	fallback := &CatalogModel{Slug: "gpt-fallback", Family: "OpenAI", PriceItems: []byte(`[
		{"id":"input","price":2,"unit":"/1M"},
		{"id":"output","price":8,"unit":"/1M"}
	]`)}
	catalog := &gatewayCatalogStub{models: map[string]*CatalogModel{
		"gpt-primary": primary, "gpt-fallback": fallback,
	}}
	uc := NewGatewayUsecase(
		repo,
		gatewayKeyLookupStub{key: &APIKey{WorkspaceID: 2, WorkspaceType: WorkspaceTypePersonal, BillingType: "credit_balance"}},
		catalog,
		gatewayDiscountStub{rules: []DiscountRule{
			{WorkspaceID: 2, TargetType: DiscountTargetModel, TargetKey: "gpt-primary", DiscountOffPercent: money.DecimalFromInt64(90)},
			{WorkspaceID: 2, TargetType: DiscountTargetModel, TargetKey: "gpt-fallback", DiscountOffPercent: money.DecimalFromInt64(50)},
		}},
		log.NewStdLogger(io.Discard),
	)
	stream := true
	result, err := uc.ProcessUsage(context.Background(), GatewayRawReport{
		SchemaVersion: 3, DeliveryStatus: "completed",
		APIKeyID: 1, RequestID: "21111111-1111-1111-1111-111111111111", UpstreamRequestID: "apigo:req-fallback", Model: "gpt-fallback",
		ResponseModel: "openai/gpt-fallback-202607", Family: "openai", Status: "success",
		ClientIP: "2001:0db8:0:0::1", IsStream: &stream, RequestPath: "/v1/responses",
		RouteTrace: json.RawMessage(`{
			"version":1,"policy_id":"42","policy_name":"Production fallback","policy_version":3,
			"fallback_mode":"explicit","requested_model":"gpt-primary","final_model":"gpt-fallback","model_rewritten":true,
			"steps":[
				{"sequence":1,"kind":"policy_match","outcome":"matched","reason_code":"fallback_mode_explicit"},
				{"sequence":2,"kind":"model_selection","outcome":"selected","model":"gpt-primary","reason_code":"fallback_mode_explicit"},
				{"sequence":3,"kind":"upstream_attempt","outcome":"failed","model":"gpt-primary","reason_code":"upstream_response_error"},
				{"sequence":4,"kind":"candidate_evaluation","outcome":"eligible","model":"gpt-fallback","reason_code":"protocol_compatible"},
				{"sequence":5,"kind":"model_selection","outcome":"selected","model":"gpt-fallback","reason_code":"fallback_mode_explicit"},
				{"sequence":6,"kind":"request_rewrite","outcome":"applied","model":"gpt-fallback","reason_code":"request_model_rewritten"},
				{"sequence":7,"kind":"upstream_attempt","outcome":"succeeded","model":"gpt-fallback","reason_code":"upstream_response_success"}
			]
		}`),
		Usage: map[string]any{
			"input_tokens":  float64(1_000_000),
			"output_tokens": float64(1_000_000),
			"vendor_extension": map[string]any{
				"native_counter": float64(321),
			},
		},
		ProviderUsage: json.RawMessage(`{
			"input_tokens":1000000,
			"output_tokens":1000000,
			"vendor_extension":{"native_counter":321},
			"provider_sequence":9007199254740993
		}`),
		ToolFacts: json.RawMessage(`{"version":1,"entries":[{"tool_type":"web_search","model_call_count":1,"provider_attempts":[{"provider":"aliyun_websearch","attempted_count":1,"succeeded_count":1,"provider_usage":[{"costCredits":1}]}]}]}`),
	})
	if err != nil || result.Settled || result.OriginalCostUSDCents != 0 || result.CostUSDCents != 0 || len(repo.enqueued) != 1 {
		t.Fatalf("result=%+v err=%v enqueued=%d", result, err, len(repo.enqueued))
	}
	if len(catalog.looked) != 1 || catalog.looked[0] != "gpt-fallback" {
		t.Fatalf("gateway report must attribute the final model through the catalog, lookups=%v", catalog.looked)
	}
	var payload GatewayReportInput
	if err := json.Unmarshal(repo.enqueued[0].Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload.ClientIP != "2001:db8::1" || payload.IsStream == nil || !*payload.IsStream || payload.RequestPath != "/v1/responses" {
		t.Fatalf("call metadata=%+v", payload)
	}
	if payload.Model != "gpt-fallback" || payload.RouteTrace == nil || payload.RouteTrace.PolicyID != "route_16" || !payload.RouteTrace.ModelRewritten || len(payload.RouteTrace.Steps) != 7 {
		t.Fatalf("routing trace=%+v", payload.RouteTrace)
	}
	var providerUsage map[string]any
	if err := json.Unmarshal(payload.ProviderUsage, &providerUsage); err != nil {
		t.Fatalf("provider usage is not an object: %s err=%v", payload.ProviderUsage, err)
	}
	if providerUsage["input_tokens"] != float64(1_000_000) {
		t.Fatalf("provider usage lost native fields: %+v", providerUsage)
	}
	details, ok := providerUsage["vendor_extension"].(map[string]any)
	if !ok || details["native_counter"] != float64(321) {
		t.Fatalf("provider usage lost nested native fields: %+v", providerUsage)
	}
	if !bytes.Contains(payload.ProviderUsage, []byte(`"provider_sequence":9007199254740993`)) {
		t.Fatalf("provider usage lost exact integer representation: %s", payload.ProviderUsage)
	}
	if !bytes.Contains(payload.ToolFacts, []byte(`"provider":"aliyun_websearch"`)) || !bytes.Contains(payload.ToolFacts, []byte(`"costCredits":1`)) {
		t.Fatalf("tool facts were not retained in the outbox payload: %s", payload.ToolFacts)
	}
	if !payload.IsFallback {
		t.Fatal("successful rewritten request must be marked as fallback")
	}
	if payload.Billing != nil || payload.CostUSD != "0" || payload.CostUsdCents != 0 || payload.OriginalCostUsdCents != nil || payload.ToolBillingStatus != "waiting_bill" || len(payload.ToolPricingSnapshot) == 0 {
		t.Fatalf("v3 gateway report must defer tool pricing until MQ: %+v", payload)
	}
	if len(payload.DiscountSnapshot) != 2 {
		t.Fatalf("discount snapshot=%+v, want request-time rules", payload.DiscountSnapshot)
	}
}

func TestProcessUsagePersistsCanonicalCatalogFamilyWhileParsingReportedDialect(t *testing.T) {
	repo := &gatewayTestRepo{}
	catalog := &gatewayCatalogStub{models: map[string]*CatalogModel{
		"glm-5.2": {Slug: "glm-5.2", Family: "Zhipu AI"},
	}}
	uc := NewGatewayUsecase(
		repo,
		gatewayKeyLookupStub{key: &APIKey{WorkspaceID: 2, WorkspaceType: WorkspaceTypePersonal, BillingType: "credit_balance"}},
		catalog,
		gatewayDiscountStub{},
		log.NewStdLogger(io.Discard),
	)

	_, err := uc.ProcessUsage(context.Background(), GatewayRawReport{
		APIKeyID: 1, RequestID: "31111111-1111-4111-8111-111111111111", UpstreamRequestID: "apigo:glm-anthropic-messages",
		Model: "glm-5.2", Family: "anthropic", Status: "success", RequestPath: "/v1/messages",
		Usage: map[string]any{
			"input_tokens":            float64(2),
			"output_tokens":           float64(233),
			"cache_read_input_tokens": float64(12),
		},
	})
	if err != nil || len(repo.enqueued) != 1 {
		t.Fatalf("ProcessUsage error=%v enqueued=%d", err, len(repo.enqueued))
	}
	var payload GatewayReportInput
	if err := json.Unmarshal(repo.enqueued[0].Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload.Family != "Zhipu AI" || payload.Vendor != "Zhipu AI" {
		t.Fatalf("catalog attribution family=%q vendor=%q, want Zhipu AI", payload.Family, payload.Vendor)
	}
	if payload.InputTokens != 2 || payload.OutputTokens != 233 || payload.CachedTokens != 12 {
		t.Fatalf("anthropic usage normalization = input:%d output:%d cached:%d", payload.InputTokens, payload.OutputTokens, payload.CachedTokens)
	}
	if len(catalog.looked) != 1 || catalog.looked[0] != "glm-5.2" {
		t.Fatalf("catalog lookups=%v, want [glm-5.2]", catalog.looked)
	}
}

func TestProcessUsageRejectsEffectiveModelTraceMismatch(t *testing.T) {
	repo := &gatewayTestRepo{}
	catalog := &gatewayCatalogStub{models: map[string]*CatalogModel{
		"gpt-primary": {
			Slug: "gpt-primary", Family: "OpenAI",
			PriceItems: []byte(`[{"id":"input","price":1,"unit":"/1M"}]`),
		},
		"gpt-fallback": {
			Slug: "gpt-fallback", Family: "OpenAI",
			PriceItems: []byte(`[{"id":"input","price":9,"unit":"/1M"}]`),
		},
	}}
	uc := NewGatewayUsecase(
		repo,
		gatewayKeyLookupStub{key: &APIKey{WorkspaceID: 2, WorkspaceType: WorkspaceTypePersonal, BillingType: "credit_balance"}},
		catalog,
		gatewayDiscountStub{},
		log.NewStdLogger(io.Discard),
	)
	_, err := uc.ProcessUsage(context.Background(), GatewayRawReport{
		APIKeyID: 1, RequestID: "req-model-mismatch", Model: "gpt-primary",
		ResponseModel: "gpt-fallback", Family: "openai", Status: "success",
		RouteTrace: json.RawMessage(`{
			"version":1,"policy_id":"42","policy_name":"Production fallback","policy_version":3,
			"fallback_mode":"explicit","requested_model":"gpt-primary","final_model":"gpt-fallback","model_rewritten":true,
			"steps":[
				{"sequence":1,"kind":"policy_match","outcome":"matched","reason_code":"fallback_mode_explicit"},
				{"sequence":2,"kind":"model_selection","outcome":"selected","model":"gpt-primary","reason_code":"fallback_mode_explicit"},
				{"sequence":3,"kind":"upstream_attempt","outcome":"failed","model":"gpt-primary","reason_code":"upstream_response_error"},
				{"sequence":4,"kind":"model_selection","outcome":"selected","model":"gpt-fallback","reason_code":"fallback_mode_explicit"},
				{"sequence":5,"kind":"request_rewrite","outcome":"applied","model":"gpt-fallback","reason_code":"request_model_rewritten"},
				{"sequence":6,"kind":"upstream_attempt","outcome":"succeeded","model":"gpt-fallback","reason_code":"upstream_response_success"}
			]
		}`),
		Usage: map[string]any{"input_tokens": float64(1_000_000)},
	})
	var reportErr *GatewayReportError
	if !errors.As(err, &reportErr) || reportErr.Code != "invalid_request" {
		t.Fatalf("error=%T %+v, want invalid_request", err, err)
	}
	if len(repo.enqueued) != 0 {
		t.Fatalf("enqueued=%d, want 0", len(repo.enqueued))
	}
}

func TestProcessUsageRejectsUnknownEffectiveModelEvenWhenResponseModelMatchesCatalog(t *testing.T) {
	repo := &gatewayTestRepo{}
	catalog := &gatewayCatalogStub{models: map[string]*CatalogModel{
		"gpt-primary": {
			Slug: "gpt-primary", Family: "OpenAI",
			PriceItems: []byte(`[{"id":"input","price":1,"unit":"/1M"}]`),
		},
	}}
	uc := NewGatewayUsecase(
		repo,
		gatewayKeyLookupStub{key: &APIKey{WorkspaceID: 2, WorkspaceType: WorkspaceTypePersonal, BillingType: "credit_balance"}},
		catalog,
		gatewayDiscountStub{},
		log.NewStdLogger(io.Discard),
	)
	_, err := uc.ProcessUsage(context.Background(), GatewayRawReport{
		APIKeyID: 1, RequestID: "11111111-1111-1111-1111-111111111112", UpstreamRequestID: "apigo:req-unknown", Model: "gpt-missing",
		ResponseModel: "gpt-primary", Family: "openai", Status: "success",
		Usage: map[string]any{"input_tokens": float64(1_000_000)},
	})
	if apierr.From(err).Code != apierr.ResourceNotFound {
		t.Fatalf("error=%v, want effective model not found", err)
	}
	if len(catalog.looked) != 1 || catalog.looked[0] != "gpt-missing" {
		t.Fatalf("lookups=%v, want [gpt-missing]", catalog.looked)
	}
	if len(repo.enqueued) != 0 {
		t.Fatalf("enqueued=%d, want 0 for unknown effective model", len(repo.enqueued))
	}
}

func TestProcessUsageRejectsEmptyEffectiveModel(t *testing.T) {
	uc := NewGatewayUsecase(
		&gatewayTestRepo{},
		gatewayKeyLookupStub{key: &APIKey{WorkspaceID: 2, WorkspaceType: WorkspaceTypePersonal}},
		&gatewayCatalogStub{},
		gatewayDiscountStub{},
		log.NewStdLogger(io.Discard),
	)
	_, err := uc.ProcessUsage(context.Background(), GatewayRawReport{
		APIKeyID: 1, RequestID: "req-empty-model", Family: "openai", Status: "success",
		Usage: map[string]any{"input_tokens": float64(1)},
	})
	var reportErr *GatewayReportError
	if !errors.As(err, &reportErr) || reportErr.Code != "invalid_request" {
		t.Fatalf("error=%T %+v, want invalid_request", err, err)
	}
}

func TestProcessUsageUsesReportedProviderDialectAndCatalogAttribution(t *testing.T) {
	repo := &gatewayTestRepo{}
	catalog := &gatewayCatalogStub{models: map[string]*CatalogModel{
		"third-party-fallback": {
			Slug: "third-party-fallback", Family: "DeepSeek",
			PriceItems: []byte(`[
				{"id":"input","price":2,"unit":"/1M"},
				{"id":"output","price":8,"unit":"/1M"}
			]`),
		},
	}}
	uc := NewGatewayUsecase(
		repo,
		gatewayKeyLookupStub{key: &APIKey{WorkspaceID: 2, WorkspaceType: WorkspaceTypePersonal, BillingType: "credit_balance"}},
		catalog,
		gatewayDiscountStub{},
		log.NewStdLogger(io.Discard),
	)
	result, err := uc.ProcessUsage(context.Background(), GatewayRawReport{
		APIKeyID: 1, RequestID: "22111111-1111-1111-1111-111111111111", UpstreamRequestID: "apigo:req-provider", Model: "third-party-fallback",
		ResponseModel: "deepseek-chat-202607", Family: "openai", Status: "success",
		Usage: map[string]any{
			"prompt_tokens":     float64(1_000_000),
			"completion_tokens": float64(1_000_000),
		},
	})
	if err != nil || result.Settled || result.CostUSDCents != 0 || len(repo.enqueued) != 1 {
		t.Fatalf("result=%+v err=%v enqueued=%d", result, err, len(repo.enqueued))
	}
	var payload GatewayReportInput
	if err := json.Unmarshal(repo.enqueued[0].Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload.Model != "third-party-fallback" || payload.Family != "DeepSeek" || payload.Vendor != "DeepSeek" {
		t.Fatalf("payload attribution=%+v", payload)
	}
	if len(catalog.looked) != 1 || catalog.looked[0] != "third-party-fallback" {
		t.Fatalf("catalog lookups=%v, want [third-party-fallback]", catalog.looked)
	}
}

func TestProcessUsageV3DefersWebSearchPricingUntilOfficialLLMBill(t *testing.T) {
	repo := &gatewayTestRepo{}
	uc := NewGatewayUsecase(
		repo,
		gatewayKeyLookupStub{key: &APIKey{WorkspaceID: 2, WorkspaceType: WorkspaceTypePersonal, BillingType: "credit_balance"}},
		&gatewayCatalogStub{models: map[string]*CatalogModel{"gpt-test": {Slug: "gpt-test", Family: "openai"}}},
		gatewayDiscountStub{},
		log.NewStdLogger(io.Discard),
	)
	result, err := uc.ProcessUsage(context.Background(), GatewayRawReport{
		SchemaVersion: 3, DeliveryStatus: "completed",
		APIKeyID: 1, RequestID: "23111111-1111-1111-1111-111111111111", UpstreamRequestID: "apigo:req-tool",
		Model: "gpt-test", Family: "openai", Status: "success",
		ToolFacts: json.RawMessage(`{"version":1,"entries":[{"tool_type":"web_search","model_call_count":2,"provider_attempts":[{"provider":"firecrawl","attempted_count":2,"succeeded_count":1}]}]}`),
	})
	if err != nil || result.Settled || result.CostUSD != "0" || result.CostUSDCents != 0 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	var payload GatewayReportInput
	if err := json.Unmarshal(repo.enqueued[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ReportSchemaVersion != 3 || payload.ToolBillingStatus != "waiting_bill" || payload.ToolSuccessfulCalls != 1 || payload.ToolCostUSD != "0" || payload.CostUSD != "0" || payload.Billing != nil || len(payload.ToolPricingSnapshot) == 0 {
		t.Fatalf("payload=%+v", payload)
	}
}

func TestValidateUsageOutboxPayloadV3WithoutToolsSurvivesJSONRoundTrip(t *testing.T) {
	in := GatewayReportInput{
		RequestID:           "23999999-9999-4999-8999-999999999999",
		ReportSchemaVersion: 3,
		ResourceStatus:      "success",
		DeliveryStatus:      "cancelled_by_client",
		UpstreamRequestID:   "apigo:req-no-tools",
		WorkspaceID:         2,
		BillingType:         "credit_balance",
		OK:                  true,
	}
	if err := ValidateUsageOutboxPayload(LegacyUsageReportedEvent, &in); err != nil {
		t.Fatalf("initial validation: %v", err)
	}
	payload, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var replayed GatewayReportInput
	if err := json.Unmarshal(payload, &replayed); err != nil {
		t.Fatal(err)
	}
	if err := ValidateUsageOutboxPayload(LegacyUsageReportedEvent, &replayed); err != nil {
		t.Fatalf("outbox round-trip validation: %v", err)
	}
	if replayed.ToolSuccessfulCalls != 0 || replayed.ToolBillingStatus != "not_applicable" || len(replayed.ToolPricingSnapshot) != 0 {
		t.Fatalf("no-tool billing state changed after round-trip: %+v", replayed)
	}
}

func TestProcessUsageV3KeepsSuccessfulWebSearchBillableWhenLLMFailed(t *testing.T) {
	repo := &gatewayTestRepo{}
	uc := NewGatewayUsecase(
		repo,
		gatewayKeyLookupStub{key: &APIKey{WorkspaceID: 2, WorkspaceType: WorkspaceTypePersonal, BillingType: "credit_balance"}},
		nil,
		nil,
		log.NewStdLogger(io.Discard),
	)
	result, err := uc.ProcessUsage(context.Background(), GatewayRawReport{
		SchemaVersion: 3, DeliveryStatus: "interrupted", APIKeyID: 1,
		RequestID: "23511111-1111-1111-1111-111111111111", UpstreamRequestID: "apigo:req-tool-only",
		Family: "openai", Status: "upstream_error",
		ToolFacts: json.RawMessage(`{"version":1,"entries":[{"tool_type":"web_search","model_call_count":1,"provider_attempts":[{"provider":"firecrawl","attempted_count":1,"succeeded_count":1}]}]}`),
	})
	if err != nil || result.Settled || len(repo.enqueued) != 1 {
		t.Fatalf("result=%+v err=%v enqueued=%d", result, err, len(repo.enqueued))
	}
	var payload GatewayReportInput
	if err := json.Unmarshal(repo.enqueued[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.OK || payload.ToolBillingStatus != "waiting_bill" || payload.ToolSuccessfulCalls != 1 || payload.CostUSD != "0" {
		t.Fatalf("tool-only pending payload=%+v", payload)
	}
}

func TestValidateUsageOutboxPayloadDerivesLegacyWebSearchCharge(t *testing.T) {
	in := GatewayReportInput{
		RequestID:   "24111111-1111-1111-1111-111111111111",
		WorkspaceID: 2,
		BillingType: "credit_balance",
		OK:          true,
		ToolFacts:   json.RawMessage(`{"version":1,"entries":[{"tool_type":"web_search","model_call_count":1,"provider_attempts":[{"provider":"firecrawl","attempted_count":1,"succeeded_count":1}]}]}`),
	}
	if err := ValidateUsageOutboxPayload(LegacyUsageReportedEvent, &in); err != nil {
		t.Fatal(err)
	}
	if in.ToolBillingStatus != "settled" || in.ToolSuccessfulCalls != 1 || in.ToolCostUSD != "0.01" || in.CostUSD != "0.01" || in.CostUsdCents != 1 || in.OriginalCostUsdCents == nil || *in.OriginalCostUsdCents != 1 || in.Billing == nil {
		t.Fatalf("legacy payload was not normalized: %+v", in)
	}
}

func TestValidateUsageOutboxPayloadRejectsMismatchedWebSearchCharge(t *testing.T) {
	in := GatewayReportInput{
		RequestID:           "25111111-1111-1111-1111-111111111111",
		WorkspaceID:         2,
		BillingType:         "credit_balance",
		OK:                  true,
		ToolFacts:           json.RawMessage(`{"version":1,"entries":[{"tool_type":"web_search","model_call_count":1,"provider_attempts":[{"provider":"firecrawl","attempted_count":1,"succeeded_count":1}]}]}`),
		ToolSuccessfulCalls: 2,
	}
	if err := ValidateUsageOutboxPayload(LegacyUsageReportedEvent, &in); err == nil {
		t.Fatal("mismatched legacy charge was accepted")
	}
}

func TestProcessUsageDoesNotClassifyInitialPolicyRewriteAsFallback(t *testing.T) {
	repo := &gatewayTestRepo{}
	catalog := &gatewayCatalogStub{models: map[string]*CatalogModel{
		"gpt-routed": {
			Slug: "gpt-routed", Family: "OpenAI",
			PriceItems: []byte(`[{"id":"input","price":1,"unit":"/1M"}]`),
		},
	}}
	uc := NewGatewayUsecase(
		repo,
		gatewayKeyLookupStub{key: &APIKey{WorkspaceID: 2, WorkspaceType: WorkspaceTypePersonal, BillingType: "credit_balance"}},
		catalog,
		gatewayDiscountStub{},
		log.NewStdLogger(io.Discard),
	)
	_, err := uc.ProcessUsage(context.Background(), GatewayRawReport{
		APIKeyID: 1, RequestID: "23111111-1111-1111-1111-111111111111", UpstreamRequestID: "apigo:req-routed", Model: "gpt-routed",
		Family: "openai", Status: "success",
		RouteTrace: json.RawMessage(`{
			"version":1,"policy_id":"42","policy_name":"Production routing","policy_version":3,
			"fallback_mode":"auto","requested_model":"gpt-requested","final_model":"gpt-routed","model_rewritten":true,
			"steps":[
				{"sequence":1,"kind":"policy_match","outcome":"matched","reason_code":"fallback_mode_auto"},
				{"sequence":2,"kind":"model_selection","outcome":"selected","model":"gpt-routed","reason_code":"fallback_mode_auto"},
				{"sequence":3,"kind":"request_rewrite","outcome":"applied","model":"gpt-routed","reason_code":"request_model_rewritten"},
				{"sequence":4,"kind":"upstream_attempt","outcome":"succeeded","model":"gpt-routed","reason_code":"upstream_response_success"}
			]
		}`),
		Usage: map[string]any{"input_tokens": float64(1_000_000)},
	})
	if err != nil || len(repo.enqueued) != 1 {
		t.Fatalf("err=%v enqueued=%d", err, len(repo.enqueued))
	}
	var payload GatewayReportInput
	if err := json.Unmarshal(repo.enqueued[0].Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload.IsFallback {
		t.Fatal("an initial policy rewrite without a failed upstream attempt is not fallback")
	}
}

func TestRoutingTraceUsedFallbackRequiresModelChangeAfterFailedAttempt(t *testing.T) {
	for _, tc := range []struct {
		name  string
		trace *RoutingTrace
		want  bool
	}{
		{
			name: "different final model",
			trace: &RoutingTrace{
				FinalModel: "model-b",
				Steps: []RoutingTraceStep{
					{Kind: "upstream_attempt", Outcome: "failed", Model: "model-a"},
					{Kind: "model_selection", Outcome: "selected", Model: "model-b"},
				},
			},
			want: true,
		},
		{
			name: "same model retry",
			trace: &RoutingTrace{
				FinalModel: "model-a",
				Steps: []RoutingTraceStep{
					{Kind: "upstream_attempt", Outcome: "failed", Model: "model-a"},
					{Kind: "model_selection", Outcome: "selected", Model: "model-a"},
				},
			},
			want: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.trace.usedFallback(); got != tc.want {
				t.Fatalf("usedFallback()=%v, want %v", got, tc.want)
			}
		})
	}
}

func TestProcessUsageRejectsOversizedProviderUsage(t *testing.T) {
	repo := &gatewayTestRepo{}
	model := &CatalogModel{Slug: "gpt-a", Family: "OpenAI", PriceItems: []byte(`[
		{"id":"input","price":2,"unit":"/1M"}
	]`)}
	uc := NewGatewayUsecase(
		repo,
		gatewayKeyLookupStub{key: &APIKey{WorkspaceID: 2, WorkspaceType: WorkspaceTypePersonal}},
		&gatewayCatalogStub{models: map[string]*CatalogModel{"gpt-a": model}},
		gatewayDiscountStub{},
		log.NewStdLogger(io.Discard),
	)
	_, err := uc.ProcessUsage(context.Background(), GatewayRawReport{
		APIKeyID: 1, RequestID: "req-oversized", Model: "gpt-a",
		Family: "openai", Status: "success",
		Usage: map[string]any{
			"input_tokens": float64(1),
		},
		ProviderUsage: json.RawMessage(`{"input_tokens":1,"native_blob":"` +
			strings.Repeat("x", maxProviderUsageBytes) + `"}`),
	})
	reportErr, ok := err.(*GatewayReportError)
	if !ok || reportErr.HTTPStatus != 400 || reportErr.Code != "invalid_request" {
		t.Fatalf("error=%T %+v, want invalid_request", err, err)
	}
	if len(repo.enqueued) != 0 {
		t.Fatalf("oversized provider usage must not be enqueued: %d", len(repo.enqueued))
	}
}

func TestCanonicalGatewayProviderUsageDistinguishesEmptyObjectFromNull(t *testing.T) {
	emptyObject, err := canonicalGatewayProviderUsage(json.RawMessage(`{}`), nil)
	if err != nil || string(emptyObject) != "{}" {
		t.Fatalf("empty object=%s err=%v, want {}", emptyObject, err)
	}
	nullValue, err := canonicalGatewayProviderUsage(json.RawMessage(`null`), nil)
	if err != nil || nullValue != nil {
		t.Fatalf("null=%s err=%v, want nil", nullValue, err)
	}
}

func TestCanonicalGatewayToolFactsPreservesExactProviderUsage(t *testing.T) {
	raw := json.RawMessage(`{
		"version":1,
		"entries":[{
			"tool_type":"web_search",
			"model_call_count":3,
			"provider_attempts":[{
				"provider":"aliyun_websearch",
				"attempted_count":3,
				"succeeded_count":2,
				"provider_usage":[{"costCredits":1.25},{"provider_sequence":9007199254740993}]
			}]
		}]
	}`)

	got, err := canonicalGatewayToolFacts(raw)
	if err != nil {
		t.Fatalf("canonicalGatewayToolFacts: %v", err)
	}
	if !bytes.Contains(got, []byte(`"provider_sequence":9007199254740993`)) {
		t.Fatalf("tool facts lost exact numeric usage: %s", got)
	}
	var facts gatewayToolFacts
	if err := json.Unmarshal(got, &facts); err != nil || len(facts.Entries) != 1 || facts.Entries[0].ModelCallCount != 3 {
		t.Fatalf("tool facts=%+v err=%v", facts, err)
	}
}

func TestCanonicalGatewayToolFactsV2PreservesPrivacySafeExecutions(t *testing.T) {
	raw := json.RawMessage(`{
		"version":2,
		"entries":[{
			"tool_type":"web_search",
			"model_call_count":2,
			"provider_attempts":[{
				"provider":"aliyun_websearch",
				"attempted_count":2,
				"succeeded_count":1
			}],
			"executions":[
				{"sequence":1,"status":"succeeded","started_at":"2026-08-30T02:00:00.000Z","duration_ms":328,"result_count":5},
				{"sequence":2,"status":"failed","started_at":"2026-08-30T02:00:00.328Z","duration_ms":412,"error_code":"provider_error"}
			]
		}]
	}`)

	got, err := canonicalGatewayToolFacts(raw)
	if err != nil {
		t.Fatalf("canonicalGatewayToolFacts: %v", err)
	}
	var facts gatewayToolFacts
	if err := json.Unmarshal(got, &facts); err != nil {
		t.Fatalf("decode canonical facts: %v", err)
	}
	executions := facts.Entries[0].Executions
	if facts.Version != 2 || len(executions) != 2 || executions[0].ResultCount == nil || *executions[0].ResultCount != 5 || executions[1].ErrorCode != "provider_error" {
		t.Fatalf("tool facts=%+v", facts)
	}
	if bytes.Contains(got, []byte(`"query"`)) || bytes.Contains(got, []byte(`"results"`)) {
		t.Fatalf("tool execution metadata leaked content: %s", got)
	}
}

func TestCanonicalGatewayToolFactsRejectsUnsafeOrInconsistentFacts(t *testing.T) {
	tests := map[string]string{
		"unknown field":        `{"version":1,"entries":[{"tool_type":"web_search","model_call_count":1,"extra":true}]}`,
		"unsupported version":  `{"version":3,"entries":[{"tool_type":"web_search","model_call_count":1}]}`,
		"v1 executions":        `{"version":1,"entries":[{"tool_type":"web_search","model_call_count":1,"executions":[{"sequence":1,"status":"succeeded","started_at":"2026-08-30T02:00:00.000Z","duration_ms":1,"result_count":1}]}]}`,
		"unsupported tool":     `{"version":1,"entries":[{"tool_type":"web_fetch","model_call_count":1}]}`,
		"attempt exceeds call": `{"version":1,"entries":[{"tool_type":"web_search","model_call_count":1,"provider_attempts":[{"provider":"exa","attempted_count":2,"succeeded_count":1}]}]}`,
		"unsafe usage":         `{"version":1,"entries":[{"tool_type":"web_search","model_call_count":1,"provider_attempts":[{"provider":"exa","attempted_count":1,"succeeded_count":1,"provider_usage":[{"query":"secret"}]}]}]}`,
		"unknown provider":     `{"version":1,"entries":[{"tool_type":"web_search","model_call_count":1,"provider_attempts":[{"provider":"custom","attempted_count":1,"succeeded_count":1}]}]}`,
		"execution query":      `{"version":2,"entries":[{"tool_type":"web_search","model_call_count":1,"provider_attempts":[{"provider":"exa","attempted_count":1,"succeeded_count":1}],"executions":[{"sequence":1,"status":"succeeded","started_at":"2026-08-30T02:00:00.000Z","duration_ms":1,"result_count":1,"query":"secret"}]}]}`,
		"execution sequence":   `{"version":2,"entries":[{"tool_type":"web_search","model_call_count":1,"executions":[{"sequence":2,"status":"skipped","started_at":"2026-08-30T02:00:00.000Z","duration_ms":1,"error_code":"unavailable"}]}]}`,
		"execution status":     `{"version":2,"entries":[{"tool_type":"web_search","model_call_count":1,"executions":[{"sequence":1,"status":"running","started_at":"2026-08-30T02:00:00.000Z","duration_ms":1,"error_code":"unavailable"}]}]}`,
		"success mismatch":     `{"version":2,"entries":[{"tool_type":"web_search","model_call_count":1,"provider_attempts":[{"provider":"exa","attempted_count":1,"succeeded_count":1}],"executions":[{"sequence":1,"status":"failed","started_at":"2026-08-30T02:00:00.000Z","duration_ms":1,"error_code":"provider_error"}]}]}`,
	}
	for name, raw := range tests {
		t.Run(name, func(t *testing.T) {
			if got, err := canonicalGatewayToolFacts(json.RawMessage(raw)); err == nil {
				t.Fatalf("accepted invalid tool facts: %s", got)
			}
		})
	}
}

func TestCanonicalGatewayRouteTraceAllowsLegacyNull(t *testing.T) {
	for _, raw := range []json.RawMessage{nil, json.RawMessage(`null`)} {
		got, err := canonicalGatewayRouteTrace(raw)
		if err != nil || got != nil {
			t.Fatalf("canonicalGatewayRouteTrace(%s)=(%+v,%v), want nil,nil", raw, got, err)
		}
	}
}

func TestCanonicalGatewayRouteTraceAllowsExecutedRewrite(t *testing.T) {
	raw := json.RawMessage(`{
		"version":1,"policy_id":"42","policy_name":"Production","policy_version":3,
		"fallback_mode":"explicit","requested_model":"gpt-a","final_model":"gpt-b","model_rewritten":true,"truncated":true,
		"steps":[
			{"sequence":1,"kind":"policy_match","outcome":"matched","reason_code":"fallback_mode_explicit"},
			{"sequence":2,"kind":"candidate_evaluation","outcome":"eligible","model":"gpt-b","reason_code":"protocol_compatible"},
			{"sequence":3,"kind":"model_selection","outcome":"selected","model":"gpt-b","reason_code":"fallback_mode_explicit"},
			{"sequence":4,"kind":"request_rewrite","outcome":"applied","model":"gpt-b","reason_code":"request_model_rewritten"},
			{"sequence":5,"kind":"upstream_attempt","outcome":"succeeded","model":"gpt-b","reason_code":"upstream_response_success"}
		]
	}`)
	trace, err := canonicalGatewayRouteTrace(raw)
	if err != nil || trace == nil || trace.PolicyID != "route_16" || !trace.ModelRewritten || !trace.Truncated {
		t.Fatalf("trace=%+v err=%v", trace, err)
	}
}

func TestCanonicalGatewayRouteTraceRejectsUnsafeOrMalformedPayload(t *testing.T) {
	valid := `{"version":1,"policy_id":"42","policy_name":"safe","policy_version":1,"fallback_mode":"auto","requested_model":"gpt-a","final_model":"gpt-a","model_rewritten":false,"steps":[{"sequence":1,"kind":"policy_match","outcome":"matched"},{"sequence":2,"kind":"model_selection","outcome":"selected","model":"gpt-a","reason_code":"fallback_mode_auto"},{"sequence":3,"kind":"upstream_attempt","outcome":"succeeded","model":"gpt-a","reason_code":"upstream_response_success"}]}`
	tests := map[string]string{
		"unknown field":       strings.Replace(valid, `"version":1`, `"version":1,"authorization":"Bearer secret"`, 1),
		"unknown step detail": strings.Replace(valid, `"sequence":1`, `"sequence":1,"detail":"https://secret.test"`, 1),
		"unsupported version": strings.Replace(valid, `"version":1`, `"version":2`, 1),
		"bad policy id":       strings.Replace(valid, `"policy_id":"42"`, `"policy_id":"route_16"`, 1),
		"url value":           strings.Replace(valid, `"policy_name":"safe"`, `"policy_name":"https://example.test/key"`, 1),
		"credential value":    strings.Replace(valid, `"policy_name":"safe"`, `"policy_name":"Bearer abc"`, 1),
		"bad sequence":        strings.Replace(valid, `"sequence":2`, `"sequence":7`, 1),
		"bad kind":            strings.Replace(valid, `"kind":"model_selection"`, `"kind":"retry_detail"`, 1),
		"bad outcome":         strings.Replace(valid, `"outcome":"selected"`, `"outcome":"ignored"`, 1),
		"bad reason":          strings.Replace(valid, `"fallback_mode_auto"`, `"because upstream said so"`, 1),
		"rewrite mismatch":    strings.Replace(valid, `"model_rewritten":false`, `"model_rewritten":true`, 1),
		"oversized":           valid + strings.Repeat(" ", maxRoutingTraceBytes),
	}
	for name, payload := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := canonicalGatewayRouteTrace(json.RawMessage(payload)); err == nil {
				t.Fatalf("payload unexpectedly accepted: %s", payload)
			}
		})
	}
	steps := make([]RoutingTraceStep, maxRoutingTraceSteps+1)
	for i := range steps {
		steps[i] = RoutingTraceStep{Sequence: i + 1, Kind: "candidate_evaluation", Outcome: "eligible", Model: "gpt-a", ReasonCode: "protocol_compatible"}
	}
	steps[0] = RoutingTraceStep{Sequence: 1, Kind: "policy_match", Outcome: "matched"}
	tooMany, err := json.Marshal(RoutingTrace{Version: 1, PolicyID: "42", PolicyName: "safe", PolicyVersion: 1, FallbackMode: "auto", RequestedModel: "gpt-a", FinalModel: "gpt-a", Steps: steps})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := canonicalGatewayRouteTrace(tooMany); err == nil {
		t.Fatal("route trace with too many steps unexpectedly accepted")
	}
}

func TestProcessUsageFailureKeepsTokenAuditButZerosAllCosts(t *testing.T) {
	repo := &gatewayTestRepo{}
	uc := NewGatewayUsecase(
		repo,
		gatewayKeyLookupStub{key: &APIKey{WorkspaceID: 2, WorkspaceType: WorkspaceTypePersonal}},
		nil,
		nil,
		log.NewStdLogger(io.Discard),
	)
	result, err := uc.ProcessUsage(context.Background(), GatewayRawReport{
		APIKeyID: 1, RequestID: "24111111-1111-1111-1111-111111111111", Model: "gpt-test", Family: "openai", Status: "http_5xx",
		Usage: map[string]any{"input_tokens": float64(1_000_000)},
	})
	if err != nil {
		t.Fatalf("ProcessUsage error = %v", err)
	}
	if result.OriginalCostUSDCents != 0 || result.CostUSDCents != 0 {
		t.Fatalf("result costs = %+v, want zero", result)
	}
	var payload GatewayReportInput
	if err := json.Unmarshal(repo.enqueued[0].Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload.InputTokens != 1_000_000 || payload.Billing != nil || payload.Vendor != "openai" {
		t.Fatalf("failed-call payload = %+v", payload)
	}
}

func TestProcessUsagePreservesUpstreamFailureRequestMetadataAndExactProviderUsage(t *testing.T) {
	stream := true
	repo := &gatewayTestRepo{}
	uc := NewGatewayUsecase(
		repo,
		gatewayKeyLookupStub{key: &APIKey{WorkspaceID: 2, WorkspaceType: WorkspaceTypePersonal}},
		nil,
		nil,
		log.NewStdLogger(io.Discard),
	)
	const exactUsage = `{"input_tokens":17,"output_tokens":3,"provider_sequence":9007199254740993}`
	_, err := uc.ProcessUsage(context.Background(), GatewayRawReport{
		APIKeyID: 1, RequestID: "00000000-0000-4000-8000-000000000430",
		Model: "gpt-provider-429", ResponseModel: "gpt-provider-429-20260817",
		Family: "openai", Status: "http_429", IsStream: &stream,
		RequestPath: "/v1/responses", ProviderUsage: json.RawMessage(exactUsage),
		Usage: map[string]any{
			"input_tokens": json.Number("17"), "output_tokens": json.Number("3"),
			"provider_sequence": json.Number("9007199254740993"),
		},
	})
	if err != nil {
		t.Fatalf("ProcessUsage error = %v", err)
	}
	if len(repo.enqueued) != 1 {
		t.Fatalf("enqueued=%d, want 1", len(repo.enqueued))
	}
	var payload GatewayReportInput
	if err := json.Unmarshal(repo.enqueued[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Model != "gpt-provider-429" || payload.ResponseModel != "gpt-provider-429-20260817" ||
		payload.IsStream == nil || !*payload.IsStream || payload.RequestPath != "/v1/responses" ||
		payload.Family != "openai" || payload.OK || payload.ErrorCode != "http_429" {
		t.Fatalf("upstream 429 metadata changed: %+v", payload)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, payload.ProviderUsage); err != nil {
		t.Fatalf("compact provider usage: %v", err)
	}
	if compact.String() != exactUsage {
		t.Fatalf("provider usage=%s, want unchanged %s", compact.String(), exactUsage)
	}
}

func TestProcessUsagePersistsGatewayRejectionsAndCacheHitsWithoutPricing(t *testing.T) {
	for index, status := range []string{"http_403", "http_429", "cache_hit"} {
		t.Run(status, func(t *testing.T) {
			repo := &gatewayTestRepo{}
			uc := NewGatewayUsecase(
				repo,
				gatewayKeyLookupStub{key: &APIKey{
					WorkspaceID: 2, WorkspaceType: WorkspaceTypePersonal, BillingType: "credit_balance",
				}},
				nil,
				nil,
				log.NewStdLogger(io.Discard),
			)
			result, err := uc.ProcessUsage(context.Background(), GatewayRawReport{
				APIKeyID:  1,
				RequestID: fmt.Sprintf("00000000-0000-4000-8000-%012d", index+1),
				Model:     "gpt-test", Family: "openai", Status: status,
			})
			if err != nil {
				t.Fatalf("ProcessUsage error = %v", err)
			}
			if result.OriginalCostUSDCents != 0 || result.CostUSDCents != 0 || len(repo.enqueued) != 1 {
				t.Fatalf("result/repo = %+v/%#v", result, repo.enqueued)
			}
			var payload GatewayReportInput
			if err := json.Unmarshal(repo.enqueued[0].Payload, &payload); err != nil {
				t.Fatal(err)
			}
			wantOK := status == "cache_hit"
			wantErrorCode := status
			if payload.OK != wantOK || payload.ErrorCode != wantErrorCode || payload.Billing != nil {
				t.Fatalf("non-billable payload = %+v", payload)
			}
		})
	}
}

func TestProcessUsageRejectsTimestampOutsidePartitionLifecycle(t *testing.T) {
	uc := NewGatewayUsecase(
		&gatewayTestRepo{},
		gatewayKeyLookupStub{key: &APIKey{WorkspaceID: 2, WorkspaceType: WorkspaceTypePersonal}},
		nil,
		nil,
		log.NewStdLogger(io.Discard),
	)
	for _, tc := range []struct {
		name string
		ts   time.Time
		code string
	}{
		{name: "expired", ts: time.Now().UTC().AddDate(0, 0, -(PersonalUsageRetentionDays + 2)), code: "usage_outside_retention"},
		{name: "future", ts: time.Now().UTC().Add(10 * time.Minute), code: "invalid_usage_timestamp"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := uc.ProcessUsage(context.Background(), GatewayRawReport{
				APIKeyID:  1,
				RequestID: "req-" + tc.name,
				Status:    "http_5xx",
				Ts:        tc.ts,
			})
			var reportErr *GatewayReportError
			if !errors.As(err, &reportErr) || reportErr.Code != tc.code {
				t.Fatalf("err=%v, want %s", err, tc.code)
			}
		})
	}
}

func TestProcessUsageUsesGatewayTimestampAndFallsBackOnlyWhenMissing(t *testing.T) {
	tests := []struct {
		name     string
		ts       time.Time
		fallback bool
	}{
		{
			name: "gateway timestamp",
			ts:   time.Date(2026, 8, 15, 5, 34, 56, 123456789, time.FixedZone("UTC+8", 8*60*60)),
		},
		{name: "missing timestamp", fallback: true},
	}
	for index, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &gatewayTestRepo{}
			uc := NewGatewayUsecase(
				repo,
				gatewayKeyLookupStub{key: &APIKey{WorkspaceID: 2, WorkspaceType: WorkspaceTypePersonal}},
				nil,
				nil,
				log.NewStdLogger(io.Discard),
			)
			before := time.Now().UTC()
			_, err := uc.ProcessUsage(context.Background(), GatewayRawReport{
				APIKeyID:  1,
				RequestID: fmt.Sprintf("77777777-7777-4777-8777-%012d", index+1),
				Status:    "http_400",
				Ts:        tt.ts,
			})
			after := time.Now().UTC()
			if err != nil {
				t.Fatalf("ProcessUsage error = %v", err)
			}
			if len(repo.enqueued) != 1 {
				t.Fatalf("events = %#v", repo.enqueued)
			}
			var payload GatewayReportInput
			if err := json.Unmarshal(repo.enqueued[0].Payload, &payload); err != nil {
				t.Fatal(err)
			}
			if payload.Ts.Location() != time.UTC {
				t.Fatalf("Ts location = %v, want UTC", payload.Ts.Location())
			}
			if tt.fallback {
				if payload.Ts.Before(before) || payload.Ts.After(after) {
					t.Fatalf("fallback Ts = %s, want within [%s, %s]", payload.Ts, before, after)
				}
			} else if !payload.Ts.Equal(tt.ts) {
				t.Fatalf("Ts = %s, want instant %s", payload.Ts, tt.ts)
			}
		})
	}
}

func TestProcessUsageMapsTransactionalRetentionRace(t *testing.T) {
	uc := NewGatewayUsecase(
		&gatewayTestRepo{err: ErrUsageOutsideRetention},
		gatewayKeyLookupStub{key: &APIKey{WorkspaceID: 2, WorkspaceType: WorkspaceTypePersonal}},
		nil,
		nil,
		log.NewStdLogger(io.Discard),
	)
	_, err := uc.ProcessUsage(context.Background(), GatewayRawReport{
		APIKeyID: 1, RequestID: "25111111-1111-1111-1111-111111111111", Status: "http_5xx",
	})
	reportErr, ok := err.(*GatewayReportError)
	if !ok || reportErr.HTTPStatus != 400 || reportErr.Code != "usage_outside_retention" {
		t.Fatalf("ProcessUsage error = %#v", err)
	}
}

func TestCanonicalGatewayUsageStatusAcceptsStreamTerminalOutcomes(t *testing.T) {
	for _, status := range []string{
		"success",
		"http_302",
		"http_400",
		"http_403",
		"http_429",
		"http_5xx",
		"cache_hit",
		"transport_error",
		"idle_timeout",
		"cancelled_by_client",
		"stream_interrupted",
		"upstream_error",
	} {
		if got, err := canonicalGatewayUsageStatus(status); err != nil || got != status {
			t.Fatalf("canonicalGatewayUsageStatus(%q) = (%q, %v)", status, got, err)
		}
	}
	for _, status := range []string{"", " success ", "http_200", "http_299", "http_500", "cancelled"} {
		if _, err := canonicalGatewayUsageStatus(status); err == nil {
			t.Fatalf("canonicalGatewayUsageStatus(%q) unexpectedly accepted", status)
		}
	}
}

func TestGatewayRouteTraceAcceptsStreamTerminalReasons(t *testing.T) {
	for _, reason := range []string{
		"upstream_idle_timeout",
		"client_cancelled",
		"upstream_stream_interrupted",
		"upstream_stream_error",
		"upstream_transport_error",
	} {
		if _, ok := routingTraceReasonCodes[reason]; !ok {
			t.Fatalf("route trace reason %q is not accepted", reason)
		}
	}
}

func TestCanonicalGatewayClientIP(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want string
		ok   bool
	}{
		{name: "legacy empty", ok: true},
		{name: "ipv4", in: " 203.0.113.9 ", want: "203.0.113.9", ok: true},
		{name: "ipv4 mapped ipv6", in: "::ffff:192.0.2.1", want: "192.0.2.1", ok: true},
		{name: "ipv6", in: "2001:0db8:0:0::1", want: "2001:db8::1", ok: true},
		{name: "host port", in: "203.0.113.9:443"},
		{name: "cidr", in: "203.0.113.0/24"},
		{name: "garbage", in: "not-an-ip"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := canonicalGatewayClientIP(tc.in)
			if tc.ok && (err != nil || got != tc.want) {
				t.Fatalf("canonicalGatewayClientIP(%q)=(%q,%v), want %q", tc.in, got, err, tc.want)
			}
			if !tc.ok && err == nil {
				t.Fatalf("canonicalGatewayClientIP(%q) error=nil", tc.in)
			}
		})
	}
}

func TestCanonicalGatewayRequestPath(t *testing.T) {
	if got, err := canonicalGatewayRequestPath(" /v1/messages "); err != nil || got != "/v1/messages" {
		t.Fatalf("path=(%q,%v)", got, err)
	}
	for _, invalid := range []string{"v1/messages", "//example.com/v1", "/v1/messages?key=secret", "/v1/messages#fragment", "/v1/\nmessages", "/" + strings.Repeat("a", 256)} {
		if _, err := canonicalGatewayRequestPath(invalid); err == nil {
			t.Fatalf("canonicalGatewayRequestPath(%q) error=nil", invalid)
		}
	}
}

func TestProcessUsageRejectsInvalidCallMetadata(t *testing.T) {
	uc := newGatewayUC(&gatewayTestRepo{})
	for _, raw := range []GatewayRawReport{
		{ClientIP: "198.51.100.7:443"},
		{RequestPath: "/v1/messages?api_key=secret"},
		{RouteTrace: json.RawMessage(`{"version":1,"policy_id":"42","policy_name":"Bearer leaked","policy_version":1,"fallback_mode":"auto","requested_model":"gpt-a","final_model":"gpt-a","model_rewritten":false,"steps":[{"sequence":1,"kind":"policy_match","outcome":"matched"}]}`)},
	} {
		_, err := uc.ProcessUsage(context.Background(), raw)
		var reportErr *GatewayReportError
		if !errors.As(err, &reportErr) || reportErr.HTTPStatus != 400 || reportErr.Code != "invalid_request" {
			t.Fatalf("err=%v, want 400 invalid_request", err)
		}
	}
}

func TestProcessUsageRequiresCatalogAttributionForSuccessfulUsage(t *testing.T) {
	key := gatewayKeyLookupStub{key: &APIKey{WorkspaceID: 2, WorkspaceType: WorkspaceTypePersonal, BillingType: "credit_balance"}}
	raw := GatewayRawReport{
		APIKeyID: 1, RequestID: "11111111-1111-1111-1111-111111111113", UpstreamRequestID: "apigo:req-no-catalog", Model: "missing", Family: "openai", Status: "success",
		Usage: map[string]any{"input_tokens": float64(1)},
	}
	for _, tc := range []struct {
		name    string
		catalog GatewayModelCatalog
	}{
		{name: "catalog unavailable"},
		{name: "model missing", catalog: &gatewayCatalogStub{models: map[string]*CatalogModel{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &gatewayTestRepo{}
			uc := NewGatewayUsecase(repo, key, tc.catalog, gatewayDiscountStub{}, log.NewStdLogger(io.Discard))
			_, err := uc.ProcessUsage(context.Background(), raw)
			if err == nil || len(repo.enqueued) != 0 {
				t.Fatalf("err=%v enqueued=%d, want attribution failure without enqueue", err, len(repo.enqueued))
			}
		})
	}
}

func TestBillingBreakdownPreservesGenericCallPricingFields(t *testing.T) {
	var breakdown BillingBreakdown
	raw := []byte(`{"currency":"USD","discount_off_percent":"20","items":[{"item_id":"web_search","quantity":2,"unit":"calls","price_unit":"1K_calls","pricing_type":"platform_fixed","unit_price_usd":10,"unit_price_usd_exact":"10","original_cost_usd":0.02,"cost_usd":0.02,"original_cost_usd_exact":"0.02","cost_usd_exact":"0.02"}]}`)
	if err := json.Unmarshal(raw, &breakdown); err != nil {
		t.Fatal(err)
	}
	if len(breakdown.Items) != 1 {
		t.Fatalf("items=%#v", breakdown.Items)
	}
	item := breakdown.Items[0]
	if item.Unit != "calls" || item.PriceUnit != "1K_calls" || item.PricingType != "platform_fixed" || item.UnitPriceUSD != 10 || item.UnitPriceUSDExact != "10" {
		t.Fatalf("call pricing item=%+v", item)
	}
	encoded, err := json.Marshal(breakdown)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range [][]byte{[]byte(`"price_unit":"1K_calls"`), []byte(`"unit_price_usd_exact":"10"`)} {
		if !bytes.Contains(encoded, marker) {
			t.Fatalf("encoded billing=%s missing %s", encoded, marker)
		}
	}
}
