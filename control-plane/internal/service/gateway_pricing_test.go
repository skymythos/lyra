package service

import (
	"bytes"
	"encoding/json"
	"strconv"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/usageparser"
)

func TestReportV1RetainsProviderUsageRawNumbersAtHTTPBoundary(t *testing.T) {
	body := []byte(`{
		"apikey_id":1,
		"request_id":"req-1",
		"status":"success",
		"token_detail":{
			"family":"openai",
			"usage":{"input_tokens":1,"provider_sequence":9007199254740993}
		}
	}`)
	var req reportV1
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decode report body: %v", err)
	}
	if !bytes.Contains(req.TokenDetail.Usage, []byte(`"provider_sequence":9007199254740993`)) {
		t.Fatalf("raw provider usage lost exact integer: %s", req.TokenDetail.Usage)
	}
	usage, err := decodeGatewayProviderUsage(req.TokenDetail.Usage)
	if err != nil {
		t.Fatalf("decodeGatewayProviderUsage: %v", err)
	}
	number, ok := usage["input_tokens"].(json.Number)
	if !ok || number.String() != "1" {
		t.Fatalf("input_tokens = %#v, want exact json.Number(1)", usage["input_tokens"])
	}
	sequence, ok := usage["provider_sequence"].(json.Number)
	if !ok || sequence.String() != "9007199254740993" {
		t.Fatalf("provider_sequence = %#v, want exact json.Number", usage["provider_sequence"])
	}
}

func TestReportV1RetainsToolFactsAtHTTPBoundary(t *testing.T) {
	raw := json.RawMessage(`{"version":2,"entries":[{"tool_type":"web_search","model_call_count":2,"provider_attempts":[{"provider":"aliyun_websearch","attempted_count":2,"succeeded_count":2,"provider_usage":[{"costCredits":1},{"costCredits":1}]}],"executions":[{"sequence":1,"status":"succeeded","started_at":"2026-08-30T02:00:00.000Z","duration_ms":100,"result_count":5},{"sequence":2,"status":"succeeded","started_at":"2026-08-30T02:00:00.100Z","duration_ms":120,"result_count":4}]}]}`)
	report, err := gatewayRawReport(reportV1{
		APIKeyID:  1,
		RequestID: "11111111-1111-1111-1111-111111111111",
		Status:    "success",
		ToolFacts: raw,
	})
	if err != nil {
		t.Fatalf("gatewayRawReport: %v", err)
	}
	if !bytes.Equal(report.ToolFacts, raw) {
		t.Fatalf("tool facts changed at service boundary: %s", report.ToolFacts)
	}
}

func TestGatewayProviderUsageNumbersReachUsageParserWithoutFloatConversion(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		wantInput int64
		wantIssue bool
		require64 bool
	}{
		{name: "fraction", raw: `{"input_tokens":1.9,"output_tokens":1}`, wantIssue: true},
		{name: "negative", raw: `{"input_tokens":-1,"output_tokens":1}`, wantIssue: true},
		{name: "overflow", raw: `{"input_tokens":1e20,"output_tokens":1}`, wantIssue: true},
		{name: "above float safe range", raw: `{"input_tokens":9007199254740993,"output_tokens":1}`, wantInput: 9007199254740993, require64: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.require64 && strconv.IntSize < 64 {
				t.Skip("requires 64-bit int")
			}
			usage, err := decodeGatewayProviderUsage(json.RawMessage(tt.raw))
			if err != nil {
				t.Fatalf("decodeGatewayProviderUsage: %v", err)
			}
			tokens := usageparser.Parse(usageparser.FamilyOpenAI, usage)
			if tt.wantIssue && tokens.PricingIssue == "" {
				t.Fatalf("invalid usage reached parser without an issue: %+v", tokens)
			}
			if !tt.wantIssue && (tokens.PricingIssue != "" || int64(tokens.InputTokens) != tt.wantInput) {
				t.Fatalf("exact usage = %+v, want input_tokens=%d", tokens, tt.wantInput)
			}
		})
	}
}

func TestGatewayRawReportV2SeparatesResourceAndDeliveryStatus(t *testing.T) {
	raw, err := gatewayRawReport(reportV1{
		APIKeyID:       1,
		RequestID:      "11111111-1111-1111-1111-111111111111",
		SchemaVersion:  2,
		Status:         "success",
		DeliveryStatus: "cancelled_by_client",
	})
	if err != nil {
		t.Fatalf("gatewayRawReport: %v", err)
	}
	if raw.SchemaVersion != 2 || raw.Status != "success" || raw.DeliveryStatus != "cancelled_by_client" {
		t.Fatalf("v2 status projection = %+v", raw)
	}
}

func TestGatewayRawReportRejectsAmbiguousStatusContracts(t *testing.T) {
	tests := []reportV1{
		{APIKeyID: 1, RequestID: "req-v1-delivery", Status: "success", DeliveryStatus: "completed"},
		{APIKeyID: 1, RequestID: "req-v2-no-delivery", SchemaVersion: 2, Status: "success"},
		{APIKeyID: 1, RequestID: "req-v2-client-as-resource", SchemaVersion: 2, Status: "cancelled_by_client", DeliveryStatus: "cancelled_by_client"},
		{APIKeyID: 1, RequestID: "req-v4", SchemaVersion: 4, Status: "success", DeliveryStatus: "completed"},
	}
	for _, req := range tests {
		if _, err := gatewayRawReport(req); err == nil {
			t.Fatalf("gatewayRawReport(%+v) unexpectedly succeeded", req)
		}
	}
}
