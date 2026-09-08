package service

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

func TestBillingExportViewContractKeepsNullableFields(t *testing.T) {
	job := &biz.BillingExportJob{ID: 42, WorkspaceID: 7, PeriodType: "month", Period: "2026-06", Timezone: "UTC",
		RangeStart: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), RangeEnd: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC),
		Status: biz.BillingExportQueued, FileName: "bill.xlsx", RequestedAt: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)}
	raw, err := json.Marshal(toBillingExportView(job))
	if err != nil {
		t.Fatal(err)
	}
	var view map[string]any
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatal(err)
	}
	if view["workspace_id"] != idcodec.Encode(idcodec.PrefixWorkspace, 7) {
		t.Fatalf("workspace_id = %#v", view["workspace_id"])
	}
	for _, key := range []string{"data_as_of", "started_at", "ready_at", "error_reason"} {
		value, ok := view[key]
		if !ok || value != nil {
			t.Fatalf("%s = %#v, present=%v", key, value, ok)
		}
	}
}

func TestBillingExportCreateRequestIgnoresClientTimezone(t *testing.T) {
	var req createBillingExportRequest
	if err := json.Unmarshal([]byte(`{
		"workspace_id":"ws_7",
		"period_type":"month",
		"period":"2026-06",
		"timezone":"Pacific/Auckland"
	}`), &req); err != nil {
		t.Fatal(err)
	}
	if req.WorkspaceID != "ws_7" || req.PeriodType != "month" || req.Period != "2026-06" {
		t.Fatalf("request = %#v", req)
	}
}
