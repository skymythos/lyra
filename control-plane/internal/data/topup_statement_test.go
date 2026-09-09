package data

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/xuri/excelize/v2"
)

func TestTopupStatementRendererIncludesWorkspaceTotalsAndSafeText(t *testing.T) {
	renderer := NewTopupStatementRenderer()
	items := []biz.TopupStatementItem{{BillingRecordID: 1, PaymentID: 2, WorkspaceID: 22, PostedAt: time.Date(2026, 7, 22, 1, 2, 3, 0, time.UTC), AmountUsdCents: 1250, StripeSessionID: "=unsafe", BillingEmail: "billing@example.com"}, {BillingRecordID: 3, PaymentID: 4, WorkspaceID: 22, PostedAt: time.Date(2026, 7, 22, 2, 2, 3, 0, time.UTC), AmountUsdCents: 750}}

	csvContent, csvName, err := renderer.Render(22, "Asia/Shanghai", "csv", items)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(csvName, "ws_m") || !bytes.Contains(csvContent, []byte("20.00")) || !bytes.Contains(csvContent, []byte("'=unsafe")) {
		t.Fatalf("csv output missing workspace/total/safe text: name=%q content=%q", csvName, csvContent)
	}
	if !bytes.Contains(csvContent, []byte("Balance Top-up Consolidated Statement (Not a Stripe Invoice or Tax Invoice)")) || containsHan(string(csvContent)) {
		t.Fatalf("csv output is not fully English: %q", csvContent)
	}

	xlsxContent, _, err := renderer.Render(22, "UTC", "xlsx", items)
	if err != nil {
		t.Fatal(err)
	}
	book, err := excelize.OpenReader(bytes.NewReader(xlsxContent))
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	if got, _ := book.GetCellValue("Top-up Summary", "B2"); got != "ws_m" {
		t.Fatalf("workspace cell = %q", got)
	}
	if got, _ := book.GetCellValue("Top-up Summary", "D3"); got != "20.00" {
		t.Fatalf("total cell = %q", got)
	}
	if got, _ := book.GetCellValue("Top-up Summary", "F6"); got != "'=unsafe" {
		t.Fatalf("safe text cell = %q", got)
	}
	assertWorkbookHasNoHan(t, book)
}

func TestTopupStatementXLSXIsReadableZip(t *testing.T) {
	content, _, err := NewTopupStatementRenderer().Render(22, "UTC", "xlsx", nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil || len(r.File) == 0 {
		t.Fatalf("invalid xlsx: %v", err)
	}
	for _, file := range r.File {
		if file.Name == "xl/workbook.xml" {
			reader, _ := file.Open()
			_, _ = io.ReadAll(reader)
			_ = reader.Close()
			return
		}
	}
	t.Fatal("workbook.xml missing")
}
