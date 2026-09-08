package data

import (
	"context"
	"errors"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/gorm"
)

type privacyRepo struct {
	data *Data
	log  *log.Helper
}

// NewPrivacyRepo builds the privacy-export repository.
func NewPrivacyRepo(data *Data, logger log.Logger) biz.PrivacyRepo {
	return &privacyRepo{data: data, log: log.NewHelper(logger)}
}

func toPrivacyExport(m *PrivacyExport) *biz.PrivacyExport {
	e := &biz.PrivacyExport{
		ID:                m.ID,
		WorkspaceID:       m.WorkspaceID,
		UserID:            m.UserID,
		Type:              m.Type,
		Status:            m.Status,
		DownloadExpiresAt: m.DownloadExpiresAt,
		RequestedAt:       m.RequestedAt,
		ReadyAt:           m.ReadyAt,
	}
	if m.FilePath != nil {
		e.FilePath = *m.FilePath
	}
	if m.SHA256 != nil {
		e.SHA256 = *m.SHA256
	}
	if m.SizeBytes != nil {
		e.SizeBytes = *m.SizeBytes
	}
	return e
}

func (r *privacyRepo) List(ctx context.Context, workspaceID, userID int64, since time.Time) ([]*biz.PrivacyExport, error) {
	var rows []PrivacyExport
	if err := r.data.primaryDB().WithContext(ctx).
		Where("workspace_id = ? AND user_id = ? AND requested_at >= ?", workspaceID, userID, since).
		Order("requested_at DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*biz.PrivacyExport, 0, len(rows))
	for i := range rows {
		out = append(out, toPrivacyExport(&rows[i]))
	}
	return out, nil
}

func (r *privacyRepo) Get(ctx context.Context, exportID, userID int64) (*biz.PrivacyExport, error) {
	var m PrivacyExport
	err := r.data.primaryDB().WithContext(ctx).
		Where("id = ? AND user_id = ?", exportID, userID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toPrivacyExport(&m), nil
}

func (r *privacyRepo) Create(ctx context.Context, e *biz.PrivacyExport) error {
	m := &PrivacyExport{
		ID:          e.ID,
		WorkspaceID: e.WorkspaceID,
		UserID:      e.UserID,
		Type:        e.Type,
		Status:      e.Status,
		RequestedAt: e.RequestedAt,
	}
	return r.data.primaryDB().WithContext(ctx).Create(m).Error
}

func (r *privacyRepo) MarkReady(ctx context.Context, id int64, filePath, sha string, size int64) error {
	now := time.Now()
	return r.data.primaryDB().WithContext(ctx).Model(&PrivacyExport{}).Where("id = ?", id).
		Updates(map[string]any{
			"status":     "ready",
			"file_path":  filePath,
			"sha256":     sha,
			"size_bytes": size,
			"ready_at":   now,
		}).Error
}

func (r *privacyRepo) CountByTypeSince(ctx context.Context, workspaceID int64, typ string, since time.Time) (int64, error) {
	var n int64
	err := r.data.primaryDB().WithContext(ctx).Model(&PrivacyExport{}).
		Where("workspace_id = ? AND type = ? AND requested_at >= ?", workspaceID, typ, since).Count(&n).Error
	return n, err
}

func (r *privacyRepo) StaleGenerating(ctx context.Context, olderThan time.Time) ([]*biz.PrivacyExport, error) {
	var rows []PrivacyExport
	if err := r.data.primaryDB().WithContext(ctx).
		Where("status = ? AND requested_at < ?", "generating", olderThan).
		Order("requested_at ASC").Limit(100).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*biz.PrivacyExport, 0, len(rows))
	for i := range rows {
		out = append(out, toPrivacyExport(&rows[i]))
	}
	return out, nil
}

func (r *privacyRepo) MarkFailed(ctx context.Context, id int64, reason string) error {
	if len(reason) > 1024 {
		reason = reason[:1024]
	}
	return r.data.primaryDB().WithContext(ctx).Model(&PrivacyExport{}).
		Where("id = ? AND status = ?", id, "generating").
		Updates(map[string]any{
			"status":       "failed",
			"error_reason": reason,
		}).Error
}
