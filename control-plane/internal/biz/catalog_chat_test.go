package biz

import (
	"context"
	"io"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type chatCatalogRepoStub struct {
	models []*CatalogModel
}

var _ CatalogRepo = chatCatalogRepoStub{}

func (s chatCatalogRepoStub) List(context.Context, ModelFilter) ([]*CatalogModel, error) {
	return s.models, nil
}

func (s chatCatalogRepoStub) Get(context.Context, string) (*CatalogModel, error) { return nil, nil }
func (s chatCatalogRepoStub) Top(context.Context, string, int) ([]*CatalogModel, error) {
	return nil, nil
}

func TestChatCapableExcludesModelsThatCanOutputImages(t *testing.T) {
	uc := NewCatalogUsecase(chatCatalogRepoStub{models: []*CatalogModel{
		{Slug: "gemini-image", Family: "Google", Status: "live", BillingUnit: "per_1m_tokens", ModalityOutput: []string{"text", "image"}},
		{Slug: "gemini-text", Family: "Google", Status: "live", BillingUnit: "per_1m_tokens", ModalityOutput: []string{"text"}},
	}}, nil, log.NewStdLogger(io.Discard))

	models, defaultSlug, err := uc.ChatCapable(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].Slug != "gemini-text" || defaultSlug != "gemini-text" {
		t.Fatalf("ChatCapable() = models=%v default=%q, want text-only model", models, defaultSlug)
	}
}

func TestChatCapableUsesAuthoritativePlatformCatalog(t *testing.T) {
	uc := NewCatalogUsecase(chatCatalogRepoStub{models: []*CatalogModel{
		{Slug: "claude-sonnet-5", Status: "live", BillingUnit: "per_1m_tokens", ModalityOutput: []string{"text"}, PublishTimestamp: 200},
		{Slug: "claude-sonnet-4-6", Status: "live", BillingUnit: "per_1m_tokens", ModalityOutput: []string{"text"}, PublishTimestamp: 100},
	}}, nil, log.NewStdLogger(io.Discard))

	models, defaultSlug, err := uc.ChatCapable(context.Background())
	if err != nil {
		t.Fatalf("ChatCapable error = %v", err)
	}
	if len(models) != 2 || models[0].Slug != "claude-sonnet-5" || models[1].Slug != "claude-sonnet-4-6" {
		t.Fatalf("ChatCapable() = models=%v default=%q, want both authoritative Platform models", models, defaultSlug)
	}
}

func TestChatCapableExcludesEmbeddingOnlyProtocol(t *testing.T) {
	uc := NewCatalogUsecase(chatCatalogRepoStub{models: []*CatalogModel{
		{Slug: "text-embedding-4", Family: "OpenAI", Status: "live", BillingUnit: "per_1m_tokens", ModalityOutput: []string{"text"}, APIProtocols: []string{APIProtocolOpenAIEmbeddings}},
		{Slug: "gpt-4.1", Family: "OpenAI", Status: "live", BillingUnit: "per_1m_tokens", ModalityOutput: []string{"text"}, APIProtocols: []string{APIProtocolOpenAIChatCompletions}},
	}}, nil, log.NewStdLogger(io.Discard))

	models, _, err := uc.ChatCapable(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].Slug != "gpt-4.1" {
		t.Fatalf("ChatCapable() = %v, want chat protocol model only", models)
	}
}
