package service

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

const legalDocumentCacheControl = "public, max-age=300, stale-while-revalidate=86400"

type LegalDocumentService struct {
	uc *biz.LegalDocumentUsecase
}

func NewLegalDocumentService(uc *biz.LegalDocumentUsecase) *LegalDocumentService {
	return &LegalDocumentService{uc: uc}
}

type legalDocumentSnapshotView struct {
	SchemaVersion int                 `json:"schema_version"`
	Revision      int64               `json:"revision"`
	PublishedAt   string              `json:"published_at"`
	Documents     []biz.LegalDocument `json:"documents"`
}

type legalDocumentVersionView struct {
	SchemaVersion int    `json:"schema_version"`
	Revision      int64  `json:"revision"`
	PublishedAt   string `json:"published_at"`
	ETag          string `json:"etag"`
}

type legalDraftListView struct {
	DraftVersion      int64               `json:"draft_version"`
	UpdatedAt         string              `json:"updated_at"`
	PublishedRevision int64               `json:"published_revision"`
	PublishedAt       string              `json:"published_at"`
	Documents         []biz.LegalDocument `json:"documents"`
}

type legalRevisionDocumentView struct {
	Type        string `json:"type"`
	Version     int64  `json:"version"`
	ContentHash string `json:"content_hash"`
}

type legalRevisionView struct {
	Revision    int64                       `json:"revision"`
	PublishedAt string                      `json:"published_at"`
	Documents   []legalRevisionDocumentView `json:"documents"`
}

func (s *LegalDocumentService) Current(ctx transporthttp.Context) error {
	snapshot, err := s.uc.Current(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	if snapshot == nil {
		return fail(ctx, apierr.New(apierr.ResourceNotFound, "published legal documents not found"))
	}

	etag := legalDocumentETag(snapshot.Revision)
	response := ctx.Response()
	response.Header().Set("ETag", etag)
	response.Header().Set("Last-Modified", snapshot.PublishedAt.UTC().Format(http.TimeFormat))
	response.Header().Set("Cache-Control", legalDocumentCacheControl)
	response.Header().Set("Access-Control-Expose-Headers", "ETag")
	if ifNoneMatchContains(ctx.Request().Header.Get("If-None-Match"), etag) {
		response.WriteHeader(http.StatusNotModified)
		return nil
	}
	return success(ctx, toLegalDocumentSnapshotView(snapshot))
}

// Version returns only the metadata Website needs to decide whether its
// last-known-good legal-document snapshot must be downloaded again.
func (s *LegalDocumentService) Version(ctx transporthttp.Context) error {
	version, err := s.uc.CurrentVersion(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	if version == nil {
		return fail(ctx, apierr.New(apierr.ResourceNotFound, "published legal documents not found"))
	}
	ctx.Response().Header().Set("Cache-Control", "no-store")
	return success(ctx, legalDocumentVersionView{
		SchemaVersion: biz.LegalDocumentSchemaVersion,
		Revision:      version.Revision,
		PublishedAt:   formatRFC3339(version.PublishedAt),
		ETag:          legalDocumentETag(version.Revision),
	})
}

func (s *LegalDocumentService) List(ctx transporthttp.Context) error {
	draft, err := s.uc.Draft(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	current, err := s.uc.Current(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	view := legalDraftListView{Documents: emptyLegalDocumentTemplates()}
	if draft != nil {
		view.DraftVersion = draft.Version
		view.UpdatedAt = formatRFC3339(draft.UpdatedAt)
		view.Documents = draft.Documents
	}
	if current != nil {
		view.PublishedRevision = current.Revision
		view.PublishedAt = formatRFC3339(current.PublishedAt)
		mergePublishedLegalMetadata(view.Documents, current.Documents)
	}
	return success(ctx, view)
}

func (s *LegalDocumentService) Get(ctx transporthttp.Context) error {
	var req struct {
		Type string `json:"type"`
	}
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	if req.Type != biz.LegalDocumentPrivacyPolicy && req.Type != biz.LegalDocumentTermsOfService {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "unsupported legal document type"))
	}
	draft, err := s.uc.Draft(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	if draft == nil {
		for _, document := range emptyLegalDocumentTemplates() {
			if document.Type == req.Type {
				return success(ctx, map[string]any{
					"type":          document.Type,
					"draft_version": int64(0),
					"locales":       document.Locales,
					"version":       int64(0),
					"content_hash":  "",
					"updated_at":    "",
				})
			}
		}
		return fail(ctx, apierr.New(apierr.InternalError, "legal document template unavailable"))
	}
	current, err := s.uc.Current(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	for _, document := range draft.Documents {
		if document.Type != req.Type {
			continue
		}
		if current != nil {
			for _, published := range current.Documents {
				if published.Type == document.Type {
					document.Version = published.Version
					document.ContentHash = published.ContentHash
				}
			}
		}
		return success(ctx, map[string]any{
			"type":          document.Type,
			"draft_version": draft.Version,
			"locales":       document.Locales,
			"version":       document.Version,
			"content_hash":  document.ContentHash,
			"updated_at":    formatRFC3339(draft.UpdatedAt),
		})
	}
	return fail(ctx, apierr.New(apierr.ResourceNotFound, "legal document not found"))
}

func (s *LegalDocumentService) SaveDraft(ctx transporthttp.Context) error {
	var req struct {
		ExpectedVersion int64               `json:"expected_version"`
		Documents       []biz.LegalDocument `json:"documents"`
	}
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	draft, err := s.uc.SaveDraft(ctx, req.Documents, req.ExpectedVersion, nil)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{
		"draft_version": draft.Version,
		"updated_at":    formatRFC3339(draft.UpdatedAt),
	})
}

func (s *LegalDocumentService) Publish(ctx transporthttp.Context) error {
	var req struct {
		ExpectedVersion int64 `json:"expected_version"`
	}
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	snapshot, err := s.uc.Publish(ctx, req.ExpectedVersion, nil)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toLegalDocumentSnapshotView(snapshot))
}

func (s *LegalDocumentService) ListRevisions(ctx transporthttp.Context) error {
	var req struct {
		Page     int `json:"page"`
		PageSize int `json:"page_size"`
	}
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	if req.Page < 1 {
		req.Page = 1
	}
	if req.PageSize < 1 {
		req.PageSize = 20
	}
	if req.PageSize > 100 {
		req.PageSize = 100
	}
	items, total, err := s.uc.Revisions(ctx, req.Page, req.PageSize)
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]legalRevisionView, 0, len(items))
	for i := range items {
		documents := make([]legalRevisionDocumentView, 0, len(items[i].Documents))
		for _, document := range items[i].Documents {
			documents = append(documents, legalRevisionDocumentView{
				Type: document.Type, Version: document.Version,
				ContentHash: document.ContentHash,
			})
		}
		views = append(views, legalRevisionView{
			Revision: items[i].Revision, PublishedAt: formatRFC3339(items[i].PublishedAt), Documents: documents,
		})
	}
	return success(ctx, map[string]any{
		"items":     views,
		"total":     total,
		"page":      req.Page,
		"page_size": req.PageSize,
		"has_next":  int64(req.Page*req.PageSize) < total,
	})
}

func (s *LegalDocumentService) Rollback(ctx transporthttp.Context) error {
	var req struct {
		Revision        int64 `json:"revision"`
		ExpectedVersion int64 `json:"expected_version"`
	}
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	snapshot, err := s.uc.Rollback(ctx, req.Revision, req.ExpectedVersion, nil)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toLegalDocumentSnapshotView(snapshot))
}

func toLegalDocumentSnapshotView(snapshot *biz.LegalDocumentSnapshot) legalDocumentSnapshotView {
	return legalDocumentSnapshotView{
		SchemaVersion: biz.LegalDocumentSchemaVersion,
		Revision:      snapshot.Revision,
		PublishedAt:   formatRFC3339(snapshot.PublishedAt),
		Documents:     snapshot.Documents,
	}
}

func formatRFC3339(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func legalDocumentETag(revision int64) string {
	return fmt.Sprintf(`"legal-v%d-%d"`, biz.LegalDocumentSchemaVersion, revision)
}

func mergePublishedLegalMetadata(draft, published []biz.LegalDocument) {
	for i := range draft {
		for _, item := range published {
			if draft[i].Type == item.Type {
				draft[i].Version = item.Version
				draft[i].ContentHash = item.ContentHash
				break
			}
		}
	}
}

func ifNoneMatchContains(header, etag string) bool {
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || candidate == etag || strings.TrimPrefix(candidate, "W/") == etag {
			return true
		}
	}
	return false
}

func emptyLegalDocumentTemplates() []biz.LegalDocument {
	emptyLocales := func() map[string]biz.LegalLocaleContent {
		return map[string]biz.LegalLocaleContent{
			"zh": {},
			"en": {},
		}
	}
	return []biz.LegalDocument{
		{Type: biz.LegalDocumentPrivacyPolicy, Locales: emptyLocales()},
		{Type: biz.LegalDocumentTermsOfService, Locales: emptyLocales()},
	}
}
