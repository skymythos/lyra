package biz

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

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
	CatalogRevision           string `json:"-"`
}

type SupplyModel struct {
	EmployeeInputPrice, EmployeeOutputPrice, EmployeeCachedInputPrice *money.Decimal
	EmployeeCacheWritePrice                                           *money.Decimal
	EmployeeCacheWritePriceSet                                        bool
	EmployeeCacheWriteFlatPrice                                       *money.Decimal
	EmployeeCacheWriteFlatPriceSet                                    bool
	EmployeeCacheWrite5mPrice, EmployeeCacheWrite1hPrice              *money.Decimal
	EmployeeCacheWrite30mPrice, EmployeeCacheWrite12hPrice            *money.Decimal
	EmployeeCacheWrite5mPriceSet, EmployeeCacheWrite1hPriceSet        bool
	EmployeeCacheWrite30mPriceSet, EmployeeCacheWrite12hPriceSet      bool
	ID                                                                int64
	Slug, DisplayName                                                 string
	Modalities                                                        []string
	// ExposedProtocols is nil when unset; an empty slice explicitly exposes none.
	ExposedProtocols []string
	// ExposedProtocolsSet distinguishes an explicit null reset from an omitted update.
	ExposedProtocolsSet bool
	// ContextWindow is the operator-declared context window in tokens.
	// Zero means "follow the bound offers' input limits" (legacy behavior).
	ContextWindow int64
	// Manufacturer names the model's original creator; empty means
	// unidentified. Source records how it was set (prefix/rule/manual).
	Manufacturer, ManufacturerSource string
	Offers                           []SupplyOffer
	CreatedAt, UpdatedAt             time.Time
}

type SupplyOffer struct {
	Protocols                                    []string
	ID, ModelID, ProviderID                      int64
	ProviderName, Protocol                       string
	UpstreamModel                                string
	InputPrice, OutputPrice                      money.Decimal
	CachedInputPrice                             money.Decimal
	CacheWritePrice                              *money.Decimal
	CacheWritePriceSet                           bool
	CacheWriteFlatPrice                          *money.Decimal
	CacheWriteFlatPriceSet                       bool
	CacheWritePricingContract                    string
	CacheWritePricingContractSet                 bool
	CacheWrite5mPrice, CacheWrite1hPrice         *money.Decimal
	CacheWrite30mPrice, CacheWrite12hPrice       *money.Decimal
	CacheWrite5mPriceSet, CacheWrite1hPriceSet   bool
	CacheWrite30mPriceSet, CacheWrite12hPriceSet bool
	Weight                                       int
	MaxInputTokens, MaxOutputTokens              int64
	MaxBillableInputTokens                       *int64
	Enabled                                      bool
	Version                                      int64
	CreatedAt, UpdatedAt                         time.Time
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
	ContractVersion       int
	CandidateProtocols    []string
	Stream                bool
	ConversionContract    string
	CacheWriteTTL         string
	BudgetMode            string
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
	ContractVersion                 int
	EntryProtocol, UpstreamProtocol string
	Stream                          bool
	ConversionContract              string
	ReservationID                   string
	ProviderID, OfferID             int64
	Protocol, BaseURL, APIKey       string
	UpstreamModel                   string
	MaxInputTokens, MaxOutputTokens int64
	BudgetMode                      string
	Attempt                         int
	AffinityVersion                 int64
	Replayed, Legacy                bool
}

type SupplySettleInput struct {
	ReservationID, RequestID                                string
	InputTokens, OutputTokens, CachedInputTokens            int64
	ReasoningTokens, CacheWrite5mTokens, CacheWrite1hTokens int64
	CacheWriteTokens                                        int64
	CacheWrite30mTokens, CacheWrite12hTokens                int64
	ProviderUsage                                           json.RawMessage
	Outcome                                                 string
}

type SupplyClaimInput struct {
	ReservationID   string
	RequestID       string
	APIKeyID        int64
	AffinityVersion int64
}

// ChatSupplyTarget is the direct provider endpoint a console chat stream
// calls. The API key is the provider's own upstream credential, decrypted at
// selection time; chat never touches member API keys, budget reservations, or
// usage settlement.
type ChatSupplyTarget struct {
	ProviderID, OfferID int64
	Protocol            string
	BaseURL, APIKey     string
	UpstreamModel       string
}

// ChatSupplySelector resolves the direct provider target for one chat request
// protocol (for example "openai_chat_completions" or "anthropic_messages").
// Console chat is an unmetered playground: selection only reads the offer and
// provider rows.
type ChatSupplySelector interface {
	SelectChatSupply(ctx context.Context, modelSlug, protocol string) (*ChatSupplyTarget, error)
}

// ChatSupplyPinSelector optionally restricts console chat to one provider so
// the playground can test a specific supplier instead of the highest-weight offer.
type ChatSupplyPinSelector interface {
	SelectChatSupplyForProvider(ctx context.Context, modelSlug, protocol string, providerID int64) (*ChatSupplyTarget, error)
}

type SupplyRepo interface {
	ListProviders(context.Context) ([]SupplyProvider, error)
	UpsertProvider(context.Context, SupplyProvider) (*SupplyProvider, error)
	CreditProvider(context.Context, int64, money.Decimal, string) (*SupplyLedgerEntry, error)
	AdjustProvider(context.Context, int64, money.Decimal, string) (*SupplyLedgerEntry, error)
	ListLedger(context.Context, int64) ([]SupplyLedgerEntry, error)
	ListModels(context.Context) ([]SupplyModel, error)
	GetModel(context.Context, int64) (*SupplyModel, error)
	UpsertModel(context.Context, SupplyModel) (*SupplyModel, error)
	UpsertOffer(context.Context, SupplyOffer) (*SupplyOffer, error)
	SetOfferEnabled(context.Context, int64, bool) (*SupplyOffer, error)
	CountProviderOffers(context.Context, int64) (int64, error)
	CountProviderLedger(context.Context, int64) (int64, error)
	CountModelOffers(context.Context, int64) (int64, error)
	CountOfferReservations(context.Context, int64) (int64, error)
	DeleteProvider(context.Context, int64) error
	DeleteModel(context.Context, int64) error
	DeleteOffer(context.Context, int64) error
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
	repo       SupplyRepo
	identities *IdentityUsecase
	refresher  SupplyCacheRefresher
	// manufacturerRules comes from configs/manufacturers.yaml; nil disables
	// inference (empty manufacturer, source stays empty).
	manufacturerRules []ManufacturerRule
}

func NewSupplyUsecase(repo SupplyRepo, identities *IdentityUsecase, refresher SupplyCacheRefresher, manufacturerRules []ManufacturerRule) *SupplyUsecase {
	return &SupplyUsecase{repo: repo, identities: identities, refresher: refresher, manufacturerRules: manufacturerRules}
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

// ProviderAPIKey reveals one provider's decrypted upstream credential so the
// console can display it to administrators; only management roles may call it.
func (uc *SupplyUsecase) ProviderAPIKey(ctx context.Context, userID, providerID int64) (string, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return "", err
	}
	repo, ok := uc.repo.(SupplyCatalogRepo)
	if !ok {
		return "", fmt.Errorf("supply provider repository unavailable")
	}
	provider, err := repo.ProviderCredentials(ctx, providerID)
	if err != nil {
		return "", err
	}
	if provider == nil {
		return "", apierr.New(apierr.ResourceNotFound, "provider not found")
	}
	return provider.APIKey, nil
}

func (uc *SupplyUsecase) UpsertProvider(ctx context.Context, userID int64, in SupplyProvider) (*SupplyProvider, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	in.Name, in.Protocol, in.BaseURL = strings.TrimSpace(in.Name), strings.TrimSpace(in.Protocol), strings.TrimSpace(in.BaseURL)
	if in.Name == "" {
		return nil, apierr.New(apierr.ValidationFailed, "name is required")
	}
	// Clients that predate the vendor field send it blank; normalize instead of
	// letting the data layer overwrite a stored vendor with an empty string.
	in.Vendor = strings.TrimSpace(in.Vendor)
	if in.Vendor == "" {
		in.Vendor = "custom"
	}
	baseURLs := make(map[string]string, len(in.BaseURLs))
	for family, raw := range in.BaseURLs {
		raw = strings.TrimSpace(raw)
		if family != "openai" && family != "anthropic" && family != "gemini" && family != "typesafe" {
			return nil, apierr.New(apierr.ValidationFailed, "base_urls contains an unknown protocol family")
		}
		if raw == "" {
			continue
		}
		if err := ValidateProviderUpstreamBaseURL(raw); err != nil {
			return nil, err
		}
		baseURLs[family] = raw
	}
	// Legacy clients supplied one protocol/base_url pair. Preserve that exact
	// family without inventing endpoints for any other protocol.
	if in.BaseURLs == nil && in.BaseURL != "" && (in.Protocol == "openai" || in.Protocol == "anthropic" || in.Protocol == "gemini" || in.Protocol == "typesafe") {
		if err := ValidateProviderUpstreamBaseURL(in.BaseURL); err != nil {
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
	if strings.TrimSpace(baseURLs["typesafe"]) != "" {
		protocols = append(protocols, "typesafe_systemone")
	}
	return protocols
}

// DeriveOfferProtocols computes the default protocol set for a manual offer.
func DeriveOfferProtocols(baseURLs map[string]string, upstreamModel string) []string {
	return narrowEmbeddingProtocols(SupplyProtocolsForBaseURLs(baseURLs), upstreamModel)
}

// intersectSupplyProtocols keeps the protocols present in both lists,
// preserving allowed's order so stored sets stay canonical.
func intersectSupplyProtocols(allowed, selected []string) []string {
	want := make(map[string]bool, len(selected))
	for _, protocol := range selected {
		want[protocol] = true
	}
	out := make([]string, 0, len(allowed))
	for _, protocol := range allowed {
		if want[protocol] {
			out = append(out, protocol)
		}
	}
	return out
}

// narrowEmbeddingProtocols restricts embedding-named models to the embeddings
// protocol because embedding endpoints speak no chat protocol. Providers
// without an OpenAI base URL keep the full derived set.
func narrowEmbeddingProtocols(protocols []string, modelName string) []string {
	if !strings.Contains(strings.ToLower(modelName), "embedding") {
		return protocols
	}
	for _, protocol := range protocols {
		if protocol == "openai_embeddings" {
			return []string{protocol}
		}
	}
	return protocols
}

func firstSupplyProtocolFamily(baseURLs map[string]string) string {
	for _, family := range []string{"openai", "anthropic", "gemini", "typesafe"} {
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
	entry, err := uc.repo.CreditProvider(ctx, providerID, amount, strings.TrimSpace(key))
	// The snapshot projection drops zero-balance providers, so a top-up must
	// rebuild it for the provider's models to return to the gateway list.
	if err == nil && uc.refresher != nil {
		err = uc.refresher.RefreshPlatform(ctx)
	}
	return entry, err
}

// AdjustProvider sets the recorded balance to an exact target, e.g. the
// amount reported by the upstream balance probe. The repo computes the
// signed delta atomically and records it as an audited 'adjustment' entry.
func (uc *SupplyUsecase) AdjustProvider(ctx context.Context, userID, providerID int64, target money.Decimal, key string) (*SupplyLedgerEntry, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	if target.Sign() < 0 || strings.TrimSpace(key) == "" {
		return nil, apierr.New(apierr.ValidationFailed, "a non-negative target balance and idempotency_key are required")
	}
	entry, err := uc.repo.AdjustProvider(ctx, providerID, target, strings.TrimSpace(key))
	if err == nil && uc.refresher != nil {
		err = uc.refresher.RefreshPlatform(ctx)
	}
	return entry, err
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
	// A provided manufacturer is a manual edit; new models without one get
	// the inferred default so the catalog is labeled without operator work.
	in.Manufacturer = strings.TrimSpace(in.Manufacturer)
	if len(in.Manufacturer) > 64 {
		return nil, apierr.New(apierr.ValidationFailed, "manufacturer must be at most 64 characters")
	}
	if in.Manufacturer != "" {
		in.ManufacturerSource = ManufacturerSourceManual
	} else if in.ID == 0 {
		in.Manufacturer, in.ManufacturerSource = uc.InferManufacturer(in.Slug, in.Slug)
	}
	for _, price := range []*money.Decimal{in.EmployeeInputPrice, in.EmployeeOutputPrice, in.EmployeeCachedInputPrice} {
		if price == nil || price.Sign() < 0 {
			return nil, apierr.New(apierr.ValidationFailed, "explicit non-negative employee prices are required")
		}
	}
	if in.EmployeeCacheWritePrice != nil && in.EmployeeCacheWritePrice.Sign() < 0 {
		return nil, apierr.New(apierr.ValidationFailed, "cache write price cannot be negative")
	}
	if in.EmployeeCacheWriteFlatPrice != nil && in.EmployeeCacheWriteFlatPrice.Sign() < 0 {
		return nil, apierr.New(apierr.ValidationFailed, "flat cache write price cannot be negative")
	}
	for _, price := range []*money.Decimal{in.EmployeeCacheWrite5mPrice, in.EmployeeCacheWrite1hPrice, in.EmployeeCacheWrite30mPrice, in.EmployeeCacheWrite12hPrice} {
		if price != nil && price.Sign() < 0 {
			return nil, apierr.New(apierr.ValidationFailed, "TTL cache write price cannot be negative")
		}
	}
	// An omitted modality list on update keeps the stored value; an explicit
	// empty list still means text-only.
	if in.Modalities == nil && in.ID != 0 {
		existing, err := uc.repo.GetModel(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		in.Modalities = existing.Modalities
	}
	if err := validateExposedProtocols(in.ExposedProtocols); err != nil {
		return nil, err
	}
	if err := validateSupplyContextWindow(in.ContextWindow); err != nil {
		return nil, err
	}
	var err error
	if in.Modalities, err = normalizeSupplyModalities(in.Modalities); err != nil {
		return nil, err
	}
	item, err := uc.repo.UpsertModel(ctx, in)
	if err == nil && uc.refresher != nil {
		err = uc.refresher.RefreshPlatform(ctx)
	}
	return item, err
}

var SupplyModalities = []string{"text", "image", "file", "audio", "video"}

// SupplyContextWindowChoices is the selectable context window preset list,
// aligned with the console's 16K/64K/128K/256K/1M segmented bar. Zero is
// always valid and means "follow the bound offers' input limits".
var SupplyContextWindowChoices = []int64{0, 16000, 64000, 128000, 256000, 1000000}

func validateSupplyContextWindow(value int64) error {
	for _, choice := range SupplyContextWindowChoices {
		if value == choice {
			return nil
		}
	}
	return apierr.New(apierr.ValidationFailed, "context_window must be 0 or one of 16000, 64000, 128000, 256000, 1000000")
}

// normalizeSupplyModalities validates the modality set; empty means text-only.
func normalizeSupplyModalities(values []string) ([]string, error) {
	if len(values) == 0 {
		return []string{"text"}, nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		valid := false
		for _, supported := range SupplyModalities {
			if value == supported {
				valid = true
			}
		}
		if !valid || seen[value] {
			return nil, apierr.New(apierr.ValidationFailed, "unsupported or duplicate modality")
		}
		seen[value] = true
		out = append(out, value)
	}
	return out, nil
}

func (uc *SupplyUsecase) UpsertOffer(ctx context.Context, userID int64, in SupplyOffer) (*SupplyOffer, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	if err := validateSupplyOfferPurchase(in); err != nil {
		return nil, err
	}
	// The provider's base URLs define the full protocol set the upstream can
	// serve; an operator-supplied list narrows it to the subset this model
	// actually speaks. An empty list keeps the full derived set so legacy
	// clients behave exactly as before.
	protocols, err := uc.offerProtocols(ctx, in.ProviderID, in.UpstreamModel, in.Protocols)
	if err != nil {
		return nil, err
	}
	if len(in.Protocols) > 0 {
		protocols = intersectSupplyProtocols(protocols, in.Protocols)
		if len(protocols) == 0 {
			return nil, apierr.New(apierr.ValidationFailed, "selected protocols are not served by the provider's configured base URLs")
		}
	}
	in.Protocols = protocols
	if err := validateSupplyOffer(&in); err != nil {
		return nil, err
	}
	item, err := uc.repo.UpsertOffer(ctx, in)
	if err == nil && uc.refresher != nil {
		err = uc.refresher.RefreshPlatform(ctx)
	}
	return item, err
}

func validateSupplyOfferPurchase(in SupplyOffer) error {
	if strings.TrimSpace(in.UpstreamModel) == "" || in.InputPrice.Sign() < 0 || in.OutputPrice.Sign() < 0 || in.CachedInputPrice.Sign() < 0 || in.MaxInputTokens <= 0 || in.MaxOutputTokens <= 0 {
		return apierr.New(apierr.ValidationFailed, "valid model offer fields are required")
	}
	if in.CacheWritePrice != nil && in.CacheWritePrice.Sign() < 0 {
		return apierr.New(apierr.ValidationFailed, "cache write price cannot be negative")
	}
	if in.CacheWriteFlatPrice != nil && in.CacheWriteFlatPrice.Sign() < 0 {
		return apierr.New(apierr.ValidationFailed, "flat cache write price cannot be negative")
	}
	for _, price := range []*money.Decimal{in.CacheWrite5mPrice, in.CacheWrite1hPrice, in.CacheWrite30mPrice, in.CacheWrite12hPrice} {
		if price != nil && price.Sign() < 0 {
			return apierr.New(apierr.ValidationFailed, "TTL cache write price cannot be negative")
		}
	}
	if in.CacheWritePricingContract != "" && in.CacheWritePricingContract != "flat_total_v1" && in.CacheWritePricingContract != "ttl_split_v1" {
		return apierr.New(apierr.ValidationFailed, "unsupported cache write pricing contract")
	}
	for _, protocol := range in.Protocols {
		if protocol == "openai_decisions" || protocol == "typesafe_systemone" {
			if in.MaxBillableInputTokens == nil || *in.MaxBillableInputTokens <= 0 || in.OutputPrice.Sign() != 0 {
				return apierr.New(apierr.ValidationFailed, "decision offers require an explicit billable input ceiling and zero output price")
			}
			if protocol == "openai_decisions" && in.CacheWritePrice == nil {
				return apierr.New(apierr.ValidationFailed, "OpenAI Decisions requires an explicit 30m cache-write purchase price")
			}
		}
	}
	return nil
}

// offerProtocols resolves the provider's configured base URLs and derives the
// offer's protocol set from them. The derivation needs the catalog-capable
// repository because the base repo surface carries no provider lookup.
func (uc *SupplyUsecase) offerProtocols(ctx context.Context, providerID int64, upstreamModel string, requested []string) ([]string, error) {
	repo, ok := uc.repo.(SupplyCatalogRepo)
	if !ok {
		return nil, fmt.Errorf("supply provider repository unavailable")
	}
	provider, err := repo.ProviderCredentials(ctx, providerID)
	if err != nil {
		return nil, err
	}
	if provider == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "provider not found")
	}
	protocols := deriveSelectableOfferProtocols(provider.BaseURLs, upstreamModel, requested)
	if len(protocols) == 0 {
		return nil, apierr.New(apierr.ValidationFailed, "provider does not configure any upstream base URL")
	}
	return protocols, nil
}

func deriveSelectableOfferProtocols(baseURLs map[string]string, upstreamModel string, requested []string) []string {
	if len(requested) == 0 {
		return DeriveOfferProtocols(baseURLs, upstreamModel)
	}
	protocols := SupplyProtocolsForBaseURLs(baseURLs)
	for _, protocol := range requested {
		if protocol == "openai_decisions" && strings.TrimSpace(baseURLs["openai"]) != "" {
			protocols = append(protocols, protocol)
		}
	}
	return protocols
}

// SetOfferEnabled toggles a procurement quote through a dedicated path so a
// status flip never rewrites pricing or routing fields.
func (uc *SupplyUsecase) SetOfferEnabled(ctx context.Context, userID, offerID int64, enabled bool) (*SupplyOffer, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	if offerID <= 0 {
		return nil, apierr.New(apierr.ValidationFailed, "offer id is required")
	}
	item, err := uc.repo.SetOfferEnabled(ctx, offerID, enabled)
	if err == nil && uc.refresher != nil {
		err = uc.refresher.RefreshPlatform(ctx)
	}
	return item, err
}

// DeleteProvider removes a supply provider. Providers with procurement quotes
// or ledger history are kept because both are financial audit trails.
func (uc *SupplyUsecase) DeleteProvider(ctx context.Context, userID, providerID int64) error {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return err
	}
	offers, err := uc.repo.CountProviderOffers(ctx, providerID)
	if err != nil {
		return err
	}
	if offers > 0 {
		return apierr.New(apierr.ProviderHasOffers, "provider still has offers; delete all offers first")
	}
	ledger, err := uc.repo.CountProviderLedger(ctx, providerID)
	if err != nil {
		return err
	}
	if ledger > 0 {
		return apierr.New(apierr.ProviderHasLedger, "provider has fund ledger records and cannot be deleted")
	}
	if err := uc.repo.DeleteProvider(ctx, providerID); err != nil {
		return err
	}
	if uc.refresher != nil {
		return uc.refresher.RefreshPlatform(ctx)
	}
	return nil
}

// DeleteModel removes a logical model once no procurement quotes reference it.
func (uc *SupplyUsecase) DeleteModel(ctx context.Context, userID, modelID int64) error {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return err
	}
	offers, err := uc.repo.CountModelOffers(ctx, modelID)
	if err != nil {
		return err
	}
	if offers > 0 {
		return apierr.New(apierr.ModelHasOffers, "model still has offers; delete all offers first")
	}
	if err := uc.repo.DeleteModel(ctx, modelID); err != nil {
		return err
	}
	if uc.refresher != nil {
		return uc.refresher.RefreshPlatform(ctx)
	}
	return nil
}

// DeleteOffer removes a procurement quote. Quotes referenced by reservation or
// settlement history are kept; disable them instead.
func (uc *SupplyUsecase) DeleteOffer(ctx context.Context, userID, offerID int64) error {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return err
	}
	reservations, err := uc.repo.CountOfferReservations(ctx, offerID)
	if err != nil {
		return err
	}
	if reservations > 0 {
		return apierr.New(apierr.OfferHasRecords, "offer has reservation or settlement records; disable it instead of deleting")
	}
	if err := uc.repo.DeleteOffer(ctx, offerID); err != nil {
		return err
	}
	if uc.refresher != nil {
		return uc.refresher.RefreshPlatform(ctx)
	}
	return nil
}

func (uc *SupplyUsecase) Reserve(ctx context.Context, in SupplyReserveInput) (*SupplyReservation, error) {
	if in.APIKeyID <= 0 || strings.TrimSpace(in.RequestID) == "" || strings.TrimSpace(in.Model) == "" || strings.TrimSpace(in.Protocol) == "" {
		return nil, apierr.New(apierr.ValidationFailed, "apikey_id, request_id, model and protocol are required")
	}
	if in.ContractVersion == 2 {
		if err := ValidateSupplyReserveV2(in); err != nil {
			return nil, err
		}
	} else if in.ContractVersion != 0 && in.ContractVersion != 1 {
		return nil, apierr.New(apierr.ValidationFailed, "invalid contract version")
	} else if in.CacheWriteTTL != "" || in.BudgetMode != "" {
		return nil, apierr.New(apierr.ValidationFailed, "decision budget fields require a v2 reservation")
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
	if in.InputTokens < 0 || in.OutputTokens < 0 || in.CachedInputTokens < 0 || in.ReasoningTokens < 0 || in.CacheWrite5mTokens < 0 || in.CacheWrite1hTokens < 0 || in.CacheWriteTokens < 0 || in.CacheWrite30mTokens < 0 || in.CacheWrite12hTokens < 0 {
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

func validateExposedProtocols(protocols []string) error {
	seen := make(map[string]bool, len(protocols))
	for _, protocol := range protocols {
		switch protocol {
		case "openai_chat_completions", "openai_responses", "openai_embeddings", "anthropic_messages", "gemini_generate_content", "openai_decisions", "typesafe_systemone":
		default:
			return apierr.New(apierr.ValidationFailed, "invalid exposed protocol")
		}
		if seen[protocol] {
			return apierr.New(apierr.ValidationFailed, "duplicate exposed protocol")
		}
		seen[protocol] = true
	}
	return nil
}

func isNativeSupplyProtocol(protocol string) bool {
	switch protocol {
	case "openai_chat_completions", "openai_responses", "openai_embeddings", "anthropic_messages", "gemini_generate_content":
		return true
	}
	return false
}
