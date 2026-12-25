package service

import (
	"encoding/json"
	"net/url"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

func TestLogListFilterLyraCallsUsesExecutionIDOnly(t *testing.T) {
	query := url.Values{
		"view":         {biz.LogViewLyraCalls},
		"execution_id": {" execution-1 "},
		"time":         {"custom"},
		"from":         {"invalid timestamp"},
		"status":       {"fail"},
		"model":        {"child-model"},
		"user_id":      {idcodec.Encode(idcodec.PrefixUser, 101)},
		"key_id":       {idcodec.Encode(idcodec.PrefixAPIKey, 102)},
	}
	got, err := logListFilter(query)
	want := biz.LogFilter{View: biz.LogViewLyraCalls, ExecutionID: "execution-1"}
	if err != nil || got != want {
		t.Fatalf("filter=%+v error=%v, want %+v", got, err, want)
	}
}

func TestLogListFilterValidatesListView(t *testing.T) {
	for _, query := range []url.Values{
		{"view": {"unknown"}},
		{"view": {biz.LogViewLyraCalls}},
		{"view": {biz.LogViewLyraCalls}, "execution_id": {" "}},
		{"view": {biz.LogViewGrouped}, "time": {"invalid"}},
		{"view": {biz.LogViewGrouped}, "user_id": {"invalid"}},
		{"view": {biz.LogViewGrouped}, "key_id": {idcodec.Encode(idcodec.PrefixUser, 101)}},
		{"view": {biz.LogViewGrouped}, "key_id": {idcodec.Encode(idcodec.PrefixAPIKey, 0)}},
	} {
		_, err := logListFilter(query)
		if err == nil || apierr.From(err).Code != apierr.ValidationFailed {
			t.Errorf("query=%v error=%v, want validation failure", query, err)
		}
	}
}

func TestLogListFilterResolvesUserAndKeyIDs(t *testing.T) {
	query := url.Values{
		"view":    {biz.LogViewGrouped},
		"user_id": {idcodec.Encode(idcodec.PrefixUser, 101)},
		"key_id":  {idcodec.Encode(idcodec.PrefixAPIKey, 102)},
		"model":   {"child-model"},
		"status":  {"ok"},
	}
	got, err := logListFilter(query)
	if err != nil || got.View != biz.LogViewGrouped || got.UserID == nil || *got.UserID != 101 ||
		got.APIKeyID == nil || *got.APIKeyID != 102 || got.Model != "child-model" || got.Status != "ok" {
		t.Fatalf("filter=%+v error=%v", got, err)
	}
	query.Del("view")
	got, err = logListFilter(query)
	if err != nil || got.View != "" || got.UserID != nil || got.APIKeyID == nil || *got.APIKeyID != 102 {
		t.Fatalf("legacy filter=%+v error=%v", got, err)
	}
}

func TestLogItemViewEncodesLyraSummary(t *testing.T) {
	executionID, parentID := "execution-1", "11111111-1111-4111-8111-111111111111"
	startedAt := time.Date(2026, 12, 23, 12, 0, 0, 123456000, time.FixedZone("UTC+08", 8*60*60))
	finishedAt := startedAt.Add(250 * time.Millisecond)
	cost := "0.000001234567890123"
	item := &biz.LogItem{
		RequestID:           parentID,
		Time:                startedAt,
		LyraExecutionID:     &executionID,
		LyraParentRequestID: &parentID,
		Model:               "lyra/aggregate",
		DurationMs:          250,
		UserID:              101,
		APIKeyID:            102,
		CostUSD:             cost,
		LyraExecution: &biz.LogLyraExecution{
			AttemptCount: 3,
			ExecutionID:  executionID, Model: "lyra/aggregate", Mode: "composition_v1", Status: "failed",
			StartedAt: startedAt, FinishedAt: &finishedAt, InputTokens: 21, OutputTokens: 13, TotalTokens: 34, CostUSD: cost,
		},
	}

	body, err := json.Marshal(toLogItemView(item))
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]json.RawMessage
	if err := json.Unmarshal(body, &row); err != nil {
		t.Fatal(err)
	}
	for field, want := range map[string]string{
		"id": `"` + parentID + `"`, "lyra_parent_request_id": `"` + parentID + `"`, "lyra_execution_id": `"` + executionID + `"`,
		"time": `"2026-12-23T04:00:00.123456Z"`, "model": `"lyra/aggregate"`, "duration_ms": "250",
		"client_ip": "null", "is_stream": "null", "request_path": "null", "original_cost_usd": "null",
		"cost_usd_exact": `"` + cost + `"`, "ok": "false",
	} {
		if got := string(row[field]); got != want {
			t.Errorf("%s=%s, want %s", field, got, want)
		}
	}
	var summary map[string]json.RawMessage
	if err := json.Unmarshal(row["lyra_execution"], &summary); err != nil {
		t.Fatal(err)
	}
	wantSummary := map[string]string{
		"attempt_count": "3",
		"execution_id":  `"` + executionID + `"`, "model": `"lyra/aggregate"`, "mode": `"composition_v1"`, "status": `"failed"`,
		"started_at": `"2026-12-23T04:00:00.123456Z"`, "finished_at": `"2026-12-23T04:00:00.373456Z"`,
		"input_tokens": "21", "output_tokens": "13", "total_tokens": "34", "cost_usd": `"` + cost + `"`,
	}
	if len(summary) != len(wantSummary) {
		t.Errorf("unexpected summary fields: %s", row["lyra_execution"])
	}
	for field, want := range wantSummary {
		if got := string(summary[field]); got != want {
			t.Errorf("lyra_execution.%s=%s, want %s", field, got, want)
		}
	}
}

func TestLogItemViewOmitsLyraSummaryForPhysicalChild(t *testing.T) {
	executionID := "execution-1"
	cost := "0.00002"
	child := &biz.LogItem{OK: true, LyraExecutionID: &executionID, OriginalCostUSD: &cost, CostUSD: "0.00005"}
	body, err := json.Marshal(toLogItemView(child))
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]json.RawMessage
	if err := json.Unmarshal(body, &row); err != nil {
		t.Fatal(err)
	}
	if _, ok := row["lyra_execution"]; ok || string(row["lyra_execution_id"]) != `"execution-1"` {
		t.Fatalf("unexpected physical child: %s", body)
	}
	if row["original_cost_usd_exact"] != nil || string(row["original_cost_usd"]) != "null" || string(row["cost_usd_exact"]) != `"0.00005"` {
		t.Fatalf("unexpected Lyra child pricing: %s", body)
	}
	child.LyraExecutionID = nil
	if ordinary := toLogItemView(child); ordinary.OriginalCostUSDExact == nil || ordinary.OriginalCostUsd == nil {
		t.Fatal("ordinary pricing fields must be preserved")
	}
}

func TestLogItemViewEncodesLyraAttempt(t *testing.T) {
	startedAt := time.Date(2026, 10, 8, 20, 0, 0, 123456789, time.FixedZone("UTC+08", 8*60*60))
	endedAt := startedAt.Add(time.Second)
	for _, tc := range []struct {
		ended *time.Time
		want  string
	}{
		{nil, `{"role":"panel","status":"succeeded","started_at":"2026-10-08T12:00:00.123456789Z"}`},
		{&endedAt, `{"role":"panel","status":"succeeded","started_at":"2026-10-08T12:00:00.123456789Z","ended_at":"2026-10-08T12:00:01.123456789Z"}`},
	} {
		item := &biz.LogItem{LyraAttempt: &biz.LogLyraAttempt{Role: "panel", Status: "succeeded", StartedAt: startedAt, EndedAt: tc.ended}}
		body, err := json.Marshal(toLogItemView(item))
		if err != nil {
			t.Fatal(err)
		}
		var row map[string]json.RawMessage
		if err := json.Unmarshal(body, &row); err != nil {
			t.Fatal(err)
		}
		if string(row["lyra_attempt"]) != tc.want {
			t.Errorf("lyra_attempt=%s, want %s", row["lyra_attempt"], tc.want)
		}
	}
	legacy, err := json.Marshal(toLogItemView(&biz.LogItem{}))
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]json.RawMessage
	if err := json.Unmarshal(legacy, &row); err != nil {
		t.Fatal(err)
	}
	if _, ok := row["lyra_attempt"]; ok {
		t.Fatalf("legacy log has lyra_attempt: %s", legacy)
	}
}
