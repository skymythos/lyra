package biz

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

const (
	LegalDocumentPrivacyPolicy  = "privacy_policy"
	LegalDocumentTermsOfService = "terms_of_service"
	LegalDocumentSchemaVersion  = 2
)

var (
	requiredLegalDocumentTypes = []string{LegalDocumentPrivacyPolicy, LegalDocumentTermsOfService}
	requiredLegalLocales       = []string{"zh", "en"}
	acceptedLegacyLegalLocales = map[string]struct{}{"ja": {}, "ko": {}}
	legalDocumentPlaceholders  = []string{"[Company Legal Name]", "[Company Address]", "[DPO or Representative Contact]"}

	// ErrLegalDocumentVersionConflict is returned by repository CAS operations.
	ErrLegalDocumentVersionConflict = errors.New("legal document draft version conflict")
)

type LegalLocaleContent struct {
	Title        string `json:"title"`
	BodyMarkdown string `json:"body_markdown"`
}

type LegalDocument struct {
	Type        string                        `json:"type"`
	Version     int64                         `json:"version,omitempty"`
	ContentHash string                        `json:"content_hash,omitempty"`
	Locales     map[string]LegalLocaleContent `json:"locales"`
}

type LegalDocumentDraft struct {
	Version   int64           `json:"draft_version"`
	Documents []LegalDocument `json:"documents"`
	UpdatedBy *int64          `json:"-"`
	UpdatedAt time.Time       `json:"updated_at"`
}

type LegalDocumentSnapshot struct {
	SchemaVersion int             `json:"schema_version"`
	Revision      int64           `json:"revision"`
	PublishedAt   time.Time       `json:"published_at"`
	Documents     []LegalDocument `json:"documents"`
	PublishedBy   *int64          `json:"-"`
}

// LegalDocumentVersion is the lightweight publication metadata used for
// periodic cache checks. It deliberately excludes document content.
type LegalDocumentVersion struct {
	Revision    int64
	PublishedAt time.Time
}

type LegalDocumentRepo interface {
	WithinTx(context.Context, func(LegalDocumentRepo) error) error
	GetDraft(context.Context) (*LegalDocumentDraft, error)
	SaveDraft(context.Context, []LegalDocument, int64, *int64) (*LegalDocumentDraft, error)
	CurrentVersion(context.Context) (*LegalDocumentVersion, error)
	Current(context.Context) (*LegalDocumentSnapshot, error)
	GetRevision(context.Context, int64) (*LegalDocumentSnapshot, error)
	ListRevisions(context.Context, int, int) ([]LegalDocumentSnapshot, int64, error)
	InsertRevision(context.Context, *LegalDocumentSnapshot) error
	EnsureNotificationIntent(context.Context, *LegalDocumentSnapshot) error
}

type LegalDocumentUsecase struct {
	repo LegalDocumentRepo
}

func NewLegalDocumentUsecase(repo LegalDocumentRepo) *LegalDocumentUsecase {
	return &LegalDocumentUsecase{repo: repo}
}

func (uc *LegalDocumentUsecase) Draft(ctx context.Context) (*LegalDocumentDraft, error) {
	draft, err := uc.repo.GetDraft(ctx)
	if draft != nil {
		draft.Documents = canonicalLegalDocuments(draft.Documents)
	}
	return draft, err
}

func (uc *LegalDocumentUsecase) Current(ctx context.Context) (*LegalDocumentSnapshot, error) {
	snapshot, err := uc.repo.Current(ctx)
	canonicalLegalDocumentSnapshot(snapshot)
	return snapshot, err
}

func (uc *LegalDocumentUsecase) CurrentVersion(ctx context.Context) (*LegalDocumentVersion, error) {
	return uc.repo.CurrentVersion(ctx)
}

func (uc *LegalDocumentUsecase) Revision(ctx context.Context, revision int64) (*LegalDocumentSnapshot, error) {
	if revision <= 0 {
		return nil, apierr.New(apierr.ValidationFailed, "revision must be positive")
	}
	snapshot, err := uc.repo.GetRevision(ctx, revision)
	canonicalLegalDocumentSnapshot(snapshot)
	return snapshot, err
}

func (uc *LegalDocumentUsecase) Revisions(ctx context.Context, page, pageSize int) ([]LegalDocumentSnapshot, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	items, total, err := uc.repo.ListRevisions(ctx, page, pageSize)
	for i := range items {
		canonicalLegalDocumentSnapshot(&items[i])
	}
	return items, total, err
}

func (uc *LegalDocumentUsecase) SaveDraft(ctx context.Context, documents []LegalDocument, expectedVersion int64, updatedBy *int64) (*LegalDocumentDraft, error) {
	if expectedVersion < 0 {
		return nil, apierr.New(apierr.ValidationFailed, "expected_version must not be negative")
	}
	normalized, err := normalizeAndValidateLegalDocuments(documents)
	if err != nil {
		return nil, err
	}
	draft, err := uc.repo.SaveDraft(ctx, normalized, expectedVersion, updatedBy)
	if errors.Is(err, ErrLegalDocumentVersionConflict) {
		return nil, apierr.New(apierr.Conflict, "legal document draft was updated by another editor")
	}
	return draft, err
}

func (uc *LegalDocumentUsecase) Publish(ctx context.Context, expectedVersion int64, publishedBy *int64) (*LegalDocumentSnapshot, error) {
	return uc.publish(ctx, expectedVersion, publishedBy, 0)
}

func (uc *LegalDocumentUsecase) Rollback(ctx context.Context, sourceRevision, expectedVersion int64, publishedBy *int64) (*LegalDocumentSnapshot, error) {
	if sourceRevision <= 0 {
		return nil, apierr.New(apierr.ValidationFailed, "revision must be positive")
	}
	return uc.publish(ctx, expectedVersion, publishedBy, sourceRevision)
}

func (uc *LegalDocumentUsecase) publish(ctx context.Context, expectedVersion int64, publishedBy *int64, sourceRevision int64) (*LegalDocumentSnapshot, error) {
	if expectedVersion <= 0 {
		return nil, apierr.New(apierr.ValidationFailed, "expected_version must be positive")
	}
	var published *LegalDocumentSnapshot
	err := uc.repo.WithinTx(ctx, func(repo LegalDocumentRepo) error {
		draft, err := repo.GetDraft(ctx)
		if err != nil {
			return err
		}
		if draft == nil {
			return apierr.New(apierr.ResourceNotFound, "legal document draft not found")
		}

		documents := draft.Documents
		if sourceRevision > 0 {
			source, err := repo.GetRevision(ctx, sourceRevision)
			if err != nil {
				return err
			}
			if source == nil {
				return apierr.New(apierr.ResourceNotFound, "legal document revision not found")
			}
			documents = source.Documents
		}
		normalized, err := normalizeAndValidateLegalDocuments(documents)
		if err != nil {
			return err
		}
		if err := validateNoLegalDocumentPlaceholders(normalized); err != nil {
			return err
		}

		current, err := repo.Current(ctx)
		if err != nil {
			return err
		}
		canonicalLegalDocumentSnapshot(current)
		if _, err := repo.SaveDraft(ctx, normalized, expectedVersion, publishedBy); err != nil {
			if errors.Is(err, ErrLegalDocumentVersionConflict) {
				return apierr.New(apierr.Conflict, "legal document draft was updated by another editor")
			}
			return err
		}

		revision := int64(1)
		if current != nil {
			revision = current.Revision + 1
		}
		published = &LegalDocumentSnapshot{
			SchemaVersion: LegalDocumentSchemaVersion,
			Revision:      revision,
			PublishedAt:   time.Now().UTC(),
			Documents:     buildPublishedLegalDocuments(normalized, current),
			PublishedBy:   publishedBy,
		}
		if err := repo.InsertRevision(ctx, published); err != nil {
			return err
		}
		return repo.EnsureNotificationIntent(ctx, published)
	})
	if err != nil {
		return nil, err
	}
	return published, nil
}

func validateNoLegalDocumentPlaceholders(documents []LegalDocument) error {
	for _, document := range documents {
		for _, content := range document.Locales {
			for _, placeholder := range legalDocumentPlaceholders {
				if strings.Contains(content.Title, placeholder) || strings.Contains(content.BodyMarkdown, placeholder) {
					return apierr.New(apierr.ValidationFailed, "legal document contains unresolved publication placeholders")
				}
			}
		}
	}
	return nil
}

func normalizeAndValidateLegalDocuments(documents []LegalDocument) ([]LegalDocument, error) {
	if len(documents) != len(requiredLegalDocumentTypes) {
		return nil, apierr.New(apierr.ValidationFailed, "draft must contain privacy_policy and terms_of_service")
	}
	seenTypes := make(map[string]bool, len(documents))
	out := cloneLegalDocuments(documents)
	for i := range out {
		doc := &out[i]
		if doc.Type != LegalDocumentPrivacyPolicy && doc.Type != LegalDocumentTermsOfService {
			return nil, apierr.New(apierr.ValidationFailed, "unsupported legal document type")
		}
		if seenTypes[doc.Type] {
			return nil, apierr.New(apierr.ValidationFailed, "duplicate legal document type")
		}
		seenTypes[doc.Type] = true
		for locale := range doc.Locales {
			if locale == "zh" || locale == "en" {
				continue
			}
			if _, ok := acceptedLegacyLegalLocales[locale]; !ok {
				return nil, apierr.New(apierr.ValidationFailed, "unsupported legal document locale")
			}
		}
		canonicalLocales := make(map[string]LegalLocaleContent, len(requiredLegalLocales))
		for _, locale := range requiredLegalLocales {
			content, ok := doc.Locales[locale]
			if !ok || strings.TrimSpace(content.Title) == "" || strings.TrimSpace(content.BodyMarkdown) == "" {
				return nil, apierr.New(apierr.ValidationFailed, "every legal locale requires title and body_markdown")
			}
			canonicalLocales[locale] = content
		}
		doc.Locales = canonicalLocales
		doc.Version = 0
		doc.ContentHash = ""
	}
	for _, documentType := range requiredLegalDocumentTypes {
		if !seenTypes[documentType] {
			return nil, apierr.New(apierr.ValidationFailed, "draft must contain privacy_policy and terms_of_service")
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Type < out[j].Type })
	return out, nil
}

func buildPublishedLegalDocuments(documents []LegalDocument, current *LegalDocumentSnapshot) []LegalDocument {
	previous := map[string]LegalDocument{}
	if current != nil {
		for _, doc := range canonicalLegalDocuments(current.Documents) {
			previous[doc.Type] = doc
		}
	}
	out := cloneLegalDocuments(documents)
	for i := range out {
		hash := legalDocumentContentHash(out[i])
		out[i].ContentHash = hash
		out[i].Version = 1
		if prev, ok := previous[out[i].Type]; ok {
			out[i].Version = prev.Version
			if prev.ContentHash != hash {
				out[i].Version++
			}
		}
	}
	return out
}

func canonicalLegalDocuments(documents []LegalDocument) []LegalDocument {
	out := cloneLegalDocuments(documents)
	for i := range out {
		locales := make(map[string]LegalLocaleContent, len(requiredLegalLocales))
		for _, locale := range requiredLegalLocales {
			if content, ok := out[i].Locales[locale]; ok {
				locales[locale] = content
			}
		}
		out[i].Locales = locales
		if out[i].Version > 0 {
			out[i].ContentHash = legalDocumentContentHash(out[i])
		}
	}
	return out
}

func canonicalLegalDocumentSnapshot(snapshot *LegalDocumentSnapshot) {
	if snapshot == nil {
		return
	}
	snapshot.SchemaVersion = LegalDocumentSchemaVersion
	snapshot.Documents = canonicalLegalDocuments(snapshot.Documents)
}

func legalDocumentContentHash(document LegalDocument) string {
	document.Version = 0
	document.ContentHash = ""
	raw, _ := json.Marshal(document)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func cloneLegalDocuments(documents []LegalDocument) []LegalDocument {
	out := make([]LegalDocument, len(documents))
	for i, document := range documents {
		out[i] = document
		out[i].Locales = make(map[string]LegalLocaleContent, len(document.Locales))
		for locale, content := range document.Locales {
			out[i].Locales[locale] = content
		}
	}
	return out
}
