package biz

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

func TestAnalyticsScopeRoleMatrix(t *testing.T) {
	repo := newWorkspaceTestRepo()
	repo.roles[[2]int64{7, 9}] = RoleManager
	repo.member = &Member{ID: 888, WorkspaceID: 9, Role: RoleMember, Status: MemberActive}
	ws := NewWorkspaceUsecase(repo, nil, nil, nil, nil, log.NewStdLogger(io.Discard))

	self, err := ws.ResolveAnalyticsMemberScope(context.Background(), 7, 9, AnalyticsScopeInput{Scope: AnalyticsScopeSelf})
	if err != nil || self == nil || *self != 777 {
		t.Fatalf("manager self scope=%v err=%v", self, err)
	}
	target := int64(888)
	member, err := ws.ResolveAnalyticsMemberScope(context.Background(), 7, 9, AnalyticsScopeInput{Scope: AnalyticsScopeMember, MemberID: &target})
	if err != nil || member == nil || *member != target {
		t.Fatalf("manager member scope=%v err=%v", member, err)
	}
	workspace, err := ws.ResolveAnalyticsMemberScope(context.Background(), 7, 9, AnalyticsScopeInput{Scope: AnalyticsScopeWorkspace})
	if err != nil || workspace != nil {
		t.Fatalf("manager workspace scope=%v err=%v", workspace, err)
	}

	repo.roles[[2]int64{8, 9}] = RoleMember
	if _, err := ws.ResolveAnalyticsMemberScope(context.Background(), 8, 9, AnalyticsScopeInput{Scope: AnalyticsScopeWorkspace}); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("member workspace error=%v", err)
	}
	if _, err := ws.ResolveAnalyticsMemberScope(context.Background(), 8, 9, AnalyticsScopeInput{Scope: AnalyticsScopeMember, MemberID: &target}); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("member other-member error=%v", err)
	}
}

type scopeUsageRepo struct {
	memberID    *int64
	splitQuery  string
	splitOffset int
	splitLimit  int
}

var _ UsageRepo = (*scopeUsageRepo)(nil)

func (r *scopeUsageRepo) Summary(_ context.Context, _ int64, memberID *int64, rng UsageRange) (*UsageSummary, error) {
	r.memberID = memberID
	return &UsageSummary{From: rng.From, To: rng.To}, nil
}
func (*scopeUsageRepo) Trend(context.Context, int64, *int64, UsageRange, string, string) ([]TrendPoint, error) {
	return nil, nil
}
func (r *scopeUsageRepo) Split(_ context.Context, _ int64, memberID *int64, _ UsageRange, _ string, query string, offset, limit int) ([]SplitRow, float64, string, int64, error) {
	r.memberID = memberID
	r.splitQuery = query
	r.splitOffset = offset
	r.splitLimit = limit
	return []SplitRow{{
		ID: "gpt-5", CachedTokens: 30, CacheWrite5mTokens: 20, CacheWrite1hTokens: 30,
	}}, 12.5, "12.5", 21, nil
}
func (*scopeUsageRepo) ModelMetrics(context.Context, int64, *int64, UsageRange) ([]ModelMetric, error) {
	return nil, nil
}

type scopeLogsRepo struct{ listMemberID, detailMemberID *int64 }

func (r *scopeLogsRepo) List(_ context.Context, _ int64, f LogFilter, _, _ int) ([]*LogItem, int64, error) {
	r.listMemberID = f.MemberID
	return nil, 0, nil
}
func (r *scopeLogsRepo) Detail(_ context.Context, _ int64, memberID *int64, requestID string) (*LogDetail, error) {
	r.detailMemberID = memberID
	return &LogDetail{LogItem: LogItem{RequestID: requestID}}, nil
}

func TestMemberAnalyticsAreSelfScoped(t *testing.T) {
	wsRepo := newWorkspaceTestRepo()
	wsRepo.roles[[2]int64{7, 9}] = RoleMember
	ws := NewWorkspaceUsecase(wsRepo, nil, nil, nil, nil, log.NewStdLogger(io.Discard))
	rng := UsageRange{From: time.Now().Add(-time.Hour), To: time.Now()}
	uRepo := &scopeUsageRepo{}
	if _, err := NewUsageUsecase(uRepo, ws, nil, log.NewStdLogger(io.Discard)).Summary(context.Background(), 7, 9, rng); err != nil {
		t.Fatal(err)
	}
	if uRepo.memberID == nil || *uRepo.memberID != 777 {
		t.Fatalf("usage scope = %v", uRepo.memberID)
	}
	rows, totalCost, totalCostExact, total, err := NewUsageUsecase(uRepo, ws, nil, log.NewStdLogger(io.Discard)).
		Split(context.Background(), 7, 9, rng, "model", " GPT ", 20, 10)
	if err != nil || len(rows) != 1 || totalCost != 12.5 || totalCostExact != "12.5" || total != 21 {
		t.Fatalf("split result rows=%+v totalCost=%v totalCostExact=%s total=%d err=%v", rows, totalCost, totalCostExact, total, err)
	}
	if rows[0].CachedTokens != 30 || rows[0].CacheWrite5mTokens != 20 || rows[0].CacheWrite1hTokens != 30 {
		t.Fatalf("cache buckets = %+v", rows[0])
	}
	if uRepo.splitQuery != "GPT" || uRepo.splitOffset != 20 || uRepo.splitLimit != 10 || uRepo.memberID == nil || *uRepo.memberID != 777 {
		t.Fatalf("split forwarding repo=%+v member=%v", uRepo, uRepo.memberID)
	}
	lRepo := &scopeLogsRepo{}
	luc := NewLogsUsecase(lRepo, ws, log.NewStdLogger(io.Discard))
	if _, _, err := luc.List(context.Background(), 7, 9, LogFilter{From: rng.From, To: rng.To}, 0, 20); err != nil {
		t.Fatal(err)
	}
	if _, err := luc.Detail(context.Background(), 7, 9, "req"); err != nil {
		t.Fatal(err)
	}
	if lRepo.listMemberID == nil || *lRepo.listMemberID != 777 || lRepo.detailMemberID == nil || *lRepo.detailMemberID != 777 {
		t.Fatalf("log scopes list=%v detail=%v", lRepo.listMemberID, lRepo.detailMemberID)
	}
}
