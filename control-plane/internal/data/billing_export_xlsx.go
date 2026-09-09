package data

import (
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/xuri/excelize/v2"
)

type BillingExportXLSXRenderer struct{}

func NewBillingExportXLSXRenderer() *BillingExportXLSXRenderer { return &BillingExportXLSXRenderer{} }

var _ biz.BillingExportRenderer = (*BillingExportXLSXRenderer)(nil)

func (*BillingExportXLSXRenderer) Render(job *biz.BillingExportJob, summaries []biz.BillingExportSummary, details []biz.BillingExportDetail, failures []biz.BillingExportFailure) ([]byte, error) {
	if len(failures) > biz.BillingExportFailureRowLimit {
		return nil, fmt.Errorf("failed calls exceed workbook row limit")
	}
	book := excelize.NewFile()
	defer book.Close()
	const successSheet = "Successful Billing"
	book.SetSheetName("Sheet1", successSheet)
	localStart := job.RangeStart.In(mustLocation(job.Timezone))
	localEnd := job.RangeEnd.In(mustLocation(job.Timezone))
	dataAsOf := ""
	if job.DataAsOf != nil {
		dataAsOf = job.DataAsOf.UTC().Format(time.RFC3339)
	}
	rows := [][]any{{"Billing Export"}, {"Job ID", idcodec.Encode(idcodec.PrefixBillingExport, job.ID), "Currency", "USD"},
		{"Period", job.Period, "Timezone", job.Timezone}, {"Local Range", localStart.Format(time.RFC3339), localEnd.Format(time.RFC3339)},
		{"UTC Range", job.RangeStart.Format(time.RFC3339), job.RangeEnd.Format(time.RFC3339)},
		{"Data As Of", dataAsOf, "Generated At", time.Now().UTC().Format(time.RFC3339)},
		{"Methodology", "Successful billed calls use the immutable billing snapshot captured at request time. Failed calls are listed separately and excluded from amounts.", "Failed Calls", len(failures)}, {},
		{"Model Code", "Provider", "Model Family", "Requests", "Effective Pay Ratio", "List Price (USD)", "Discount (USD)", "Net Price (USD)"}}
	totalRequests := int64(0)
	totalOriginal := new(big.Rat)
	totalActual := new(big.Rat)
	for _, item := range summaries {
		totalRequests += item.RequestCount
		addDecimal(totalOriginal, item.OriginalAmountUSD)
		addDecimal(totalActual, item.ActualAmountUSD)
		rows = append(rows, []any{safeExcelText(item.Model), safeExcelText(item.Vendor), safeExcelText(item.Family), item.RequestCount,
			effectivePayRatio(item.OriginalAmountUSD, item.ActualAmountUSD), item.OriginalAmountUSD,
			differenceDecimal(item.OriginalAmountUSD, item.ActualAmountUSD), item.ActualAmountUSD})
	}
	rows = append(rows, []any{"Total", "", "", totalRequests, effectivePayRatio(totalOriginal.FloatString(18), totalActual.FloatString(18)),
		totalOriginal.FloatString(18), new(big.Rat).Sub(totalOriginal, totalActual).FloatString(18), totalActual.FloatString(18)})
	for i, row := range rows {
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		if err := book.SetSheetRow(successSheet, cell, &row); err != nil {
			return nil, err
		}
	}
	titleStyle, err := book.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true, Size: 16}})
	if err != nil {
		return nil, err
	}
	headerStyle, err := book.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}, Fill: excelize.Fill{Type: "pattern", Color: []string{"#EDE9FE"}, Pattern: 1}})
	if err != nil {
		return nil, err
	}
	totalStyle, err := book.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}, Fill: excelize.Fill{Type: "pattern", Color: []string{"#F5F3FF"}, Pattern: 1}})
	if err != nil {
		return nil, err
	}
	_ = book.SetCellStyle(successSheet, "A1", "H1", titleStyle)
	_ = book.SetCellStyle(successSheet, "A9", "H9", headerStyle)
	_ = book.SetCellStyle(successSheet, fmt.Sprintf("A%d", len(rows)), fmt.Sprintf("H%d", len(rows)), totalStyle)
	_ = book.AutoFilter(successSheet, fmt.Sprintf("A9:H%d", len(rows)-1), nil)
	_ = book.SetColWidth(successSheet, "A", "A", 30)
	_ = book.SetColWidth(successSheet, "B", "C", 18)
	_ = book.SetColWidth(successSheet, "D", "K", 20)
	_ = book.SetPanes(successSheet, &excelize.Panes{Freeze: true, YSplit: 9, TopLeftCell: "A10", ActivePane: "bottomLeft"})

	const detailSheet = "Billing Item Details"
	if _, err := book.NewSheet(detailSheet); err != nil {
		return nil, err
	}
	detailHeader := []any{"Model Code", "Provider", "Model Family", "Billing Item", "Unit", "Price Unit", "Unit Price at Request (USD)", "Requests", "Quantity", "List Amount (USD)", "Discount (USD)", "Net Amount (USD)"}
	if err := book.SetSheetRow(detailSheet, "A1", &detailHeader); err != nil {
		return nil, err
	}
	_ = book.SetCellStyle(detailSheet, "A1", "L1", headerStyle)
	detailOriginal := new(big.Rat)
	detailActual := new(big.Rat)
	for i, item := range details {
		addDecimal(detailOriginal, item.OriginalAmountUSD)
		addDecimal(detailActual, item.ActualAmountUSD)
		row := []any{safeExcelText(item.Model), safeExcelText(item.Vendor), safeExcelText(item.Family), safeExcelText(item.ItemID), safeExcelText(item.Unit), safeExcelText(item.PriceUnit), item.UnitPriceUSD, item.RequestCount, item.Quantity, item.OriginalAmountUSD, differenceDecimal(item.OriginalAmountUSD, item.ActualAmountUSD), item.ActualAmountUSD}
		cell, _ := excelize.CoordinatesToCellName(1, i+2)
		if err := book.SetSheetRow(detailSheet, cell, &row); err != nil {
			return nil, err
		}
	}
	detailTotalRow := len(details) + 2
	detailTotal := []any{"Subtotal", "", "", "", "", "", "", "", "", detailOriginal.FloatString(18), new(big.Rat).Sub(detailOriginal, detailActual).FloatString(18), detailActual.FloatString(18)}
	if err := book.SetSheetRow(detailSheet, fmt.Sprintf("A%d", detailTotalRow), &detailTotal); err != nil {
		return nil, err
	}
	_ = book.SetCellStyle(detailSheet, fmt.Sprintf("A%d", detailTotalRow), fmt.Sprintf("L%d", detailTotalRow), totalStyle)
	if len(details) > 0 {
		_ = book.AutoFilter(detailSheet, fmt.Sprintf("A1:L%d", len(details)+1), nil)
	}
	_ = book.SetColWidth(detailSheet, "A", "A", 30)
	_ = book.SetColWidth(detailSheet, "B", "C", 18)
	_ = book.SetColWidth(detailSheet, "D", "E", 20)
	_ = book.SetColWidth(detailSheet, "F", "L", 20)
	_ = book.SetPanes(detailSheet, &excelize.Panes{Freeze: true, YSplit: 1, TopLeftCell: "A2", ActivePane: "bottomLeft"})

	const failureSheet = "Failed Calls"
	if _, err := book.NewSheet(failureSheet); err != nil {
		return nil, err
	}
	failureHeader := []any{"Time", "Request ID", "Member", "API Key", "Requested Model", "Response Model", "Duration (ms)", "Error Code"}
	if err := book.SetSheetRow(failureSheet, "A1", &failureHeader); err != nil {
		return nil, err
	}
	_ = book.SetCellStyle(failureSheet, "A1", "H1", headerStyle)
	for i, failure := range failures {
		row := []any{
			failure.Time.In(mustLocation(job.Timezone)).Format("2006-01-02 15:04:05"),
			safeExcelText(failure.RequestID), safeExcelText(failure.MemberName), safeExcelText(failure.APIKeyName),
			safeExcelText(failure.Model), safeExcelText(failure.ResponseModel), failure.DurationMs, safeExcelText(truncateText(failure.ErrorCode, 256)),
		}
		cell, _ := excelize.CoordinatesToCellName(1, i+2)
		if err := book.SetSheetRow(failureSheet, cell, &row); err != nil {
			return nil, err
		}
	}
	if len(failures) > 0 {
		_ = book.AutoFilter(failureSheet, fmt.Sprintf("A1:H%d", len(failures)+1), nil)
	}
	_ = book.SetColWidth(failureSheet, "A", "F", 24)
	_ = book.SetColWidth(failureSheet, "G", "H", 16)
	_ = book.SetPanes(failureSheet, &excelize.Panes{Freeze: true, YSplit: 1, TopLeftCell: "A2", ActivePane: "bottomLeft"})
	buf, err := book.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func mustLocation(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	return loc
}
func safeExcelText(value string) string {
	trimmed := strings.TrimLeft(value, " \t\r\n")
	if trimmed != "" && strings.ContainsRune("=+-@", rune(trimmed[0])) {
		return "'" + value
	}
	return value
}
func truncateText(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}
func addDecimal(total *big.Rat, value string) {
	if v, ok := new(big.Rat).SetString(value); ok {
		total.Add(total, v)
	}
}
func differenceDecimal(original, actual string) string {
	o, okO := new(big.Rat).SetString(original)
	a, okA := new(big.Rat).SetString(actual)
	if !okO || !okA {
		return ""
	}
	return new(big.Rat).Sub(o, a).FloatString(18)
}
func effectivePayRatio(original, actual string) string {
	o, okO := new(big.Rat).SetString(original)
	a, okA := new(big.Rat).SetString(actual)
	if !okO || !okA || o.Sign() == 0 {
		return "—"
	}
	ratio := new(big.Rat).Quo(a, o)
	ratio.Mul(ratio, big.NewRat(100, 1))
	return strings.TrimRight(strings.TrimRight(ratio.FloatString(2), "0"), ".") + "%"
}
