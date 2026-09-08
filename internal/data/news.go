package data

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

type newsPostRow struct {
	ID                int64 `gorm:"primaryKey"`
	Slug              string
	Title             string
	Summary           string
	ContentOrigin     string
	ContentFormat     string
	BodyMarkdown      string
	SourceName        string
	SourceAuthor      string
	SourceURL         string
	SourceKind        string
	YouTubeVideoID    string `gorm:"column:youtube_video_id"`
	Status            string
	PublishedAt       *time.Time
	SourcePublishedAt *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

func (newsPostRow) TableName() string { return "news_posts" }

type newsPostModelRow struct {
	PostID    int64  `gorm:"primaryKey"`
	ModelSlug string `gorm:"primaryKey"`
	ModelName string
	Family    string
	Position  int
}

func (newsPostModelRow) TableName() string { return "news_post_models" }

type newsRepo struct{ data *Data }

func NewNewsRepo(data *Data) biz.NewsRepo { return &newsRepo{data: data} }

func (r *newsRepo) Create(ctx context.Context, item *biz.News) (*biz.News, error) {
	row := fromBizNews(item)
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&row).Error; err != nil {
			return mapNewsConstraintError(err)
		}
		return replaceNewsModels(tx, row.ID, item.Models)
	})
	if err != nil {
		return nil, err
	}
	return r.GetByID(ctx, item.ID)
}

func (r *newsRepo) Update(ctx context.Context, item *biz.News) (*biz.News, error) {
	row := fromBizNews(item)
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&newsPostRow{}).Where("id = ?", item.ID).Updates(map[string]any{
			"title":               row.Title,
			"summary":             row.Summary,
			"content_origin":      row.ContentOrigin,
			"content_format":      row.ContentFormat,
			"body_markdown":       row.BodyMarkdown,
			"source_name":         row.SourceName,
			"source_author":       row.SourceAuthor,
			"source_published_at": row.SourcePublishedAt,
			"source_url":          row.SourceURL,
			"source_kind":         row.SourceKind,
			"youtube_video_id":    row.YouTubeVideoID,
			"status":              row.Status,
			"published_at":        row.PublishedAt,
			"updated_at":          row.UpdatedAt,
		})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		if err := tx.Where("post_id = ?", item.ID).Delete(&newsPostModelRow{}).Error; err != nil {
			return err
		}
		return replaceNewsModels(tx, item.ID, item.Models)
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return r.GetByID(ctx, item.ID)
}

func (r *newsRepo) GetByID(ctx context.Context, id int64) (*biz.News, error) {
	var row newsPostRow
	err := r.data.primaryDB().WithContext(ctx).Where("id = ?", id).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return r.toBiz(ctx, &row)
}

func (r *newsRepo) GetBySlug(ctx context.Context, slug string) (*biz.News, error) {
	var row newsPostRow
	err := r.data.primaryDB().WithContext(ctx).Where("slug = ?", slug).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return r.toBiz(ctx, &row)
}

func (r *newsRepo) List(ctx context.Context, filter biz.NewsListFilter) ([]*biz.News, int64, error) {
	db := r.data.primaryDB().WithContext(ctx).Model(&newsPostRow{})
	if filter.Status != "" {
		db = db.Where("status = ?", filter.Status)
	}
	if filter.ContentOrigin != "" {
		db = db.Where("content_origin = ?", filter.ContentOrigin)
	}
	if filter.ContentFormat != "" {
		db = db.Where("content_format = ?", filter.ContentFormat)
	}
	if filter.Query != "" {
		query := "%" + strings.ReplaceAll(filter.Query, "%", "\\%") + "%"
		db = db.Where("title ILIKE ? OR summary ILIKE ?", query, query)
	}
	if filter.ModelSlug != "" {
		db = db.Where("EXISTS (SELECT 1 FROM news_post_models npm WHERE npm.post_id = news_posts.id AND npm.model_slug = ?)", filter.ModelSlug)
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []newsPostRow
	if err := db.Order("source_published_at DESC, id DESC").Offset(filter.Offset).Limit(filter.Limit).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	items := make([]*biz.News, 0, len(rows))
	for i := range rows {
		item, err := r.toBiz(ctx, &rows[i])
		if err != nil {
			return nil, 0, err
		}
		items = append(items, item)
	}
	return items, total, nil
}

func (r *newsRepo) toBiz(ctx context.Context, row *newsPostRow) (*biz.News, error) {
	var modelRows []newsPostModelRow
	if err := r.data.primaryDB().WithContext(ctx).Where("post_id = ?", row.ID).Order("position ASC").Find(&modelRows).Error; err != nil {
		return nil, err
	}
	models := make([]biz.NewsModel, 0, len(modelRows))
	for _, model := range modelRows {
		models = append(models, biz.NewsModel{Slug: model.ModelSlug, Name: model.ModelName, Family: model.Family, Position: model.Position})
	}
	item := &biz.News{
		ID: row.ID, Slug: row.Slug, Title: row.Title, Summary: row.Summary,
		ContentOrigin: row.ContentOrigin, ContentFormat: row.ContentFormat, BodyMarkdown: row.BodyMarkdown,
		SourceName: row.SourceName, SourceAuthor: row.SourceAuthor, SourceURL: row.SourceURL,
		SourceKind: row.SourceKind, YouTubeVideoID: row.YouTubeVideoID, Status: row.Status,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, Models: models,
	}
	if row.PublishedAt != nil {
		item.PublishedAt = *row.PublishedAt
	}
	if row.SourcePublishedAt != nil {
		item.SourcePublishedAt = *row.SourcePublishedAt
	}
	return item, nil
}

func fromBizNews(item *biz.News) newsPostRow {
	row := newsPostRow{
		ID: item.ID, Slug: item.Slug, Title: item.Title, Summary: item.Summary,
		ContentOrigin: item.ContentOrigin, ContentFormat: item.ContentFormat, BodyMarkdown: item.BodyMarkdown,
		SourceName: item.SourceName, SourceAuthor: item.SourceAuthor, SourceURL: item.SourceURL,
		SourceKind: item.SourceKind, YouTubeVideoID: item.YouTubeVideoID, Status: item.Status,
		CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt,
	}
	if !item.PublishedAt.IsZero() {
		publishedAt := item.PublishedAt
		row.PublishedAt = &publishedAt
	}
	if !item.SourcePublishedAt.IsZero() {
		sourcePublishedAt := item.SourcePublishedAt
		row.SourcePublishedAt = &sourcePublishedAt
	}
	return row
}

func replaceNewsModels(tx *gorm.DB, postID int64, models []biz.NewsModel) error {
	if len(models) == 0 {
		return nil
	}
	rows := make([]newsPostModelRow, 0, len(models))
	for _, model := range models {
		rows = append(rows, newsPostModelRow{
			PostID: postID, ModelSlug: model.Slug, ModelName: model.Name, Family: model.Family, Position: model.Position,
		})
	}
	return tx.Create(&rows).Error
}

func mapNewsConstraintError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "news_posts_slug_key" {
		return biz.ErrNewsSlugConflict
	}
	return err
}
