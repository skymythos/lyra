package biz

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

const (
	DefaultAuditRetentionDays = 7
	MaxAuditRetentionDays     = 30
	MaxAuditExportRows        = 10000
	MaxAuditExportBytes       = 16 << 20
	MaxAuditAttributeBytes    = 16 << 10
	MaxAuditExportAttrBytes   = 4 << 10

	AuditOutcomeSucceeded = "succeeded"
	AuditOutcomeFailed    = "failed"
	AuditOutcomeDenied    = "denied"
)

var consoleAuditActions = []string{
	"account.update",
	"workspace.update",
	"member.invite",
	"member.update",
	"member.remove",
	"member.resend_invite",
	"apikey.create",
	"apikey.update_limits",
	"apikey.set_status",
	"apikey.rotate",
	"apikey.delete",
	"routing.policy.create",
	"routing.policy.update",
	"routing.policy.set_status",
	"routing.policy.delete",
	"routing.policy.bind",
	"routing.policy.unbind",
	"audit.policy.enable",
	"audit.policy.disable",
	"audit.policy.update",
}

var consoleAuditActionSet = func() map[string]struct{} {
	actions := make(map[string]struct{}, len(consoleAuditActions))
	for _, action := range consoleAuditActions {
		actions[action] = struct{}{}
	}
	return actions
}()

func ConsoleAuditActions() []string {
	return append([]string(nil), consoleAuditActions...)
}

func isConsoleAuditAction(action string) bool {
	_, ok := consoleAuditActionSet[strings.TrimSpace(action)]
	return ok
}

type AuditPolicy struct {
	WorkspaceID       int64
	Enabled           bool
	RetentionDays     int
	Version           int
	UpdatedByMemberID int64
	UpdatedAt         time.Time
}

type AuditEvent struct {
	ID            int64
	WorkspaceID   int64
	ActorUserID   int64
	ActorMemberID int64
	ActorName     string
	ActorEmail    string
	ActorRole     string
	Action        string
	TargetType    string
	TargetID      string
	TargetName    string
	Outcome       string
	BusinessCode  int
	TraceID       string
	SourceIP      string
	UserAgent     string
	Attributes    map[string]any
	OccurredAt    time.Time
}

type RecordAuditInput struct {
	Action       string
	TargetType   string
	TargetID     string
	TargetName   string
	Outcome      string
	BusinessCode int
	TraceID      string
	SourceIP     string
	UserAgent    string
	Attributes   map[string]any
}

type AuditQuery struct {
	Scope         string
	Query         string
	Action        string
	Outcome       string
	From          time.Time
	To            time.Time
	ActorMemberID *int64
}

type AuditRepo interface {
	Append(ctx context.Context, event *AuditEvent) error
	List(ctx context.Context, workspaceID int64, actorMemberID *int64, q AuditQuery, offset, limit int) ([]*AuditEvent, int64, error)
	Export(ctx context.Context, workspaceID int64, actorMemberID *int64, q AuditQuery, limit int) ([]*AuditEvent, int64, error)
	GetPolicy(ctx context.Context, workspaceID int64) (*AuditPolicy, error)
	UpdatePolicy(ctx context.Context, policy *AuditPolicy, event *AuditEvent) error
	PurgeBatch(ctx context.Context, now time.Time, limit int) (int64, error)
}

type AuditUsecase struct {
	repo AuditRepo
	ws   *WorkspaceUsecase
	log  *log.Helper
}

func NewAuditUsecase(repo AuditRepo, ws *WorkspaceUsecase, logger log.Logger) *AuditUsecase {
	return &AuditUsecase{repo: repo, ws: ws, log: log.NewHelper(logger)}
}

func (uc *AuditUsecase) List(ctx context.Context, viewerUserID, workspaceID int64, q AuditQuery, offset, limit int) ([]*AuditEvent, int64, error) {
	q, err := uc.scopeQuery(ctx, viewerUserID, workspaceID, q)
	if err != nil {
		return nil, 0, err
	}
	return uc.repo.List(ctx, workspaceID, q.ActorMemberID, q, offset, limit)
}

func (uc *AuditUsecase) Export(ctx context.Context, viewerUserID, workspaceID int64, q AuditQuery) ([]*AuditEvent, error) {
	q, err := uc.scopeQuery(ctx, viewerUserID, workspaceID, q)
	if err != nil {
		return nil, err
	}
	items, total, err := uc.repo.Export(ctx, workspaceID, q.ActorMemberID, q, MaxAuditExportRows+1)
	if err != nil {
		return nil, err
	}
	if total > MaxAuditExportRows || len(items) > MaxAuditExportRows {
		return nil, apierr.New(apierr.ValidationFailed, "audit export exceeds 10000 rows; narrow the filters").
			WithDetails(map[string]any{"max_rows": MaxAuditExportRows, "total": total})
	}
	if size := auditExportSize(items); size > MaxAuditExportBytes {
		return nil, apierr.New(apierr.ValidationFailed, "audit export exceeds 16 MiB; narrow the filters").
			WithDetails(map[string]any{"max_bytes": MaxAuditExportBytes, "estimated_bytes": size})
	}
	return items, nil
}

func auditExportSize(items []*AuditEvent) int {
	total := 0
	for _, item := range items {
		attributes, _ := json.Marshal(item.Attributes)
		total += len(attributes) + len(item.ActorName) + len(item.ActorEmail) + len(item.ActorRole) +
			len(item.Action) + len(item.TargetType) + len(item.TargetID) + len(item.TargetName) +
			len(item.Outcome) + len(item.TraceID) + len(item.SourceIP) + len(item.UserAgent) + 128
	}
	return total
}

func (uc *AuditUsecase) scopeQuery(ctx context.Context, viewerUserID, workspaceID int64, q AuditQuery) (AuditQuery, error) {
	memberID, err := uc.ws.ResolveAnalyticsMemberScope(ctx, viewerUserID, workspaceID, AnalyticsScopeInput{Scope: q.Scope, MemberID: q.ActorMemberID})
	if err != nil {
		return AuditQuery{}, err
	}
	q.ActorMemberID = memberID
	if q.To.IsZero() {
		q.To = time.Now().UTC()
	}
	if q.From.IsZero() {
		q.From = q.To.AddDate(0, 0, -DefaultAuditRetentionDays)
	}
	if q.To.Before(q.From) || q.To.Sub(q.From) > MaxAuditRetentionDays*24*time.Hour {
		return AuditQuery{}, apierr.New(apierr.ValidationFailed, "audit time window must be within 30 days")
	}
	return q, nil
}

func (uc *AuditUsecase) GetPolicy(ctx context.Context, viewerUserID, workspaceID int64) (*AuditPolicy, error) {
	if _, err := uc.ws.ResolveAccess(ctx, viewerUserID, workspaceID); err != nil {
		return nil, err
	}
	policy, err := uc.repo.GetPolicy(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if policy == nil {
		return defaultAuditPolicy(workspaceID), nil
	}
	return policy, nil
}

func (uc *AuditUsecase) UpdatePolicy(ctx context.Context, actorUserID, workspaceID int64, enabled bool, retentionDays int) (*AuditPolicy, error) {
	if retentionDays < 1 || retentionDays > MaxAuditRetentionDays {
		return nil, apierr.New(apierr.ValidationFailed, "retention_days must be between 1 and 30").
			WithDetails(map[string]any{"min_days": 1, "max_days": MaxAuditRetentionDays})
	}
	access, err := uc.ws.ResolveAccess(ctx, actorUserID, workspaceID)
	if err != nil {
		return nil, err
	}
	if access.Role != RoleAdmin && !(access.Role == RoleOwner && access.IsCreator) {
		return nil, apierr.New(apierr.PermissionDenied, "requires workspace admin")
	}
	current, err := uc.repo.GetPolicy(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	version := 1
	if current != nil {
		version = current.Version + 1
	}
	now := time.Now().UTC()
	policy := &AuditPolicy{
		WorkspaceID: workspaceID, Enabled: enabled, RetentionDays: retentionDays,
		Version: version, UpdatedByMemberID: access.MemberID, UpdatedAt: now,
	}
	action := "audit.policy.update"
	if current == nil || current.Enabled != enabled {
		if enabled {
			action = "audit.policy.enable"
		} else {
			action = "audit.policy.disable"
		}
	}
	event := uc.newEvent(actorUserID, workspaceID, access, RecordAuditInput{
		Action: action, TargetType: "audit_policy", Outcome: AuditOutcomeSucceeded,
		Attributes: map[string]any{"enabled": enabled, "retention_days": retentionDays},
	}, now)
	if err := uc.repo.UpdatePolicy(ctx, policy, event); err != nil {
		return nil, err
	}
	return policy, nil
}

// Record is fail-open: audit storage failure is reported to logs but never
// changes the result of an already-completed user operation.
func (uc *AuditUsecase) Record(ctx context.Context, actorUserID, workspaceID int64, in RecordAuditInput) {
	if !isConsoleAuditAction(in.Action) {
		return
	}
	access, err := uc.ws.ResolveAccess(ctx, actorUserID, workspaceID)
	if err != nil {
		return
	}
	policy, err := uc.repo.GetPolicy(ctx, workspaceID)
	if err != nil {
		uc.log.Errorw("msg", "audit policy read failed", "workspace_id", workspaceID, "err", err)
		return
	}
	if policy != nil && !policy.Enabled {
		return
	}
	event := uc.newEvent(actorUserID, workspaceID, access, in, time.Now().UTC())
	if event.Action == "" {
		return
	}
	if err := uc.repo.Append(ctx, event); err != nil {
		uc.log.Errorw("msg", "audit append failed", "workspace_id", workspaceID, "action", event.Action, "err", err)
	}
}

// RecordHTTPMutation is the narrow adapter used by the authenticated HTTP
// mutation filter. Transport metadata stays outside the rest of the domain.
func (uc *AuditUsecase) RecordHTTPMutation(ctx context.Context, actorUserID, workspaceID int64, action, outcome string, businessCode int, traceID, sourceIP, userAgent, targetType, targetID, targetName string, attributes map[string]any) {
	uc.Record(ctx, actorUserID, workspaceID, RecordAuditInput{
		Action: action, Outcome: outcome, BusinessCode: businessCode,
		TraceID: traceID, SourceIP: sourceIP, UserAgent: userAgent,
		TargetType: targetType, TargetID: targetID, TargetName: targetName, Attributes: attributes,
	})
}

func (uc *AuditUsecase) newEvent(actorUserID, workspaceID int64, access *WorkspaceAccess, in RecordAuditInput, now time.Time) *AuditEvent {
	outcome := strings.TrimSpace(in.Outcome)
	if outcome != AuditOutcomeSucceeded && outcome != AuditOutcomeFailed && outcome != AuditOutcomeDenied {
		outcome = AuditOutcomeSucceeded
	}
	return &AuditEvent{
		ID: newID(), WorkspaceID: workspaceID, ActorUserID: actorUserID,
		ActorMemberID: access.MemberID, ActorRole: access.Role,
		Action: strings.TrimSpace(in.Action), TargetType: strings.TrimSpace(in.TargetType),
		TargetID: strings.TrimSpace(in.TargetID), TargetName: trimAuditText(in.TargetName, 256),
		Outcome: outcome, BusinessCode: in.BusinessCode, TraceID: trimAuditText(in.TraceID, 128),
		SourceIP: trimAuditText(in.SourceIP, 128), UserAgent: trimAuditText(in.UserAgent, 512),
		Attributes: sanitizeAuditAttributes(in.Attributes), OccurredAt: now,
	}
}

func defaultAuditPolicy(workspaceID int64) *AuditPolicy {
	return &AuditPolicy{WorkspaceID: workspaceID, Enabled: true, RetentionDays: DefaultAuditRetentionDays}
}

func trimAuditText(value string, max int) string {
	value = strings.TrimSpace(value)
	if len(value) > max {
		return value[:max]
	}
	return value
}

func sanitizeAuditAttributes(in map[string]any) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	keys := make([]string, 0, len(in))
	for key := range in {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	used := 0
	for _, key := range keys {
		value := in[key]
		lower := strings.ToLower(strings.TrimSpace(key))
		if lower == "" || strings.Contains(lower, "password") || strings.Contains(lower, "secret") ||
			strings.Contains(lower, "token") || strings.Contains(lower, "authorization") || strings.Contains(lower, "cookie") ||
			strings.Contains(lower, "content") || strings.Contains(lower, "prompt") {
			continue
		}
		lower = trimAuditText(lower, 64)
		encoded, _ := json.Marshal(value)
		if len(encoded) > MaxAuditExportAttrBytes {
			value = "[truncated]"
			encoded = []byte(`"[truncated]"`)
		}
		if used+len(lower)+len(encoded) > MaxAuditAttributeBytes {
			out["_truncated"] = true
			break
		}
		out[lower] = value
		used += len(lower) + len(encoded)
	}
	return out
}
