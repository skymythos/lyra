package biz

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type topupStatementRepoStub struct {
	workspaceID int64
	recordIDs   []int64
	from        *time.Time
	to          *time.Time
	items       []TopupStatementItem
	err         error
}

func (r *topupStatementRepoStub) ExportTopups(_ context.Context, workspaceID int64, recordIDs []int64, from, to *time.Time) ([]TopupStatementItem, error) {
	r.workspaceID = workspaceID
	r.recordIDs = append([]int64(nil), recordIDs...)
	r.from, r.to = from, to
	return r.items, r.err
}

type topupStatementRendererStub struct {
	workspaceID int64
	timezone    string
	format      string
	items       []TopupStatementItem
}

func (r *topupStatementRendererStub) Render(workspaceID int64, timezone, format string, items []TopupStatementItem) ([]byte, string, error) {
	r.workspaceID, r.timezone, r.format = workspaceID, timezone, format
	r.items = append([]TopupStatementItem(nil), items...)
	return []byte("statement"), "topup-statement.xlsx", nil
}

func newTopupStatementTestUsecase(workspaceType, role string, isCreator bool, repo TopupStatementRepo) *TopupStatementUsecase {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.workspace = &Workspace{ID: 22, Type: workspaceType, Timezone: "Asia/Shanghai"}
	wsRepo.accesses[[2]int64{11, 22}] = &WorkspaceAccess{Role: role, MemberID: 33, IsCreator: isCreator}
	return NewTopupStatementUsecase(repo, &topupStatementRendererStub{}, ws, log.NewStdLogger(io.Discard))
}

func TestTopupStatementExportScopesSelectedRecordsToWorkspace(t *testing.T) {
	repo := &topupStatementRepoStub{items: []TopupStatementItem{{BillingRecordID: 101, WorkspaceID: 22, AmountUsdCents: 1000}, {BillingRecordID: 102, WorkspaceID: 22, AmountUsdCents: 2500}}}
	renderer := &topupStatementRendererStub{}
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.workspace = &Workspace{ID: 22, Type: WorkspaceTypeEnterprise, Timezone: "America/New_York"}
	wsRepo.accesses[[2]int64{11, 22}] = &WorkspaceAccess{Role: RoleManager, MemberID: 33}
	uc := NewTopupStatementUsecase(repo, renderer, ws, log.NewStdLogger(io.Discard))

	content, fileName, err := uc.Export(context.Background(), 11, TopupStatementRequest{WorkspaceID: 22, BillingRecordIDs: []int64{101, 102}, Timezone: "Pacific/Auckland", Format: "xlsx"})
	if err != nil {
		t.Fatalf("Export() error = %v", err)
	}
	if string(content) != "statement" || fileName != "topup-statement.xlsx" {
		t.Fatalf("export = %q, %q", content, fileName)
	}
	if repo.workspaceID != 22 || len(repo.recordIDs) != 2 || renderer.workspaceID != 22 || len(renderer.items) != 2 {
		t.Fatalf("workspace scoping lost: repo=%d ids=%v renderer=%d items=%v", repo.workspaceID, repo.recordIDs, renderer.workspaceID, renderer.items)
	}
	if renderer.timezone != "America/New_York" {
		t.Fatalf("renderer timezone = %q, want workspace timezone", renderer.timezone)
	}
}

func TestTopupStatementRangeUsesWorkspaceCalendarBoundaries(t *testing.T) {
	repo := &topupStatementRepoStub{}
	renderer := &topupStatementRendererStub{}
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.workspace = &Workspace{ID: 22, Type: WorkspaceTypeEnterprise, Timezone: "America/New_York"}
	wsRepo.accesses[[2]int64{11, 22}] = &WorkspaceAccess{Role: RoleAdmin, MemberID: 33}
	uc := NewTopupStatementUsecase(repo, renderer, ws, log.NewStdLogger(io.Discard))
	from := time.Date(2026, 3, 8, 12, 0, 0, 0, time.UTC)
	to := time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC)

	if _, _, err := uc.Export(context.Background(), 11, TopupStatementRequest{
		WorkspaceID: 22, From: &from, To: &to, Timezone: "Asia/Shanghai", Format: "csv",
	}); err != nil {
		t.Fatal(err)
	}
	if repo.from == nil || repo.to == nil ||
		repo.from.Format(time.RFC3339) != "2026-03-08T05:00:00Z" ||
		repo.to.Format(time.RFC3339) != "2026-03-09T04:00:00Z" {
		t.Fatalf("normalized range = %v..%v", repo.from, repo.to)
	}
	if renderer.timezone != "America/New_York" {
		t.Fatalf("renderer timezone = %q", renderer.timezone)
	}
}

func TestTopupStatementExportRejectsSilentCrossWorkspaceFiltering(t *testing.T) {
	repo := &topupStatementRepoStub{items: []TopupStatementItem{{BillingRecordID: 101, WorkspaceID: 22}}}
	uc := newTopupStatementTestUsecase(WorkspaceTypeEnterprise, RoleAdmin, false, repo)
	_, _, err := uc.Export(context.Background(), 11, TopupStatementRequest{WorkspaceID: 22, BillingRecordIDs: []int64{101, 999}, Timezone: "UTC", Format: "csv"})
	if apierr.From(err).Code != apierr.ResourceNotFound {
		t.Fatalf("error = %v, want resource not found", err)
	}
}

func TestTopupStatementExportRejectsCrossWorkspaceRowFromRepo(t *testing.T) {
	repo := &topupStatementRepoStub{items: []TopupStatementItem{{BillingRecordID: 101, WorkspaceID: 99}}}
	uc := newTopupStatementTestUsecase(WorkspaceTypeEnterprise, RoleAdmin, false, repo)
	_, _, err := uc.Export(context.Background(), 11, TopupStatementRequest{WorkspaceID: 22, BillingRecordIDs: []int64{101}, Timezone: "UTC", Format: "csv"})
	if apierr.From(err).Code != apierr.ResourceNotFound {
		t.Fatalf("error = %v, want resource not found", err)
	}
}

func TestTopupStatementExportCapsRangeResults(t *testing.T) {
	items := make([]TopupStatementItem, maxTopupStatementRecords+1)
	for i := range items {
		items[i].WorkspaceID = 22
	}
	repo := &topupStatementRepoStub{items: items}
	uc := newTopupStatementTestUsecase(WorkspaceTypeEnterprise, RoleAdmin, false, repo)
	from, to := time.Now().Add(-time.Hour), time.Now()
	_, _, err := uc.Export(context.Background(), 11, TopupStatementRequest{WorkspaceID: 22, From: &from, To: &to, Timezone: "UTC", Format: "xlsx"})
	if apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("error = %v, want validation failed", err)
	}
}

func TestTopupStatementExportRejectsMember(t *testing.T) {
	uc := newTopupStatementTestUsecase(WorkspaceTypeEnterprise, RoleMember, false, &topupStatementRepoStub{})
	_, _, err := uc.Export(context.Background(), 11, TopupStatementRequest{WorkspaceID: 22, BillingRecordIDs: []int64{101}, Timezone: "UTC", Format: "xlsx"})
	if apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("error = %v, want permission denied", err)
	}
}

func TestTopupStatementExportRequiresSelectionOrCompleteRange(t *testing.T) {
	uc := newTopupStatementTestUsecase(WorkspaceTypeEnterprise, RoleAdmin, false, &topupStatementRepoStub{})
	_, _, err := uc.Export(context.Background(), 11, TopupStatementRequest{WorkspaceID: 22, Timezone: "UTC", Format: "xlsx"})
	if apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("empty request error = %v", err)
	}
	now := time.Now()
	_, _, err = uc.Export(context.Background(), 11, TopupStatementRequest{WorkspaceID: 22, BillingRecordIDs: []int64{101}, From: &now, To: &now, Timezone: "UTC", Format: "xlsx"})
	if apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("mixed request error = %v", err)
	}
}

func TestTopupStatementExportPropagatesRepoError(t *testing.T) {
	want := errors.New("db failed")
	uc := newTopupStatementTestUsecase(WorkspaceTypeEnterprise, RoleAdmin, false, &topupStatementRepoStub{err: want})
	_, _, err := uc.Export(context.Background(), 11, TopupStatementRequest{WorkspaceID: 22, BillingRecordIDs: []int64{101}, Timezone: "UTC", Format: "xlsx"})
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}
