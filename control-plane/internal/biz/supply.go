package biz

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/google/uuid"
)

const (
	SupplyOutcomeSucceeded = "succeeded"
	SupplyOutcomeFailed    = "failed"
	SupplyOutcomeUnknown   = "unknown"
)

type SupplyProvider struct {
	Slug, Vendor              string
	Protocols                 []string
	BaseURLs                  map[string]string
	ID                        int64
	Name, Protocol, BaseURL   string
	APIKey, AvailableBalance  string
	APIKeyConfigured, Enabled bool
	CreatedAt, UpdatedAt      time.Time
}

type SupplyModel struct {
	EmployeeInputPrice, EmployeeOutputPrice, EmployeeCachedInputPrice *money.Decimal
	ID                                                                int64
	Slug, DisplayName                                                 string
	Offers                                                            []SupplyOffer
	CreatedAt, UpdatedAt                                              time.Time
}

type SupplyOffer struct {
	Protocols                       []string
	ID, ModelID, ProviderID         int64
	ProviderName, Protocol          string
	UpstreamModel                   string
	InputPrice, OutputPrice         money.Decimal
	CachedInputPrice                money.Decimal
	Weight                          int
	MaxInputTokens, MaxOutputTokens int64
	Enabled                         bool
	Version                         int64
	CreatedAt, UpdatedAt            time.Time
}

type SupplyLedgerEntry struct {
	ID, ProviderID             int64
	Kind, Amount, BalanceAfter string
	SettledCost                string
	IdempotencyKey             string
	ReservationID              string
	CreatedAt                  time.Time
}

// SupplyCatalog is the read-only data needed to project the global
// model directory without exposing provider credentials, balances, or costs.
type SupplyCatalog struct {
	Models          []SupplyModel
	ProviderEnabled map[int64]bool
	CanManage       bool
}

type SupplyReserveInput struct {
	APIKeyID              int64
	RequestID, Model      string
	Protocol              string
	MaxOutputTokens       *int64
	InputBound            *int64
	PreviousReservationID string
	PreviousStatus        uint16
	RequireAffinity       bool
}

type SupplyReservation struct {
	ReservationID                   string
	ProviderID, OfferID             int64
	Protocol, BaseURL, APIKey       string
	UpstreamModel                   string
	MaxInputTokens, MaxOutputTokens int64
	Attempt                         int
	AffinityVersion                 int64
	Replayed, Legacy                bool
}

type SupplySettleInput struct {
	ReservationID, RequestID                                string
	InputTokens, OutputTokens, CachedInputTokens            int64
	ReasoningTokens, CacheWrite5mTokens, CacheWrite1hTokens int64
	Outcome                                                 string
}

type SupplyClaimInput struct {
	ReservationID   string
	RequestID       string
	APIKeyID        int64
	AffinityVersion int64
}

type SupplyRepo interface {
	ListProviders(context.Context) ([]SupplyProvider, error)
	UpsertProvider(context.Context, SupplyProvider) (*SupplyProvider, error)
	CreditProvider(context.Context, int64, money.Decimal, string) (*SupplyLedgerEntry, error)
	ListLedger(context.Context, int64) ([]SupplyLedgerEntry, error)
	ListModels(context.Context) ([]SupplyModel, error)
	UpsertModel(context.Context, SupplyModel) (*SupplyModel, error)
	UpsertOffer(context.Context, SupplyOffer) (*SupplyOffer, error)
	Reserve(context.Context, SupplyReserveInput) (*SupplyReservation, error)
	Settle(context.Context, SupplySettleInput) error
}

type SupplyProjectionSource interface {
	SupplyProjection(context.Context) (bool, []string, map[string][]string, error)
}

type SupplyCacheRefresher interface {
	RefreshPlatform(context.Context) error
}

type SupplyUsecase struct {
	repo         SupplyRepo
	identities   *IdentityUsecase
	refresher    SupplyCacheRefresher
	allowedHosts string
}

func NewSupplyUsecase(repo SupplyRepo, identities *IdentityUsecase, refresher SupplyCacheRefresher, dataConf *conf.Data) *SupplyUsecase {
	allowedHosts := ""
	if dataConf != nil {
		allowedHosts = dataConf.ProviderUpstreamAllowedHosts
	}
	return &SupplyUsecase{repo: repo, identities: identities, refresher: refresher, allowedHosts: allowedHosts}
}

func (uc *SupplyUsecase) authorizeManagement(ctx context.Context, userID int64) error {
	if userID <= 0 || uc.identities == nil {
		return apierr.New(apierr.ValidationFailed, "user_id is required")
	}
	_, err := uc.identities.RequireAdmin(ctx, userID)
	return err
}

// ListCatalogModels returns the global model directory for any active member.
// Members receive only offers that are enabled together with their provider;
// management roles also receive disabled entries for administration UI.
func (uc *SupplyUsecase) ListCatalogModels(ctx context.Context, userID int64) (*SupplyCatalog, error) {
	if userID <= 0 || uc.identities == nil {
		return nil, apierr.New(apierr.ValidationFailed, "user_id is required")
	}
	identity, err := uc.identities.Resolve(ctx, userID)
	if err != nil {
		return nil, err
	}
	if identity == nil {
		return nil, apierr.New(apierr.PermissionDenied, "not an active user")
	}
	providers, err := uc.repo.ListProviders(ctx)
	if err != nil {
		return nil, err
	}
	models, err := uc.repo.ListModels(ctx)
	if err != nil {
		return nil, err
	}
	providerEnabled := make(map[int64]bool, len(providers))
	for _, provider := range providers {
		providerEnabled[provider.ID] = provider.Enabled
	}
	canManage := identity.Role == RoleAdmin
	if !canManage {
		visible := make([]SupplyModel, 0, len(models))
		for _, model := range models {
			offers := make([]SupplyOffer, 0, len(model.Offers))
			for _, offer := range model.Offers {
				if offer.Enabled && providerEnabled[offer.ProviderID] {
					offers = append(offers, offer)
				}
			}
			if len(offers) == 0 {
				continue
			}
			model.Offers = offers
			visible = append(visible, model)
		}
		models = visible
	}
	return &SupplyCatalog{Models: models, ProviderEnabled: providerEnabled, CanManage: canManage}, nil
}

func (uc *SupplyUsecase) ListProviders(ctx context.Context, userID int64) ([]SupplyProvider, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	return uc.repo.ListProviders(ctx)
}

func (uc *SupplyUsecase) UpsertProvider(ctx context.Context, userID int64, in SupplyProvider) (*SupplyProvider, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	in.Name, in.Protocol, in.BaseURL = strings.TrimSpace(in.Name), strings.TrimSpace(in.Protocol), strings.TrimSpace(in.BaseURL)
	if in.Name == "" {
		return nil, apierr.New(apierr.ValidationFailed, "name is required")
	}
	baseURLs := make(map[string]string, len(in.BaseURLs))
	for family, raw := range in.BaseURLs {
		raw = strings.TrimSpace(raw)
		if family != "openai" && family != "anthropic" && family != "gemini" {
			return nil, apierr.New(apierr.ValidationFailed, "base_urls contains an unknown protocol family")
		}
		if raw == "" {
			continue
		}
		if err := ValidateProviderUpstreamBaseURL(raw, uc.allowedHosts); err != nil {
			return nil, err
		}
		baseURLs[family] = raw
	}
	// Legacy clients supplied one protocol/base_url pair. Preserve that exact
	// family without inventing endpoints for any other protocol.
	if in.BaseURLs == nil && in.BaseURL != "" && (in.Protocol == "openai" || in.Protocol == "anthropic" || in.Protocol == "gemini") {
		if err := ValidateProviderUpstreamBaseURL(in.BaseURL, uc.allowedHosts); err != nil {
			return nil, err
		}
		baseURLs[in.Protocol] = in.BaseURL
	}
	if len(baseURLs) == 0 {
		return nil, apierr.New(apierr.ValidationFailed, "at least one provider base URL is required")
	}
	in.BaseURLs = baseURLs
	in.Protocols = SupplyProtocolsForBaseURLs(baseURLs)
	if in.Protocol == "" || baseURLs[in.Protocol] == "" {
		in.Protocol = firstSupplyProtocolFamily(baseURLs)
	}
	in.BaseURL = baseURLs[in.Protocol]
	if err := validateSupplyProvider(&in); err != nil {
		return nil, err
	}
	item, err := uc.repo.UpsertProvider(ctx, in)
	if err == nil && uc.refresher != nil {
		err = uc.refresher.RefreshPlatform(ctx)
	}
	return item, err
}

func SupplyProtocolsForBaseURLs(baseURLs map[string]string) []string {
	protocols := make([]string, 0, 5)
	if strings.TrimSpace(baseURLs["openai"]) != "" {
		protocols = append(protocols, "openai_chat_completions", "openai_responses", "openai_embeddings")
	}
	if strings.TrimSpace(baseURLs["anthropic"]) != "" {
		protocols = append(protocols, "anthropic_messages")
	}
	if strings.TrimSpace(baseURLs["gemini"]) != "" {
		protocols = append(protocols, "gemini_generate_content")
	}
	return protocols
}

func firstSupplyProtocolFamily(baseURLs map[string]string) string {
	for _, family := range []string{"openai", "anthropic", "gemini"} {
		if strings.TrimSpace(baseURLs[family]) != "" {
			return family
		}
	}
	return ""
}

func (uc *SupplyUsecase) CreditProvider(ctx context.Context, userID, providerID int64, amount money.Decimal, key string) (*SupplyLedgerEntry, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	if amount.Sign() <= 0 || strings.TrimSpace(key) == "" {
		return nil, apierr.New(apierr.ValidationFailed, "positive amount and idempotency_key are required")
	}
	return uc.repo.CreditProvider(ctx, providerID, amount, strings.TrimSpace(key))
}

func (uc *SupplyUsecase) ListLedger(ctx context.Context, userID, providerID int64) ([]SupplyLedgerEntry, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	return uc.repo.ListLedger(ctx, providerID)
}

func (uc *SupplyUsecase) ListModels(ctx context.Context, userID int64) ([]SupplyModel, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	return uc.repo.ListModels(ctx)
}

func (uc *SupplyUsecase) UpsertModel(ctx context.Context, userID int64, in SupplyModel) (*SupplyModel, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	in.Slug, in.DisplayName = strings.TrimSpace(in.Slug), strings.TrimSpace(in.DisplayName)
	if !logicalModelPattern.MatchString(in.Slug) || in.DisplayName == "" {
		return nil, apierr.New(apierr.ValidationFailed, "slug and display_name are required")
	}
	for _, price := range []*money.Decimal{in.EmployeeInputPrice, in.EmployeeOutputPrice, in.EmployeeCachedInputPrice} {
		if price == nil || price.Sign() < 0 {
			return nil, apierr.New(apierr.ValidationFailed, "explicit non-negative employee prices are required")
		}
	}
	item, err := uc.repo.UpsertModel(ctx, in)
	if err == nil && uc.refresher != nil {
		err = uc.refresher.RefreshPlatform(ctx)
	}
	return item, err
}

func (uc *SupplyUsecase) UpsertOffer(ctx context.Context, userID int64, in SupplyOffer) (*SupplyOffer, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.UpstreamModel) == "" || in.InputPrice.Sign() < 0 || in.OutputPrice.Sign() < 0 || in.CachedInputPrice.Sign() < 0 || in.MaxInputTokens <= 0 || in.MaxOutputTokens <= 0 {
		return nil, apierr.New(apierr.ValidationFailed, "valid model offer fields are required")
	}
	if err := validateSupplyOffer(&in); err != nil {
		return nil, err
	}
	item, err := uc.repo.UpsertOffer(ctx, in)
	if err == nil && uc.refresher != nil {
		err = uc.refresher.RefreshPlatform(ctx)
	}
	return item, err
}

func (uc *SupplyUsecase) ResetAffinity(ctx context.Context, userID, apiKeyID, modelID int64) (bool, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return false, err
	}
	if apiKeyID <= 0 || modelID <= 0 {
		return false, apierr.New(apierr.ValidationFailed, "key_id and model_id are required")
	}
	repo, ok := uc.repo.(interface {
		ResetAffinity(context.Context, int64, int64) (bool, error)
	})
	if !ok {
		return false, fmt.Errorf("supply affinity repository unavailable")
	}
	return repo.ResetAffinity(ctx, apiKeyID, modelID)
}

func (uc *SupplyUsecase) Reserve(ctx context.Context, in SupplyReserveInput) (*SupplyReservation, error) {
	if in.APIKeyID <= 0 || strings.TrimSpace(in.RequestID) == "" || strings.TrimSpace(in.Model) == "" || strings.TrimSpace(in.Protocol) == "" {
		return nil, apierr.New(apierr.ValidationFailed, "apikey_id, request_id, model and protocol are required")
	}
	if _, err := uuid.Parse(in.RequestID); err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "request_id must be a UUID")
	}
	if in.PreviousReservationID != "" {
		if _, err := uuid.Parse(in.PreviousReservationID); err != nil || (in.PreviousStatus != 429 && in.PreviousStatus != 503) {
			return nil, apierr.New(apierr.ValidationFailed, "previous reservation and status are invalid")
		}
	} else if in.PreviousStatus != 0 {
		return nil, apierr.New(apierr.ValidationFailed, "previous_reservation_id is required")
	}
	return uc.repo.Reserve(ctx, in)
}

func (uc *SupplyUsecase) Settle(ctx context.Context, in SupplySettleInput) error {
	if in.InputTokens < 0 || in.OutputTokens < 0 || in.CachedInputTokens < 0 || in.ReasoningTokens < 0 || in.CacheWrite5mTokens < 0 || in.CacheWrite1hTokens < 0 {
		return apierr.New(apierr.ValidationFailed, "token counts are invalid")
	}
	if in.Outcome != SupplyOutcomeSucceeded && in.Outcome != SupplyOutcomeFailed && in.Outcome != SupplyOutcomeUnknown {
		return apierr.New(apierr.ValidationFailed, "outcome is invalid")
	}
	return uc.repo.Settle(ctx, in)
}

func (uc *SupplyUsecase) Claim(ctx context.Context, in SupplyClaimInput) error {
	if in.APIKeyID <= 0 || in.AffinityVersion <= 0 {
		return apierr.New(apierr.ValidationFailed, "invalid claim")
	}
	if _, err := uuid.Parse(in.RequestID); err != nil {
		return apierr.New(apierr.ValidationFailed, "invalid claim request_id")
	}
	if _, err := uuid.Parse(in.ReservationID); err != nil {
		return apierr.New(apierr.ValidationFailed, "invalid claim reservation_id")
	}
	repo, ok := uc.repo.(interface {
		Claim(context.Context, SupplyClaimInput) error
	})
	if !ok {
		return fmt.Errorf("supply claim repository unavailable")
	}
	return repo.Claim(ctx, in)
}
