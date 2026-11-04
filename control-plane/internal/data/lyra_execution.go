package data

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type lyraExecutionRow struct {
	ExecutionID     string `gorm:"primaryKey"`
	APIKeyID        int64
	ActorUserID     *int64
	ParentRequestID string `gorm:"type:uuid"`
	Model           string
	ModelVersion    int
	Mode            string
	Status          string
	InputTokens     int64
	OutputTokens    int64
	TotalTokens     int64
	AttemptCount    int64
	DurationMS      int64 `gorm:"column:duration_ms"`
	PayloadHash     string
	ReportJSON      []byte `gorm:"column:report_json;type:jsonb"`
	StartedAt       time.Time
	FinishedAt      *time.Time
}

func (lyraExecutionRow) TableName() string { return "lyra_execution_reports" }
func canonicalLyraReport(raw []byte) ([]byte, string, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, "", err
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return nil, "", err
	}
	hash := sha256.Sum256(canonical)
	return canonical, hex.EncodeToString(hash[:]), nil
}

// SaveLyraExecution stores facts only. Each atomic attempt is charged through
// the existing synchronous Gateway usage path; this insert never changes spend.
func (r *lyraRepo) SaveLyraExecution(ctx context.Context, in biz.LyraExecutionReport) error {
	if in.APIKeyID <= 0 || in.ExecutionID == "" || len(in.ExecutionID) > 128 || strings.TrimSpace(in.ExecutionID) != in.ExecutionID || !strings.HasPrefix(in.ModelID, "lyra/") || in.ModelVersion < 1 || in.AttemptCount < 0 || in.DurationMS < 0 || in.Usage.PromptTokens < 0 || in.Usage.CompletionTokens < 0 || in.Usage.TotalTokens < 0 {
		return apierr.New(apierr.ValidationFailed, "invalid Lyra execution report")
	}
	if _, err := uuid.Parse(in.ParentRequestID); err != nil {
		return apierr.New(apierr.ValidationFailed, "parent_request_id must be a UUID")
	}
	switch in.Status {
	case "completed", "degraded", "cancelled", "failed":
	default:
		return apierr.New(apierr.ValidationFailed, "invalid Lyra execution status")
	}
	if in.Metadata.Mode != "" && in.Metadata.Mode != "auto_v1" && in.Metadata.Mode != "composition_v1" {
		return apierr.New(apierr.ValidationFailed, "invalid Lyra execution mode")
	}
	canonical, hash, err := canonicalLyraReport(in.Raw)
	if err != nil {
		return apierr.New(apierr.ValidationFailed, "invalid Lyra execution JSON")
	}
	now := time.Now().UTC()
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var version lyraModelVersionRow
		if err := tx.Where("slug=? AND version=?", in.ModelID, in.ModelVersion).Take(&version).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apierr.New(apierr.ResourceNotFound, "Lyra model version not found")
			}
			return err
		}
		mode := in.Metadata.Mode
		if mode == "" {
			var definition struct {
				Mode string `json:"mode"`
			}
			if err := json.Unmarshal(version.Definition, &definition); err != nil {
				return err
			}
			mode = "composition_v1"
			if definition.Mode == "auto_v1" {
				mode = "auto_v1"
			}
		}
		var key APIKey
		if err := tx.Where("id=?", in.APIKeyID).Take(&key).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apierr.New(apierr.KeyNotFound, "API key not found")
			}
			return err
		}
		var actor *int64
		if key.ScopeType == biz.APIKeyScopeUser {
			actor = &key.ScopeID
		}
		row := lyraExecutionRow{ExecutionID: in.ExecutionID, APIKeyID: in.APIKeyID, ActorUserID: actor, ParentRequestID: in.ParentRequestID, Model: in.ModelID, ModelVersion: in.ModelVersion, Mode: mode, Status: in.Status, InputTokens: in.Usage.PromptTokens, OutputTokens: in.Usage.CompletionTokens, TotalTokens: in.Usage.TotalTokens, AttemptCount: in.AttemptCount, DurationMS: in.DurationMS, PayloadHash: hash, ReportJSON: canonical, StartedAt: now.Add(-time.Duration(in.DurationMS) * time.Millisecond), FinishedAt: &now}
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 1 {
			return nil
		}
		var existing lyraExecutionRow
		if err := tx.Where("execution_id=?", in.ExecutionID).Take(&existing).Error; err != nil {
			return err
		}
		if existing.APIKeyID != in.APIKeyID || existing.PayloadHash != hash {
			return apierr.New(apierr.Conflict, "Lyra execution report conflicts with recorded facts")
		}
		return nil
	})
}
func lyraExecutionView(row lyraExecutionRow, cost string) biz.LyraExecutionView {
	actor := ""
	if row.ActorUserID != nil {
		actor = strconv.FormatInt(*row.ActorUserID, 10)
	}
	if cost == "" {
		cost = "0"
	}
	return biz.LyraExecutionView{ExecutionID: row.ExecutionID, Model: row.Model, Mode: row.Mode, Status: row.Status, APIKeyID: strconv.FormatInt(row.APIKeyID, 10), ActorUserID: actor, StartedAt: row.StartedAt, FinishedAt: row.FinishedAt, InputTokens: row.InputTokens, OutputTokens: row.OutputTokens, TotalTokens: row.TotalTokens, CostUSD: cost, ReportJSON: append([]byte(nil), row.ReportJSON...)}
}
func (r *lyraRepo) lyraExecutionCost(ctx context.Context, row lyraExecutionRow) (string, error) {
	var result struct{ Cost string }
	err := r.data.primaryDB().WithContext(ctx).Raw(`SELECT COALESCE(SUM(cost_usd),0)::text AS cost FROM usage_records WHERE lyra_execution_id=? AND api_key_id=? AND (settled OR tool_billing_status='settled')`, row.ExecutionID, row.APIKeyID).Scan(&result).Error
	return result.Cost, err
}
func (r *lyraRepo) ListLyraExecutions(ctx context.Context, actor *int64, offset, limit int) ([]biz.LyraExecutionView, int64, error) {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	query := r.data.primaryDB().WithContext(ctx).Model(&lyraExecutionRow{})
	if actor != nil {
		query = query.Where("actor_user_id=?", *actor)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []lyraExecutionRow
	if err := query.Order("started_at DESC, execution_id DESC").Offset(offset).Limit(limit).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	views := make([]biz.LyraExecutionView, 0, len(rows))
	for _, row := range rows {
		cost, err := r.lyraExecutionCost(ctx, row)
		if err != nil {
			return nil, 0, err
		}
		views = append(views, lyraExecutionView(row, cost))
	}
	return views, total, nil
}
func (r *lyraRepo) GetLyraExecution(ctx context.Context, actor *int64, executionID string) (*biz.LyraExecutionView, error) {
	query := r.data.primaryDB().WithContext(ctx).Model(&lyraExecutionRow{}).Where("execution_id=?", executionID)
	if actor != nil {
		query = query.Where("actor_user_id=?", *actor)
	}
	var row lyraExecutionRow
	if err := query.Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, apierr.New(apierr.ResourceNotFound, "Lyra execution not found")
		}
		return nil, err
	}
	cost, err := r.lyraExecutionCost(ctx, row)
	if err != nil {
		return nil, err
	}
	view := lyraExecutionView(row, cost)
	return &view, nil
}
func (r *lyraRepo) LyraVersion(ctx context.Context, slug string, version int) (*biz.LyraVersion, error) {
	var row lyraModelVersionRow
	err := r.data.primaryDB().WithContext(ctx).Where("slug=? AND version=?", slug, version).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apierr.New(apierr.ResourceNotFound, "Lyra version not found")
	}
	if err != nil {
		return nil, fmt.Errorf("load Lyra version: %w", err)
	}
	var current lyraModelRow
	if err := r.data.primaryDB().WithContext(ctx).Where("slug=?", slug).Take(&current).Error; err != nil {
		return nil, err
	}
	return &biz.LyraVersion{Slug: slug, Version: version, Enabled: current.Enabled, Definition: row.Definition}, nil
}
