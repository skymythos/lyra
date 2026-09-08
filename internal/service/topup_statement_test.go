package service

import (
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

func TestDecodeTopupStatementExportRequestKeepsWorkspaceAndSelectionExplicit(t *testing.T) {
	req, err := decodeTopupStatementExportRequest(topupStatementExportRequest{
		WorkspaceID: "ws_m", BillingRecordIDs: []string{"b_2t", "b_2u"}, Format: "xlsx",
	})
	if err != nil {
		t.Fatal(err)
	}
	if req.WorkspaceID != 22 || len(req.BillingRecordIDs) != 2 || req.BillingRecordIDs[0] != 101 || req.BillingRecordIDs[1] != 102 {
		t.Fatalf("decoded request = %#v", req)
	}
}

func TestDecodeTopupStatementExportRequestParsesRFC3339Range(t *testing.T) {
	req, err := decodeTopupStatementExportRequest(topupStatementExportRequest{
		WorkspaceID: "ws_m", From: "2026-07-01T00:00:00+08:00", To: "2026-08-01T00:00:00+08:00", Format: "csv",
	})
	if err != nil {
		t.Fatal(err)
	}
	if req.From == nil || req.To == nil || req.To.Sub(*req.From) != 31*24*time.Hour {
		t.Fatalf("decoded range = %#v", req)
	}
}

func TestDecodeTopupStatementExportRequestRejectsWrongWorkspaceAndRecordPrefixes(t *testing.T) {
	_, err := decodeTopupStatementExportRequest(topupStatementExportRequest{WorkspaceID: "m_m", BillingRecordIDs: []string{"b_2t"}})
	if apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("workspace error = %v", err)
	}
	_, err = decodeTopupStatementExportRequest(topupStatementExportRequest{WorkspaceID: "ws_m", BillingRecordIDs: []string{"ts_2t"}})
	if apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("record error = %v", err)
	}
}
