package data

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/gorm"
)

const legalDocumentDraftSingleton int16 = 1

type legalDocumentRepo struct {
	data *Data
	db   *gorm.DB
	log  *log.Helper
}

func NewLegalDocumentRepo(data *Data, logger log.Logger) biz.LegalDocumentRepo {
	return &legalDocumentRepo{data: data, db: data.primaryDB(), log: log.NewHelper(logger)}
}

func (r *legalDocumentRepo) database() *gorm.DB {
	if r.db != nil {
		return r.db
	}
	return r.data.primaryDB()
}

func (r *legalDocumentRepo) WithinTx(ctx context.Context, fn func(biz.LegalDocumentRepo) error) error {
	return r.database().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(&legalDocumentRepo{data: r.data, db: tx, log: r.log})
	})
}

func (r *legalDocumentRepo) GetDraft(ctx context.Context) (*biz.LegalDocumentDraft, error) {
	var row LegalDocumentDraft
	err := r.database().WithContext(ctx).Where("singleton_key = ?", legalDocumentDraftSingleton).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var documents []biz.LegalDocument
	if err := json.Unmarshal(row.Documents, &documents); err != nil {
		return nil, err
	}
	return &biz.LegalDocumentDraft{
		Version:   row.Version,
		Documents: documents,
		UpdatedBy: row.UpdatedBy,
		UpdatedAt: row.UpdatedAt,
	}, nil
}

func (r *legalDocumentRepo) SaveDraft(ctx context.Context, documents []biz.LegalDocument, expectedVersion int64, updatedBy *int64) (*biz.LegalDocumentDraft, error) {
	raw, err := json.Marshal(documents)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	db := r.database().WithContext(ctx)
	if expectedVersion == 0 {
		result := db.Exec(`
			INSERT INTO legal_document_drafts
				(singleton_key, version, documents, updated_by, updated_at)
			VALUES (?, 1, ?::jsonb, ?, ?)
			ON CONFLICT (singleton_key) DO NOTHING`, legalDocumentDraftSingleton, string(raw), updatedBy, now)
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected != 1 {
			return nil, biz.ErrLegalDocumentVersionConflict
		}
	} else {
		result := db.Model(&LegalDocumentDraft{}).
			Where("singleton_key = ? AND version = ?", legalDocumentDraftSingleton, expectedVersion).
			Updates(map[string]any{
				"documents":  gorm.Expr("?::jsonb", string(raw)),
				"updated_by": updatedBy,
				"updated_at": now,
				"version":    gorm.Expr("version + 1"),
			})
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected != 1 {
			return nil, biz.ErrLegalDocumentVersionConflict
		}
	}
	return r.GetDraft(ctx)
}

func (r *legalDocumentRepo) Current(ctx context.Context) (*biz.LegalDocumentSnapshot, error) {
	var row LegalDocumentRevision
	err := r.database().WithContext(ctx).Order("revision DESC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizLegalDocumentSnapshot(row)
}

func (r *legalDocumentRepo) CurrentVersion(ctx context.Context) (*biz.LegalDocumentVersion, error) {
	var row struct {
		Revision    int64
		PublishedAt time.Time
	}
	err := r.database().WithContext(ctx).
		Model(&LegalDocumentRevision{}).
		Select("revision", "published_at").
		Order("revision DESC").
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &biz.LegalDocumentVersion{Revision: row.Revision, PublishedAt: row.PublishedAt}, nil
}

func (r *legalDocumentRepo) GetRevision(ctx context.Context, revision int64) (*biz.LegalDocumentSnapshot, error) {
	var row LegalDocumentRevision
	err := r.database().WithContext(ctx).Where("revision = ?", revision).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizLegalDocumentSnapshot(row)
}

func (r *legalDocumentRepo) ListRevisions(ctx context.Context, page, pageSize int) ([]biz.LegalDocumentSnapshot, int64, error) {
	db := r.database().WithContext(ctx).Model(&LegalDocumentRevision{})
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []LegalDocumentRevision
	if err := db.Order("revision DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]biz.LegalDocumentSnapshot, 0, len(rows))
	for _, row := range rows {
		item, err := toBizLegalDocumentSnapshot(row)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *item)
	}
	return out, total, nil
}

func (r *legalDocumentRepo) InsertRevision(ctx context.Context, snapshot *biz.LegalDocumentSnapshot) error {
	raw, err := json.Marshal(snapshot.Documents)
	if err != nil {
		return err
	}
	return r.database().WithContext(ctx).Exec(`
		INSERT INTO legal_document_revisions
			(revision, documents, published_by, published_at)
		VALUES (?, ?::jsonb, ?, ?)`,
		snapshot.Revision, string(raw), snapshot.PublishedBy, snapshot.PublishedAt).Error
}

func toBizLegalDocumentSnapshot(row LegalDocumentRevision) (*biz.LegalDocumentSnapshot, error) {
	var documents []biz.LegalDocument
	if err := json.Unmarshal(row.Documents, &documents); err != nil {
		return nil, err
	}
	return &biz.LegalDocumentSnapshot{
		SchemaVersion: biz.LegalDocumentSchemaVersion,
		Revision:      row.Revision,
		PublishedAt:   row.PublishedAt,
		Documents:     documents,
		PublishedBy:   row.PublishedBy,
	}, nil
}
