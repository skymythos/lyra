package service

import (
	"context"
	encodingcsv "encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/pagination"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
	"github.com/xuri/excelize/v2"
)

const auditExportSheetName = "Audit Log"

var auditExportHeaders = []string{
	"Time (UTC)", "Actor Name", "Actor Email", "Actor Member ID", "Actor Role",
	"Action", "Target Type", "Target Name", "Target ID", "Outcome", "Business Code",
	"Trace ID", "Source IP", "User Agent", "Attributes (JSON)",
}

var auditExportSlots = make(chan struct{}, 2)

type AuditService struct {
	uc *biz.AuditUsecase
}

func NewAuditService(uc *biz.AuditUsecase) *AuditService { return &AuditService{uc: uc} }

type auditEventView struct {
	ID            string         `json:"id"`
	Time          string         `json:"time"`
	ActorName     string         `json:"actor_name"`
	ActorEmail    string         `json:"actor_email"`
	ActorMemberID string         `json:"actor_member_id"`
	ActorRole     string         `json:"actor_role"`
	Action        string         `json:"action"`
	TargetType    string         `json:"target_type"`
	TargetID      string         `json:"target_id"`
	TargetName    string         `json:"target_name"`
	Outcome       string         `json:"outcome"`
	BusinessCode  int            `json:"business_code"`
	TraceID       string         `json:"trace_id"`
	SourceIP      string         `json:"source_ip"`
	UserAgent     string         `json:"user_agent"`
	Attributes    map[string]any `json:"attributes"`
}

type auditPolicyView struct {
	Enabled          bool   `json:"enabled"`
	RetentionDays    int    `json:"retention_days"`
	MaxRetentionDays int    `json:"max_retention_days"`
	Version          int    `json:"version"`
	UpdatedAt        string `json:"updated_at,omitempty"`
}

func (s *AuditService) List(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	workspaceID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	query, err := auditQuery(q.Get)
	if err != nil {
		return fail(ctx, err)
	}
	page := pagination.Normalize(atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), 20))
	items, total, err := s.uc.List(ctx, userID, workspaceID, query, page.Offset(), page.Limit())
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]auditEventView, 0, len(items))
	for _, item := range items {
		views = append(views, toAuditEventView(item))
	}
	return success(ctx, pagination.NewPage(views, total, page))
}

func (s *AuditService) Export(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	workspaceID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	if format == "" {
		format = "csv"
	}
	if format == "xls" {
		format = "xlsx"
	}
	if format != "csv" && format != "xlsx" {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "format must be csv or xlsx"))
	}
	query, err := auditQuery(q.Get)
	if err != nil {
		return fail(ctx, err)
	}
	select {
	case auditExportSlots <- struct{}{}:
		defer func() { <-auditExportSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	items, err := s.uc.Export(ctx, userID, workspaceID, query)
	if err != nil {
		return fail(ctx, err)
	}

	filename := fmt.Sprintf("audit-log-%s", time.Now().UTC().Format("20060102-150405"))
	switch format {
	case "csv":
		w := ctx.Response()
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s.csv\"", filename))
		w.Header().Set("Cache-Control", "private, no-store")
		return writeAuditCSV(ctx, w, items)
	case "xlsx":
		file, createErr := os.CreateTemp("", "audit-export-*.xlsx")
		if createErr != nil {
			return fail(ctx, createErr)
		}
		fileName := file.Name()
		defer os.Remove(fileName)
		defer file.Close()
		if err := writeAuditXLSX(ctx, file, items); err != nil {
			return fail(ctx, err)
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return fail(ctx, err)
		}
		info, err := file.Stat()
		if err != nil {
			return fail(ctx, err)
		}
		w := ctx.Response()
		w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s.xlsx\"", filename))
		w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
		w.Header().Set("Cache-Control", "private, no-store")
		http.ServeContent(w, ctx.Request(), filename+".xlsx", info.ModTime(), file)
		return nil
	}
	return nil
}

func auditQuery(get func(string) string) (biz.AuditQuery, error) {
	from, to, err := auditRange(get("range"), get("from"), get("to"))
	if err != nil {
		return biz.AuditQuery{}, err
	}
	scope, err := analyticsScopeFromQuery(get)
	if err != nil {
		return biz.AuditQuery{}, err
	}
	query := biz.AuditQuery{Scope: scope.Scope, Query: get("q"), Action: get("action"), Outcome: get("outcome"), From: from, To: to}
	query.ActorMemberID = scope.MemberID
	if encoded := get("actor_member_id"); encoded != "" {
		id, decodeErr := idcodec.Decode(idcodec.PrefixMember, encoded)
		if decodeErr != nil {
			return biz.AuditQuery{}, apierr.New(apierr.ValidationFailed, "invalid actor_member_id")
		}
		query.ActorMemberID = &id
	}
	return query, nil
}

func writeAuditCSV(ctx context.Context, out io.Writer, items []*biz.AuditEvent) error {
	_, _ = out.Write([]byte{0xEF, 0xBB, 0xBF})
	w := encodingcsv.NewWriter(out)
	if err := w.Write(auditExportHeaders); err != nil {
		return err
	}
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		row := auditExportRow(item)
		for i := range row {
			row[i] = csvSafeCell(row[i])
		}
		if err := w.Write(row); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

func writeAuditXLSX(ctx context.Context, out io.Writer, items []*biz.AuditEvent) error {
	book := excelize.NewFile()
	defer book.Close()
	if err := book.SetSheetName("Sheet1", auditExportSheetName); err != nil {
		return err
	}
	stream, err := book.NewStreamWriter(auditExportSheetName)
	if err != nil {
		return err
	}
	header := make([]interface{}, len(auditExportHeaders))
	style, err := book.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}, Fill: excelize.Fill{Type: "pattern", Color: []string{"#E8EEF7"}, Pattern: 1}})
	if err != nil {
		return err
	}
	for i, value := range auditExportHeaders {
		header[i] = excelize.Cell{StyleID: style, Value: value}
	}
	if err := stream.SetRow("A1", header); err != nil {
		return err
	}
	for index, item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		values := auditExportRow(item)
		row := make([]interface{}, len(values))
		for i, value := range values {
			row[i] = value
		}
		cell, _ := excelize.CoordinatesToCellName(1, index+2)
		if err := stream.SetRow(cell, row); err != nil {
			return err
		}
	}
	if err := stream.Flush(); err != nil {
		return err
	}
	_ = book.SetPanes(auditExportSheetName, &excelize.Panes{Freeze: true, Split: false, YSplit: 1, TopLeftCell: "A2", ActivePane: "bottomLeft"})
	_ = book.AutoFilter(auditExportSheetName, fmt.Sprintf("A1:O%d", len(items)+1), nil)
	for column, width := range map[string]float64{"A": 22, "B": 22, "C": 28, "D": 20, "E": 14, "F": 28, "G": 18, "H": 24, "I": 22, "J": 14, "K": 14, "L": 24, "M": 18, "N": 36, "O": 60} {
		_ = book.SetColWidth(auditExportSheetName, column, column, width)
	}
	return book.Write(out)
}

func auditExportRow(item *biz.AuditEvent) []string {
	attributes, _ := json.Marshal(item.Attributes)
	return []string{
		item.OccurredAt.UTC().Format(time.RFC3339), item.ActorName, item.ActorEmail,
		idcodec.Encode(idcodec.PrefixMember, item.ActorMemberID), item.ActorRole, item.Action,
		item.TargetType, item.TargetName, item.TargetID, item.Outcome, strconv.Itoa(item.BusinessCode),
		item.TraceID, item.SourceIP, item.UserAgent, string(attributes),
	}
}

func csvSafeCell(value string) string {
	trimmed := strings.TrimLeft(value, " \t\r\n")
	if trimmed != "" && strings.ContainsRune("=+-@", rune(trimmed[0])) {
		return "'" + value
	}
	return value
}

func (s *AuditService) GetPolicy(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	workspaceID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	policy, err := s.uc.GetPolicy(ctx, userID, workspaceID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toAuditPolicyView(policy))
}

type updateAuditPolicyRequest struct {
	WorkspaceID   string `json:"workspace_id"`
	Enabled       bool   `json:"enabled"`
	RetentionDays int    `json:"retention_days"`
}

func (s *AuditService) UpdatePolicy(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req updateAuditPolicyRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	workspaceID, err := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if err != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	policy, err := s.uc.UpdatePolicy(ctx, userID, workspaceID, req.Enabled, req.RetentionDays)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toAuditPolicyView(policy))
}

func auditRange(value, fromValue, toValue string) (time.Time, time.Time, error) {
	now := time.Now().UTC()
	switch value {
	case "1h":
		return now.Add(-time.Hour), now, nil
	case "1d":
		return now.Add(-24 * time.Hour), now, nil
	case "", "7d":
		return now.AddDate(0, 0, -7), now, nil
	case "today":
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC), now, nil
	case "30d":
		return now.AddDate(0, 0, -30), now, nil
	case "custom":
		return biz.ResolveRFC3339Range(fromValue, toValue, 30*24*time.Hour)
	default:
		return time.Time{}, time.Time{}, apierr.New(apierr.ValidationFailed, "invalid audit range")
	}
}

func toAuditEventView(item *biz.AuditEvent) auditEventView {
	return auditEventView{
		ID: idcodec.Encode(idcodec.PrefixAudit, item.ID), Time: item.OccurredAt.UTC().Format(time.RFC3339),
		ActorName: item.ActorName, ActorEmail: item.ActorEmail,
		ActorMemberID: idcodec.Encode(idcodec.PrefixMember, item.ActorMemberID), ActorRole: item.ActorRole,
		Action: item.Action, TargetType: item.TargetType, TargetID: item.TargetID, TargetName: item.TargetName,
		Outcome: item.Outcome, BusinessCode: item.BusinessCode, TraceID: item.TraceID,
		SourceIP: item.SourceIP, UserAgent: item.UserAgent, Attributes: item.Attributes,
	}
}

func toAuditPolicyView(policy *biz.AuditPolicy) auditPolicyView {
	view := auditPolicyView{
		Enabled: policy.Enabled, RetentionDays: policy.RetentionDays,
		MaxRetentionDays: biz.MaxAuditRetentionDays, Version: policy.Version,
	}
	if !policy.UpdatedAt.IsZero() {
		view.UpdatedAt = policy.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return view
}
