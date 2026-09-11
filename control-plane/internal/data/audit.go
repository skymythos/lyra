package data

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/gorm"
)

type auditRepo struct {
	data *Data
	log  *log.Helper
}

func NewAuditRepo(data *Data, logger log.Logger) biz.AuditRepo {
	return &auditRepo{data: data, log: log.NewHelper(logger)}
}

func (r *auditRepo) Append(ctx context.Context, event *biz.AuditEvent) error {
	return r.data.primaryDB().WithContext(ctx).Create(auditEventModel(event)).Error
}

type auditEventRow struct {
	AuditEvent
	ActorName  string
	ActorEmail string
}

func (r *auditRepo) List(ctx context.Context, actorUserID *int64, q biz.AuditQuery, offset, limit int) ([]*biz.AuditEvent, int64, error) {
	db := r.filteredEvents(ctx, actorUserID, q)
	return scanAuditEvents(db, "ae.attributes", offset, limit)
}

func (r *auditRepo) Export(ctx context.Context, actorUserID *int64, q biz.AuditQuery, limit int) ([]*biz.AuditEvent, int64, error) {
	db := r.filteredEvents(ctx, actorUserID, q)
	attributes := `CASE WHEN octet_length(ae.attributes::text) <= ? THEN ae.attributes ELSE jsonb_build_object('_truncated', true) END`
	return scanAuditEvents(db, attributes, 0, limit, biz.MaxAuditExportAttrBytes)
}

func (r *auditRepo) filteredEvents(ctx context.Context, actorUserID *int64, q biz.AuditQuery) *gorm.DB {
	db := r.data.analyticsDB().WithContext(ctx).Table("audit_events AS ae").
		Joins("LEFT JOIN users AS u ON u.id = ae.actor_user_id").
		Where("ae.action IN ?", biz.ConsoleAuditActions())
	if actorUserID != nil {
		db = db.Where("ae.actor_user_id = ?", *actorUserID)
	}
	if !q.From.IsZero() {
		db = db.Where("ae.occurred_at >= ?", q.From.UTC())
	}
	if !q.To.IsZero() {
		db = db.Where("ae.occurred_at < ?", q.To.UTC())
	}
	if action := strings.TrimSpace(q.Action); action != "" && action != "all" {
		db = db.Where("ae.action = ?", action)
	}
	if outcome := strings.TrimSpace(q.Outcome); outcome != "" && outcome != "all" {
		db = db.Where("ae.outcome = ?", outcome)
	}
	if query := strings.TrimSpace(q.Query); query != "" {
		like := "%" + query + "%"
		db = db.Where("ae.action ILIKE ? OR ae.target_name ILIKE ? OR u.name ILIKE ? OR u.email ILIKE ?", like, like, like, like)
	}
	return db
}

func scanAuditEvents(db *gorm.DB, attributes string, offset, limit int, selectArgs ...any) ([]*biz.AuditEvent, int64, error) {
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []auditEventRow
	projection := `ae.id, ae.actor_user_id, ae.actor_role, ae.action,
ae.target_type, ae.target_id, ae.target_name, ae.outcome, ae.business_code, ae.trace_id, ae.source_ip,
ae.user_agent, ` + attributes + ` AS attributes, ae.occurred_at,
COALESCE(u.name, '') AS actor_name, COALESCE(u.email, '') AS actor_email`
	if err := db.Select(projection, selectArgs...).
		Order("ae.occurred_at DESC, ae.id DESC").Offset(offset).Limit(limit).Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	items := make([]*biz.AuditEvent, 0, len(rows))
	for i := range rows {
		items = append(items, auditEventBiz(&rows[i]))
	}
	return items, total, nil
}

func auditEventModel(event *biz.AuditEvent) *AuditEvent {
	attributes, _ := json.Marshal(event.Attributes)
	return &AuditEvent{
		ID: event.ID, ActorUserID: event.ActorUserID, ActorRole: event.ActorRole, Action: event.Action,
		TargetType: nullableString(event.TargetType), TargetID: nullableString(event.TargetID),
		TargetName: nullableString(event.TargetName), Outcome: event.Outcome, BusinessCode: event.BusinessCode,
		TraceID: nullableString(event.TraceID), SourceIP: nullableString(event.SourceIP),
		UserAgent: nullableString(event.UserAgent), Attributes: attributes, OccurredAt: event.OccurredAt,
	}
}

func auditEventBiz(row *auditEventRow) *biz.AuditEvent {
	var attributes map[string]any
	_ = json.Unmarshal(row.Attributes, &attributes)
	return &biz.AuditEvent{
		ID: row.ID, ActorUserID: row.ActorUserID, ActorName: row.ActorName, ActorEmail: row.ActorEmail,
		ActorRole: row.ActorRole, Action: row.Action, TargetType: stringValue(row.TargetType),
		TargetID: stringValue(row.TargetID), TargetName: stringValue(row.TargetName),
		Outcome: row.Outcome, BusinessCode: row.BusinessCode, TraceID: stringValue(row.TraceID),
		SourceIP: stringValue(row.SourceIP), UserAgent: stringValue(row.UserAgent),
		Attributes: attributes, OccurredAt: row.OccurredAt,
	}
}

func nullableString(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
