package biz

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type legalDocumentFakeRepo struct {
	draft     *LegalDocumentDraft
	revisions []*LegalDocumentSnapshot
}

var _ LegalDocumentRepo = (*legalDocumentFakeRepo)(nil)

func (r *legalDocumentFakeRepo) WithinTx(_ context.Context, fn func(LegalDocumentRepo) error) error {
	return fn(r)
}

func (r *legalDocumentFakeRepo) GetDraft(context.Context) (*LegalDocumentDraft, error) {
	if r.draft == nil {
		return nil, nil
	}
	copy := *r.draft
	copy.Documents = cloneLegalDocuments(r.draft.Documents)
	return &copy, nil
}

func (r *legalDocumentFakeRepo) SaveDraft(_ context.Context, documents []LegalDocument, expectedVersion int64, updatedBy *int64) (*LegalDocumentDraft, error) {
	current := int64(0)
	if r.draft != nil {
		current = r.draft.Version
	}
	if current != expectedVersion {
		return nil, ErrLegalDocumentVersionConflict
	}
	r.draft = &LegalDocumentDraft{Version: current + 1, Documents: cloneLegalDocuments(documents), UpdatedBy: updatedBy, UpdatedAt: time.Now().UTC()}
	return r.GetDraft(context.Background())
}

func (r *legalDocumentFakeRepo) Current(context.Context) (*LegalDocumentSnapshot, error) {
	if len(r.revisions) == 0 {
		return nil, nil
	}
	copy := *r.revisions[len(r.revisions)-1]
	copy.Documents = cloneLegalDocuments(copy.Documents)
	return &copy, nil
}

func (r *legalDocumentFakeRepo) CurrentVersion(context.Context) (*LegalDocumentVersion, error) {
	if len(r.revisions) == 0 {
		return nil, nil
	}
	current := r.revisions[len(r.revisions)-1]
	return &LegalDocumentVersion{Revision: current.Revision, PublishedAt: current.PublishedAt}, nil
}

func (r *legalDocumentFakeRepo) GetRevision(_ context.Context, revision int64) (*LegalDocumentSnapshot, error) {
	for _, item := range r.revisions {
		if item.Revision == revision {
			copy := *item
			copy.Documents = cloneLegalDocuments(item.Documents)
			return &copy, nil
		}
	}
	return nil, nil
}

func (r *legalDocumentFakeRepo) ListRevisions(_ context.Context, page, pageSize int) ([]LegalDocumentSnapshot, int64, error) {
	start := (page - 1) * pageSize
	if start >= len(r.revisions) {
		return nil, int64(len(r.revisions)), nil
	}
	end := start + pageSize
	if end > len(r.revisions) {
		end = len(r.revisions)
	}
	out := make([]LegalDocumentSnapshot, 0, end-start)
	for i := len(r.revisions) - 1 - start; i >= len(r.revisions)-end; i-- {
		out = append(out, *r.revisions[i])
	}
	return out, int64(len(r.revisions)), nil
}

func (r *legalDocumentFakeRepo) InsertRevision(_ context.Context, snapshot *LegalDocumentSnapshot) error {
	copy := *snapshot
	copy.Documents = cloneLegalDocuments(snapshot.Documents)
	r.revisions = append(r.revisions, &copy)
	return nil
}

func (*legalDocumentFakeRepo) EnsureNotificationIntent(context.Context, *LegalDocumentSnapshot) error {
	return nil
}

func completeLegalDocuments() []LegalDocument {
	locales := func(prefix string) map[string]LegalLocaleContent {
		return map[string]LegalLocaleContent{
			"zh": {Title: prefix + " zh", BodyMarkdown: "body zh"},
			"en": {Title: prefix + " en", BodyMarkdown: "body en"},
		}
	}
	return []LegalDocument{
		{Type: LegalDocumentPrivacyPolicy, Locales: locales("privacy")},
		{Type: LegalDocumentTermsOfService, Locales: locales("terms")},
	}
}

func TestLegalDocumentSaveDraftCanonicalizesLegacyLocales(t *testing.T) {
	repo := &legalDocumentFakeRepo{}
	uc := NewLegalDocumentUsecase(repo)
	documents := completeLegalDocuments()
	for i := range documents {
		documents[i].Locales["ja"] = LegalLocaleContent{Title: "legacy ja", BodyMarkdown: "legacy"}
		documents[i].Locales["ko"] = LegalLocaleContent{Title: "legacy ko", BodyMarkdown: "legacy"}
	}

	draft, err := uc.SaveDraft(context.Background(), documents, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, document := range draft.Documents {
		if len(document.Locales) != 2 {
			t.Fatalf("canonical locales = %#v", document.Locales)
		}
	}
}

func TestLegalDocumentSaveDraftRequiresCompleteAtomicBundle(t *testing.T) {
	uc := NewLegalDocumentUsecase(&legalDocumentFakeRepo{})
	docs := completeLegalDocuments()[:1]
	_, err := uc.SaveDraft(context.Background(), docs, 0, nil)
	var appErr *apierr.AppError
	if !errors.As(err, &appErr) || appErr.Code != apierr.ValidationFailed {
		t.Fatalf("SaveDraft error = %v, want validation failure", err)
	}
}

func TestLegalDocumentDraftCASRejectsStaleWriter(t *testing.T) {
	uc := NewLegalDocumentUsecase(&legalDocumentFakeRepo{})
	if _, err := uc.SaveDraft(context.Background(), completeLegalDocuments(), 0, nil); err != nil {
		t.Fatal(err)
	}
	_, err := uc.SaveDraft(context.Background(), completeLegalDocuments(), 0, nil)
	var appErr *apierr.AppError
	if !errors.As(err, &appErr) || appErr.Code != apierr.Conflict {
		t.Fatalf("SaveDraft stale error = %v, want conflict", err)
	}
}

func TestLegalDocumentPublishIsImmutableAndVersionsOnlyChangedDocuments(t *testing.T) {
	repo := &legalDocumentFakeRepo{}
	uc := NewLegalDocumentUsecase(repo)
	draft, err := uc.SaveDraft(context.Background(), completeLegalDocuments(), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := uc.Publish(context.Background(), draft.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.Revision != 1 || first.Documents[0].Version != 1 || first.Documents[1].Version != 1 {
		t.Fatalf("first publish = %#v", first)
	}

	docs := cloneLegalDocuments(repo.draft.Documents)
	docs[0].Locales["en"] = LegalLocaleContent{Title: "changed", BodyMarkdown: "changed body"}
	draft, err = uc.SaveDraft(context.Background(), docs, repo.draft.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := uc.Publish(context.Background(), draft.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	if second.Revision != 2 || second.Documents[0].Version != 2 || second.Documents[1].Version != 1 {
		t.Fatalf("second publish versions = %#v", second.Documents)
	}
	if first.Documents[0].Locales["en"].Title != "privacy en" {
		t.Fatal("first published revision was mutated")
	}
}

func TestLegalDocumentRollbackPublishesANewRevision(t *testing.T) {
	repo := &legalDocumentFakeRepo{}
	uc := NewLegalDocumentUsecase(repo)
	draft, _ := uc.SaveDraft(context.Background(), completeLegalDocuments(), 0, nil)
	first, _ := uc.Publish(context.Background(), draft.Version, nil)
	docs := cloneLegalDocuments(repo.draft.Documents)
	docs[1].Locales["zh"] = LegalLocaleContent{Title: "new", BodyMarkdown: "new"}
	draft, _ = uc.SaveDraft(context.Background(), docs, repo.draft.Version, nil)
	_, _ = uc.Publish(context.Background(), draft.Version, nil)

	rolled, err := uc.Rollback(context.Background(), first.Revision, repo.draft.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rolled.Revision != 3 {
		t.Fatalf("rollback revision = %d, want 3", rolled.Revision)
	}
	if got := rolled.Documents[1].Locales["zh"].Title; got != "terms zh" {
		t.Fatalf("rollback content = %q", got)
	}
}

func TestLegalDocumentRollbackAcceptsLegacyFourLocaleRevision(t *testing.T) {
	repo := &legalDocumentFakeRepo{}
	uc := NewLegalDocumentUsecase(repo)
	draft, _ := uc.SaveDraft(context.Background(), completeLegalDocuments(), 0, nil)
	first, _ := uc.Publish(context.Background(), draft.Version, nil)
	for i := range first.Documents {
		first.Documents[i].Locales["ja"] = LegalLocaleContent{Title: "legacy ja", BodyMarkdown: "legacy"}
		first.Documents[i].Locales["ko"] = LegalLocaleContent{Title: "legacy ko", BodyMarkdown: "legacy"}
	}
	draft, _ = uc.SaveDraft(context.Background(), completeLegalDocuments(), repo.draft.Version, nil)
	_, _ = uc.Publish(context.Background(), draft.Version, nil)

	rolled, err := uc.Rollback(context.Background(), first.Revision, repo.draft.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, document := range rolled.Documents {
		if len(document.Locales) != 2 {
			t.Fatalf("rolled locales = %#v", document.Locales)
		}
	}
}

func TestLegalDocumentDraftAllowsButPublishRejectsKnownPlaceholders(t *testing.T) {
	repo := &legalDocumentFakeRepo{}
	uc := NewLegalDocumentUsecase(repo)
	documents := completeLegalDocuments()
	content := documents[0].Locales["en"]
	content.BodyMarkdown = "Operated by [Company Legal Name]"
	documents[0].Locales["en"] = content
	draft, err := uc.SaveDraft(context.Background(), documents, 0, nil)
	if err != nil {
		t.Fatalf("placeholder should be allowed in draft: %v", err)
	}
	_, err = uc.Publish(context.Background(), draft.Version, nil)
	var appErr *apierr.AppError
	if !errors.As(err, &appErr) || appErr.Code != apierr.ValidationFailed {
		t.Fatalf("Publish placeholder error = %v, want validation failure", err)
	}
	if len(repo.revisions) != 0 {
		t.Fatal("placeholder content was published")
	}
}
