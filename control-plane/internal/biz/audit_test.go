package biz

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type auditRepoStub struct {
	listScope *int64
	listLimit int
	listItems []*AuditEvent
	listTotal int64
	appended  []*AuditEvent
}

func (r *auditRepoStub) Append(_ context.Context, event *AuditEvent) error {
	r.appended = append(r.appended, event)
	return nil
}

func (r *auditRepoStub) List(_ context.Context, actorUserID *int64, _ AuditQuery, _, limit int) ([]*AuditEvent, int64, error) {
	r.listScope = actorUserID
	r.listLimit = limit
	return r.listItems, r.listTotal, nil
}

func (r *auditRepoStub) Export(_ context.Context, actorUserID *int64, _ AuditQuery, limit int) ([]*AuditEvent, int64, error) {
	r.listScope = actorUserID
	r.listLimit = limit
	return r.listItems, r.listTotal, nil
}

func TestAuditExportReusesMemberScopeAndEnforcesRowLimit(t *testing.T) {
	uc, repo := newAuditTestUsecase(RoleMember)
	repo.listItems = []*AuditEvent{{ID: 1, ActorUserID: 7}}
	repo.listTotal = 1
	items, err := uc.Export(context.Background(), 7, AuditQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || repo.listScope == nil || *repo.listScope != 7 {
		t.Fatalf("items=%d scope=%v", len(items), repo.listScope)
	}
	if repo.listLimit != MaxAuditExportRows+1 {
		t.Fatalf("export limit = %d, want %d", repo.listLimit, MaxAuditExportRows+1)
	}

	repo.listTotal = MaxAuditExportRows + 1
	if _, err := uc.Export(context.Background(), 7, AuditQuery{}); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("oversized export error = %v", err)
	}
}

func TestAuditExportEnforcesByteBudget(t *testing.T) {
	uc, repo := newAuditTestUsecase(RoleAdmin)
	repo.listItems = []*AuditEvent{{ID: 1, Attributes: map[string]any{"summary": strings.Repeat("x", MaxAuditExportBytes)}}}
	repo.listTotal = 1
	if _, err := uc.Export(context.Background(), 7, AuditQuery{}); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("oversized export error = %v", err)
	}
}

func TestSanitizeAuditAttributesBoundsValuesAndTotalSize(t *testing.T) {
	attributes := sanitizeAuditAttributes(map[string]any{
		"summary": strings.Repeat("x", MaxAuditExportAttrBytes+1),
		"other":   strings.Repeat("y", MaxAuditAttributeBytes),
	})
	if attributes["summary"] != "[truncated]" && attributes["other"] != "[truncated]" {
		t.Fatalf("large values were not truncated: %#v", attributes)
	}
	if size := len(mustJSON(t, attributes)); size > MaxAuditAttributeBytes+256 {
		t.Fatalf("sanitized attributes size = %d", size)
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

type auditIdentityRepoStub struct{ role string }

func (r *auditIdentityRepoStub) ResolveUserIdentity(_ context.Context, userID int64) (*UserIdentity, error) {
	return &UserIdentity{UserID: userID, Role: r.role}, nil
}

func newAuditTestUsecase(role string) (*AuditUsecase, *auditRepoStub) {
	repo := &auditRepoStub{}
	identity := NewIdentityUsecase(&auditIdentityRepoStub{role: role})
	return NewAuditUsecase(repo, identity, log.NewStdLogger(nil)), repo
}

func TestAuditListForcesMemberScope(t *testing.T) {
	uc, repo := newAuditTestUsecase(RoleMember)
	other := int64(999)
	if _, _, err := uc.List(context.Background(), 7, AuditQuery{ActorUserID: &other}, 0, 20); err != nil {
		t.Fatal(err)
	}
	if repo.listScope == nil || *repo.listScope != 7 {
		t.Fatalf("member scope = %v, want 7", repo.listScope)
	}
}

func TestAuditListAllowsAdminPlatformScope(t *testing.T) {
	uc, repo := newAuditTestUsecase(RoleAdmin)
	if _, _, err := uc.List(context.Background(), 7, AuditQuery{}, 0, 20); err != nil {
		t.Fatal(err)
	}
	if repo.listScope != nil {
		t.Fatalf("admin scope = %v, want nil", repo.listScope)
	}
}

func TestAuditRecordRejectsNonConsoleAction(t *testing.T) {
	uc, repo := newAuditTestUsecase(RoleAdmin)
	uc.Record(context.Background(), 7, RecordAuditInput{Action: "billing.topup.confirm", Outcome: AuditOutcomeSucceeded})
	if len(repo.appended) != 0 {
		t.Fatalf("non-Console action appended %d events", len(repo.appended))
	}
}

func TestAuditRecordAcceptsExtendedConsoleActions(t *testing.T) {
	uc, repo := newAuditTestUsecase(RoleAdmin)
	for _, action := range []string{"account.update", "account.locale.update", "platform.settings.update", "routing.policy.update"} {
		uc.Record(context.Background(), 7, RecordAuditInput{Action: action, Outcome: AuditOutcomeSucceeded})
	}
	if len(repo.appended) != 4 {
		t.Fatalf("extended Console actions appended %d events, want 4", len(repo.appended))
	}
}
