package biz

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type auditRepoStub struct {
	listScope *int64
	listLimit int
	listItems []*AuditEvent
	listTotal int64
	policy    *AuditPolicy
	appended  []*AuditEvent
}

func (r *auditRepoStub) Append(_ context.Context, event *AuditEvent) error {
	r.appended = append(r.appended, event)
	return nil
}

func (r *auditRepoStub) List(_ context.Context, _ int64, actorMemberID *int64, _ AuditQuery, _, limit int) ([]*AuditEvent, int64, error) {
	r.listScope = actorMemberID
	r.listLimit = limit
	return r.listItems, r.listTotal, nil
}

func (r *auditRepoStub) Export(_ context.Context, _ int64, actorMemberID *int64, _ AuditQuery, limit int) ([]*AuditEvent, int64, error) {
	r.listScope = actorMemberID
	r.listLimit = limit
	return r.listItems, r.listTotal, nil
}

func TestAuditExportReusesMemberScopeAndEnforcesRowLimit(t *testing.T) {
	uc, repo := newAuditTestUsecase(RoleMember)
	repo.listItems = []*AuditEvent{{ID: 1, ActorMemberID: 777}}
	repo.listTotal = 1
	items, err := uc.Export(context.Background(), 7, 9, AuditQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || repo.listScope == nil || *repo.listScope != 777 {
		t.Fatalf("items=%d scope=%v", len(items), repo.listScope)
	}
	if repo.listLimit != MaxAuditExportRows+1 {
		t.Fatalf("export limit = %d, want %d", repo.listLimit, MaxAuditExportRows+1)
	}

	repo.listTotal = MaxAuditExportRows + 1
	if _, err := uc.Export(context.Background(), 7, 9, AuditQuery{}); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("oversized export error = %v", err)
	}
}

func TestAuditExportEnforcesByteBudget(t *testing.T) {
	uc, repo := newAuditTestUsecase(RoleAdmin)
	repo.listItems = []*AuditEvent{{ID: 1, Attributes: map[string]any{"summary": strings.Repeat("x", MaxAuditExportBytes)}}}
	repo.listTotal = 1
	if _, err := uc.Export(context.Background(), 7, 9, AuditQuery{}); apierr.From(err).Code != apierr.ValidationFailed {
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

func (r *auditRepoStub) GetPolicy(_ context.Context, _ int64) (*AuditPolicy, error) {
	return r.policy, nil
}

func (r *auditRepoStub) UpdatePolicy(_ context.Context, policy *AuditPolicy, event *AuditEvent) error {
	r.policy = policy
	r.appended = append(r.appended, event)
	return nil
}

func (*auditRepoStub) PurgeBatch(context.Context, time.Time, int) (int64, error) { return 0, nil }

func newAuditTestUsecase(role string) (*AuditUsecase, *auditRepoStub) {
	wsRepo := newWorkspaceTestRepo()
	wsRepo.roles[[2]int64{7, 9}] = role
	wsRepo.accesses[[2]int64{7, 9}] = &WorkspaceAccess{Role: role, MemberID: 777, IsCreator: role == RoleOwner || role == RoleAdmin}
	ws := NewWorkspaceUsecase(wsRepo, nil, nil, nil, nil, log.NewStdLogger(io.Discard))
	repo := &auditRepoStub{}
	return NewAuditUsecase(repo, ws, log.NewStdLogger(io.Discard)), repo
}

func TestAuditListForcesMemberScope(t *testing.T) {
	uc, repo := newAuditTestUsecase(RoleMember)
	other := int64(999)
	if _, _, err := uc.List(context.Background(), 7, 9, AuditQuery{ActorMemberID: &other}, 0, 20); err != nil {
		t.Fatal(err)
	}
	if repo.listScope == nil || *repo.listScope != 777 {
		t.Fatalf("member scope = %v, want 777", repo.listScope)
	}
}

func TestAuditListAllowsManagerWorkspaceScope(t *testing.T) {
	uc, repo := newAuditTestUsecase(RoleManager)
	if _, _, err := uc.List(context.Background(), 7, 9, AuditQuery{}, 0, 20); err != nil {
		t.Fatal(err)
	}
	if repo.listScope != nil {
		t.Fatalf("manager scope = %v, want nil", repo.listScope)
	}
}

func TestAuditPolicyRequiresAdminAndValidRetention(t *testing.T) {
	memberUC, _ := newAuditTestUsecase(RoleMember)
	if _, err := memberUC.UpdatePolicy(context.Background(), 7, 9, true, 7); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("member update error = %v", err)
	}

	adminUC, repo := newAuditTestUsecase(RoleAdmin)
	if _, err := adminUC.UpdatePolicy(context.Background(), 7, 9, true, 31); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("invalid retention error = %v", err)
	}
	policy, err := adminUC.UpdatePolicy(context.Background(), 7, 9, false, 14)
	if err != nil {
		t.Fatal(err)
	}
	if policy.Enabled || policy.RetentionDays != 14 || len(repo.appended) != 1 || repo.appended[0].Action != "audit.policy.disable" {
		t.Fatalf("policy=%+v events=%+v", policy, repo.appended)
	}
}

func TestAuditRecordSkipsWhenDisabled(t *testing.T) {
	uc, repo := newAuditTestUsecase(RoleAdmin)
	repo.policy = &AuditPolicy{WorkspaceID: 9, Enabled: false, RetentionDays: 7}
	uc.Record(context.Background(), 7, 9, RecordAuditInput{Action: "member.update", Outcome: AuditOutcomeSucceeded})
	if len(repo.appended) != 0 {
		t.Fatalf("disabled audit appended %d events", len(repo.appended))
	}
}

func TestAuditRecordRejectsNonConsoleAction(t *testing.T) {
	uc, repo := newAuditTestUsecase(RoleAdmin)
	uc.Record(context.Background(), 7, 9, RecordAuditInput{Action: "billing.topup.confirm", Outcome: AuditOutcomeSucceeded})
	if len(repo.appended) != 0 {
		t.Fatalf("non-Console action appended %d events", len(repo.appended))
	}
}

func TestAuditRecordAcceptsExtendedConsoleActions(t *testing.T) {
	uc, repo := newAuditTestUsecase(RoleAdmin)
	for _, action := range []string{"account.update", "workspace.update", "routing.policy.update"} {
		uc.Record(context.Background(), 7, 9, RecordAuditInput{Action: action, Outcome: AuditOutcomeSucceeded})
	}
	if len(repo.appended) != 3 {
		t.Fatalf("extended Console actions appended %d events, want 3", len(repo.appended))
	}
}
