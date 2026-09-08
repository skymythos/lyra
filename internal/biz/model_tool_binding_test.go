package biz

import (
	"context"
	"reflect"
	"testing"
)

type modelToolCacheStub struct{ hydrateAllCalls int }

func (*modelToolCacheStub) OnAPIKeyChange(context.Context, int64)         {}
func (*modelToolCacheStub) OnWorkspaceChange(context.Context, int64)      {}
func (*modelToolCacheStub) RefreshWorkspace(context.Context, int64) error { return nil }
func (*modelToolCacheStub) HydrateBySecretHash(context.Context, string) (int64, bool, error) {
	return 0, false, nil
}
func (*modelToolCacheStub) DeleteByHashes(context.Context, int64, []string) {}
func (s *modelToolCacheStub) HydrateAll(context.Context) (int, error) {
	s.hydrateAllCalls++
	return 1, nil
}

func TestModelToolBindingIsExplicitAndRefreshesGatewaySnapshots(t *testing.T) {
	model := &CatalogModel{
		Slug: "gpt-bound", Family: "OpenAI", Status: "live",
		APIProtocols: []string{APIProtocolOpenAIChatCompletions}, ModalityOutput: []string{"text"}, BillingUnit: "per_1m_tokens",
	}
	repo := &modelToolBindingRepoStub{}
	cache := &modelToolCacheStub{}
	uc := NewModelToolBindingUsecase(repo, &modelAccessCatalogStub{models: []*CatalogModel{model}}, cache)

	items, err := uc.List(context.Background())
	if err != nil || len(items) != 1 || items[0].Enabled || !items[0].Eligible {
		t.Fatalf("initial list = %#v, err=%v", items, err)
	}
	item, err := uc.Set(context.Background(), model.Slug, ChatToolWebSearch, true)
	if err != nil || !item.Enabled || cache.hydrateAllCalls != 1 {
		t.Fatalf("set = %#v, err=%v, refreshes=%d", item, err, cache.hydrateAllCalls)
	}
	enabled, err := repo.IsEnabled(context.Background(), model.Slug, ChatToolWebSearch)
	if err != nil || !enabled {
		t.Fatalf("binding enabled=%v err=%v", enabled, err)
	}
}

func TestModelToolBindingRejectsProtocolIneligibleModel(t *testing.T) {
	model := &CatalogModel{
		Slug: "gemini-native", Family: "Google", Status: "live",
		APIProtocols: []string{APIProtocolGeminiGenerateContent}, ModalityOutput: []string{"text"}, BillingUnit: "per_1m_tokens",
	}
	uc := NewModelToolBindingUsecase(&modelToolBindingRepoStub{}, &modelAccessCatalogStub{models: []*CatalogModel{model}}, &modelToolCacheStub{})
	if _, err := uc.Set(context.Background(), model.Slug, ChatToolWebSearch, true); err == nil {
		t.Fatal("protocol-ineligible binding must be rejected")
	}
}

func TestModelToolBindingExposesAllManagedWebSearchProtocols(t *testing.T) {
	model := &CatalogModel{
		Slug: "multi-protocol", Family: "OpenAI", Status: "live",
		APIProtocols:   []string{APIProtocolOpenAIResponses, APIProtocolOpenAIChatCompletions, APIProtocolAnthropicMessages},
		ModalityOutput: []string{"text"}, BillingUnit: "per_1m_tokens",
	}
	uc := NewModelToolBindingUsecase(&modelToolBindingRepoStub{}, &modelAccessCatalogStub{models: []*CatalogModel{model}}, &modelToolCacheStub{})
	items, err := uc.List(context.Background())
	if err != nil || len(items) != 1 {
		t.Fatalf("items=%#v err=%v", items, err)
	}
	want := []string{APIProtocolOpenAIResponses, APIProtocolOpenAIChatCompletions, APIProtocolAnthropicMessages}
	if !items[0].Eligible || !reflect.DeepEqual(items[0].WebSearchAPIProtocols, want) {
		t.Fatalf("item=%#v want protocols=%#v", items[0], want)
	}
}
