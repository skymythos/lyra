package data

import (
	"encoding/json"
	"testing"
)

func TestCallLogExportRecordIncludesCallMetadataAndLegacyNull(t *testing.T) {
	ip, path, stream := "203.0.113.9", "/v1/responses", true
	routeTrace := json.RawMessage(`{"version":1,"policy_id":"route_16"}`)
	toolFacts := json.RawMessage(`{"version":1,"entries":[{"tool_type":"web_search","model_call_count":1}]}`)
	record := callLogExportRecord(&UsageRecord{ClientIP: &ip, IsStream: &stream, RequestPath: &path, RouteTrace: routeTrace, ToolFacts: toolFacts})
	if record["client_ip"] != &ip || record["is_stream"] != &stream || record["request_path"] != &path {
		t.Fatalf("record=%+v", record)
	}
	if string(record["route_trace"].(json.RawMessage)) != string(routeTrace) {
		t.Fatalf("route trace=%v", record["route_trace"])
	}
	if string(record["tool_facts"].(json.RawMessage)) != string(toolFacts) {
		t.Fatalf("tool facts=%v", record["tool_facts"])
	}
	legacy := callLogExportRecord(&UsageRecord{})
	if legacy["client_ip"] != (*string)(nil) || legacy["is_stream"] != (*bool)(nil) || legacy["request_path"] != (*string)(nil) || legacy["route_trace"] != nil || legacy["tool_facts"] != nil {
		t.Fatalf("legacy record=%+v", legacy)
	}
}
