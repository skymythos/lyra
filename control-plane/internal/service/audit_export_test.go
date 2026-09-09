package service

import (
	"bytes"
	"context"
	encodingcsv "encoding/csv"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/xuri/excelize/v2"
)

func auditExportFixture() []*biz.AuditEvent {
	return []*biz.AuditEvent{{
		ID: 1, ActorMemberID: 2, ActorName: "=HYPERLINK(\"https://example.com\")", ActorEmail: "alice@example.com",
		ActorRole: "admin", Action: "apikey.create", TargetType: "api_key", TargetID: "key_123",
		TargetName: "+Production", Outcome: biz.AuditOutcomeSucceeded, TraceID: "trace_1", SourceIP: "127.0.0.1",
		UserAgent: "Browser", Attributes: map[string]any{"member_id": "mem_2", "owner_name": "Alice"},
		OccurredAt: time.Date(2026, 7, 20, 12, 34, 56, 0, time.UTC),
	}}
}

func TestWriteAuditCSVIncludesBOMAndPreventsFormulaInjection(t *testing.T) {
	var out bytes.Buffer
	if err := writeAuditCSV(context.Background(), &out, auditExportFixture()); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(out.Bytes(), []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("CSV must include UTF-8 BOM")
	}
	rows, err := encodingcsv.NewReader(strings.NewReader(strings.TrimPrefix(out.String(), "\uFEFF"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[1][1] != "'=HYPERLINK(\"https://example.com\")" || rows[1][7] != "'+Production" {
		t.Fatalf("CSV rows = %#v", rows)
	}
	if !strings.Contains(rows[1][14], `"member_id":"mem_2"`) {
		t.Fatalf("attributes = %q", rows[1][14])
	}
}

func TestBuildAuditXLSXCreatesReadableWorkbook(t *testing.T) {
	var out bytes.Buffer
	if err := writeAuditXLSX(context.Background(), &out, auditExportFixture()); err != nil {
		t.Fatal(err)
	}
	book, err := excelize.OpenReader(bytes.NewReader(out.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	rows, err := book.GetRows(auditExportSheetName)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[1][0] != "2026-07-20T12:34:56Z" || rows[1][1] != "=HYPERLINK(\"https://example.com\")" || rows[1][7] != "+Production" {
		t.Fatalf("XLSX rows = %#v", rows)
	}
	for _, cell := range []string{"B2", "H2"} {
		formula, err := book.GetCellFormula(auditExportSheetName, cell)
		if err != nil {
			t.Fatal(err)
		}
		if formula != "" {
			t.Fatalf("cell %s contains executable formula %q", cell, formula)
		}
	}
}
