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
	DefaultAuditQueryDays   = 7
	MaxAuditQueryDays       = 30
	MaxAuditExportRows      = 10000
	MaxAuditExportBytes     = 16 << 20
	MaxAuditAttributeBytes  = 16 << 10
	MaxAuditExportAttrBytes = 4 << 10

	AuditOutcomeSucceeded = "succeeded"
	AuditOutcomeFailed    = "failed"
	AuditOutcomeDenied    = "denied"
)

var consoleAuditActions = []string{
	"account.update",
	"account.locale.update",
	"platform.settings.update",
	"member.create",
	"member.update",
	"member.remove",
	"apikey.create",
	"apikey.reassign",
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
	"project.create",
	"project.update",
	"project.set_status",
	"project.member.bind",
	"project.member.unbind",
	"project.apikey.create",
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

type AuditEvent struct {
	ID           int64
	ActorUserID  int64
	ActorName    string
	ActorEmail   string
	ActorRole    string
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
	OccurredAt   time.Time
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
	Scope       string
	Query       string
	Action      string
	Outcome     string
	From        time.Time
	To          time.Time
	ActorUserID *int64
}

type AuditRepo interface {
	Append(ctx context.Context, event *AuditEvent) error
	List(ctx context.Context, actorUserID *int64, q AuditQuery, offset, limit int) ([]*AuditEvent, int64, error)
	Export(ctx context.Context, actorUserID *int64, q AuditQuery, limit int) ([]*AuditEvent, int64, error)
}

type AuditUsecase struct {
	repo     AuditRepo
	identity *IdentityUsecase
	log      *log.Helper
}

func NewAuditUsecase(repo AuditRepo, identity *IdentityUsecase, logger log.Logger) *AuditUsecase {
	return &AuditUsecase{repo: repo, identity: identity, log: log.NewHelper(logger)}
}

func (uc *AuditUsecase) List(ctx context.Context, viewerUserID int64, q AuditQuery, offset, limit int) ([]*AuditEvent, int64, error) {
	q, err := uc.scopeQuery(ctx, viewerUserID, q)
	if err != nil {
		return nil, 0, err
	}
	return uc.repo.List(ctx, q.ActorUserID, q, offset, limit)
}

func (uc *AuditUsecase) Export(ctx context.Context, viewerUserID int64, q AuditQuery) ([]*AuditEvent, error) {
	q, err := uc.scopeQuery(ctx, viewerUserID, q)
	if err != nil {
		return nil, err
	}
	items, total, err := uc.repo.Export(ctx, q.ActorUserID, q, MaxAuditExportRows+1)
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

func (uc *AuditUsecase) scopeQuery(ctx context.Context, viewerUserID int64, q AuditQuery) (AuditQuery, error) {
	scope, err := uc.identity.ResolveUserScope(ctx, viewerUserID)
	if err != nil {
		return AuditQuery{}, err
	}
	if !scope.AllUsers {
		q.ActorUserID = &scope.ActorUserID
	}
	if q.To.IsZero() {
		q.To = time.Now().UTC()
	}
	if q.From.IsZero() {
		q.From = q.To.AddDate(0, 0, -DefaultAuditQueryDays)
	}
	if q.To.Before(q.From) || q.To.Sub(q.From) > MaxAuditQueryDays*24*time.Hour {
		return AuditQuery{}, apierr.New(apierr.ValidationFailed, "audit time window must be within 30 days")
	}
	return q, nil
}

// Record is fail-open: audit storage failure is reported to logs but never
// changes the result of an already-completed user operation.
func (uc *AuditUsecase) Record(ctx context.Context, actorUserID int64, in RecordAuditInput) {
	if !isConsoleAuditAction(in.Action) {
		return
	}
	access, err := uc.identity.Resolve(ctx, actorUserID)
	if err != nil {
		return
	}
	event := uc.newEvent(actorUserID, access.Role, in, time.Now().UTC())
	if event.Action == "" {
		return
	}
	if err := uc.repo.Append(ctx, event); err != nil {
		uc.log.Errorw("msg", "audit append failed", "action", event.Action, "err", err)
	}
}

// RecordHTTPMutation is the narrow adapter used by the authenticated HTTP
// mutation filter. Transport metadata stays outside the rest of the domain.
func (uc *AuditUsecase) RecordHTTPMutation(ctx context.Context, actorUserID int64, action, outcome string, businessCode int, traceID, sourceIP, userAgent, targetType, targetID, targetName string, attributes map[string]any) {
	uc.Record(ctx, actorUserID, RecordAuditInput{
		Action: action, Outcome: outcome, BusinessCode: businessCode,
		TraceID: traceID, SourceIP: sourceIP, UserAgent: userAgent,
		TargetType: targetType, TargetID: targetID, TargetName: targetName, Attributes: attributes,
	})
}

func (uc *AuditUsecase) newEvent(actorUserID int64, role string, in RecordAuditInput, now time.Time) *AuditEvent {
	outcome := strings.TrimSpace(in.Outcome)
	if outcome != AuditOutcomeSucceeded && outcome != AuditOutcomeFailed && outcome != AuditOutcomeDenied {
		outcome = AuditOutcomeSucceeded
	}
	return &AuditEvent{
		ID: newID(), ActorUserID: actorUserID, ActorRole: role,
		Action: strings.TrimSpace(in.Action), TargetType: strings.TrimSpace(in.TargetType),
		TargetID: strings.TrimSpace(in.TargetID), TargetName: trimAuditText(in.TargetName, 256),
		Outcome: outcome, BusinessCode: in.BusinessCode, TraceID: trimAuditText(in.TraceID, 128),
		SourceIP: trimAuditText(in.SourceIP, 128), UserAgent: trimAuditText(in.UserAgent, 512),
		Attributes: sanitizeAuditAttributes(in.Attributes), OccurredAt: now,
	}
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
