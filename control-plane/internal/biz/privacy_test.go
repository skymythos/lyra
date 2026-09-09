package biz

import (
	"context"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type privacyTestRepo struct{ export *PrivacyExport }

func (r *privacyTestRepo) List(context.Context, int64, int64, time.Time) ([]*PrivacyExport, error) {
	return nil, nil
}
func (r *privacyTestRepo) Get(context.Context, int64, int64) (*PrivacyExport, error) {
	return r.export, nil
}
func (r *privacyTestRepo) Create(context.Context, *PrivacyExport) error { return nil }
func (r *privacyTestRepo) MarkReady(context.Context, int64, string, string, int64) error {
	return nil
}
func (r *privacyTestRepo) CountByTypeSince(context.Context, int64, string, time.Time) (int64, error) {
	return 0, nil
}
func (r *privacyTestRepo) StaleGenerating(context.Context, time.Time) ([]*PrivacyExport, error) {
	return nil, nil
}
func (r *privacyTestRepo) MarkFailed(context.Context, int64, string) error { return nil }

func TestPrivacyDownloadURLRejectsExportFromDifferentWorkspace(t *testing.T) {
	wsRepo := newWorkspaceTestRepo()
	wsRepo.roles[[2]int64{7, 4}] = RoleMember
	ws := NewWorkspaceUsecase(wsRepo, nil, nil, nil, nil, log.DefaultLogger)
	uc := NewPrivacyUsecase(&privacyTestRepo{export: &PrivacyExport{
		ID: 9, UserID: 7, WorkspaceID: 3, Status: "ready",
	}}, nil, ws, t.TempDir(), "test-secret", log.DefaultLogger)

	_, err := uc.DownloadURL(context.Background(), 7, 4, 9)
	if got := apierr.From(err).Code; got != apierr.ResourceNotFound {
		t.Fatalf("cross-workspace export error = %v, want ResourceNotFound", err)
	}
}
