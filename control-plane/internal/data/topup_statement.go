package data

import (
	"context"
	"encoding/csv"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/xuri/excelize/v2"
)

type topupStatementRepo struct{ data *Data }

func NewTopupStatementRepo(data *Data) biz.TopupStatementRepo {
	return &topupStatementRepo{data: data}
}

func (r *topupStatementRepo) ExportTopups(ctx context.Context, workspaceID int64, billingRecordIDs []int64, from, to *time.Time) ([]biz.TopupStatementItem, error) {
	query := r.data.analyticsDB().WithContext(ctx).Table("billing_records AS br").
		Select(`br.id AS billing_record_id, ts.id AS payment_id, br.workspace_id,
			COALESCE(ts.posted_at, br.time) AS posted_at, br.amount_usd_cents,
			COALESCE(ts.stripe_session_id, '') AS stripe_session_id,
			COALESCE(br.invoice_id, ts.invoice_id, '') AS invoice_id,
			ts.billing_email, COALESCE(ts.tax_id, '') AS tax_id,
			COALESCE(ts.po_number, '') AS po_number`).
		Joins(`JOIN topup_sessions AS ts
			ON ts.workspace_id = br.workspace_id AND ts.stripe_session_id = br.source_ref`).
		Where("br.workspace_id = ? AND br.type = ? AND br.status = ? AND ts.status = ?", workspaceID, "topup", "posted", "posted")
	if len(billingRecordIDs) > 0 {
		query = query.Where("br.id IN ?", billingRecordIDs)
	} else {
		query = query.Where("br.time >= ? AND br.time < ?", *from, *to)
	}
	var items []biz.TopupStatementItem
	if err := query.Order("br.time ASC, br.id ASC").Limit(maxTopupStatementQueryRows).Scan(&items).Error; err != nil {
		return nil, err
	}
	return items, nil
}

const maxTopupStatementQueryRows = 501

type TopupStatementRenderer struct{}

func NewTopupStatementRenderer() *TopupStatementRenderer { return &TopupStatementRenderer{} }

func (r *TopupStatementRenderer) Render(workspaceID int64, timezone, format string, items []biz.TopupStatementItem) ([]byte, string, error) {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, "", err
	}
	stamp := time.Now().In(loc).Format("20060102-150405")
	fileName := fmt.Sprintf("topup-statement-%s-%s.%s", idcodec.Encode(idcodec.PrefixWorkspace, workspaceID), stamp, format)
	switch format {
	case "csv":
		content, err := renderTopupStatementCSV(workspaceID, loc, items)
		return content, fileName, err
	case "xlsx":
		content, err := renderTopupStatementXLSX(workspaceID, loc, items)
		return content, fileName, err
	default:
		return nil, "", fmt.Errorf("unsupported topup statement format %q", format)
	}
}

var topupStatementColumns = []string{"Billing Record ID", "Payment ID", "Workspace ID", "Paid At", "Amount (USD)", "Stripe Session", "Stripe Invoice", "Billing Email", "Tax ID", "PO Number"}

func topupStatementRow(workspaceID int64, loc *time.Location, item biz.TopupStatementItem) []string {
	return []string{
		idcodec.Encode(idcodec.PrefixBillingRec, item.BillingRecordID),
		idcodec.Encode(idcodec.PrefixTopup, item.PaymentID),
		idcodec.Encode(idcodec.PrefixWorkspace, workspaceID),
		item.PostedAt.In(loc).Format("2006-01-02 15:04:05 MST"),
		fmt.Sprintf("%.2f", float64(item.AmountUsdCents)/100),
		safeExcelText(item.StripeSessionID), safeExcelText(item.InvoiceID),
		safeExcelText(item.BillingEmail), safeExcelText(item.TaxID), safeExcelText(item.PONumber),
	}
}

func renderTopupStatementCSV(workspaceID int64, loc *time.Location, items []biz.TopupStatementItem) ([]byte, error) {
	var out strings.Builder
	out.WriteString("\xEF\xBB\xBF")
	w := csv.NewWriter(&out)
	_ = w.Write([]string{"Balance Top-up Consolidated Statement (Not a Stripe Invoice or Tax Invoice)"})
	_ = w.Write([]string{"Workspace ID", idcodec.Encode(idcodec.PrefixWorkspace, workspaceID)})
	_ = w.Write([]string{"Total Payments", strconv.Itoa(len(items)), "Total (USD)", topupStatementTotal(items)})
	_ = w.Write(nil)
	_ = w.Write(topupStatementColumns)
	for _, item := range items {
		_ = w.Write(topupStatementRow(workspaceID, loc, item))
	}
	w.Flush()
	return []byte(out.String()), w.Error()
}

func renderTopupStatementXLSX(workspaceID int64, loc *time.Location, items []biz.TopupStatementItem) ([]byte, error) {
	book := excelize.NewFile()
	defer book.Close()
	const sheet = "Top-up Summary"
	book.SetSheetName("Sheet1", sheet)
	rows := [][]any{
		{"Balance Top-up Consolidated Statement (Not a Stripe Invoice or Tax Invoice)"},
		{"Workspace ID", idcodec.Encode(idcodec.PrefixWorkspace, workspaceID)},
		{"Total Payments", len(items), "Total Amount (USD)", topupStatementTotal(items)},
		{},
	}
	header := make([]any, len(topupStatementColumns))
	for i, value := range topupStatementColumns {
		header[i] = value
	}
	rows = append(rows, header)
	for _, item := range items {
		values := topupStatementRow(workspaceID, loc, item)
		row := make([]any, len(values))
		for i := range values {
			row[i] = values[i]
		}
		rows = append(rows, row)
	}
	for index, row := range rows {
		cell, _ := excelize.CoordinatesToCellName(1, index+1)
		if err := book.SetSheetRow(sheet, cell, &row); err != nil {
			return nil, err
		}
	}
	titleStyle, _ := book.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true, Size: 16}})
	headerStyle, _ := book.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}, Fill: excelize.Fill{Type: "pattern", Color: []string{"#EDE9FE"}, Pattern: 1}})
	_ = book.SetCellStyle(sheet, "A1", "J1", titleStyle)
	_ = book.SetCellStyle(sheet, "A5", "J5", headerStyle)
	_ = book.SetColWidth(sheet, "A", "C", 24)
	_ = book.SetColWidth(sheet, "D", "J", 22)
	_ = book.SetPanes(sheet, &excelize.Panes{Freeze: true, YSplit: 5, TopLeftCell: "A6", ActivePane: "bottomLeft"})
	if len(items) > 0 {
		_ = book.AutoFilter(sheet, fmt.Sprintf("A5:J%d", len(items)+5), nil)
	}
	buf, err := book.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func topupStatementTotal(items []biz.TopupStatementItem) string {
	var cents int64
	for _, item := range items {
		cents += item.AmountUsdCents
	}
	return fmt.Sprintf("%.2f", float64(cents)/100)
}
