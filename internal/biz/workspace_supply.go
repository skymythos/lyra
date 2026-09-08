package biz

import (
	"context"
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

type WorkspaceSupplyProvider struct {
	ID, WorkspaceID           int64
	Name, Protocol, BaseURL   string
	APIKey, AvailableBalance  string
	APIKeyConfigured, Enabled bool
	CreatedAt, UpdatedAt      time.Time
}

type WorkspaceSupplyModel struct {
	ID, WorkspaceID      int64
	Slug, DisplayName    string
	Offers               []WorkspaceSupplyOffer
	CreatedAt, UpdatedAt time.Time
}

type WorkspaceSupplyOffer struct {
	ID, WorkspaceID, ModelID, ProviderID int64
	ProviderName, Protocol               string
	UpstreamModel                        string
	InputPrice, OutputPrice              money.Decimal
	CachedInputPrice                     money.Decimal
	Priority                             int
	MaxInputTokens, MaxOutputTokens      int64
	Enabled                              bool
	Version                              int64
	CreatedAt, UpdatedAt                 time.Time
}

type WorkspaceSupplyLedgerEntry struct {
	ID, WorkspaceID, ProviderID int64
	Kind, Amount, BalanceAfter  string
	SettledCost                 string
	IdempotencyKey              string
	ReservationID               string
	CreatedAt                   time.Time
}

type WorkspaceSupplyReserveInput struct {
	WorkspaceID, APIKeyID int64
	RequestID, Model      string
	Protocol              string
	MaxOutputTokens       *int64
	InputBound            *int64
}

type WorkspaceSupplyReservation struct {
	ReservationID                   string
	ProviderID, OfferID             int64
	Protocol, BaseURL, APIKey       string
	UpstreamModel                   string
	MaxInputTokens, MaxOutputTokens int64
	Replayed, Legacy                bool
}

type WorkspaceSupplySettleInput struct {
	ReservationID, RequestID                                string
	WorkspaceID                                             int64
	InputTokens, OutputTokens, CachedInputTokens            int64
	ReasoningTokens, CacheWrite5mTokens, CacheWrite1hTokens int64
	Outcome                                                 string
}

type WorkspaceSupplyRepo interface {
	ListProviders(context.Context, int64) ([]WorkspaceSupplyProvider, error)
	UpsertProvider(context.Context, WorkspaceSupplyProvider) (*WorkspaceSupplyProvider, error)
	CreditProvider(context.Context, int64, int64, money.Decimal, string) (*WorkspaceSupplyLedgerEntry, error)
	ListLedger(context.Context, int64, int64) ([]WorkspaceSupplyLedgerEntry, error)
	ListModels(context.Context, int64) ([]WorkspaceSupplyModel, error)
	UpsertModel(context.Context, WorkspaceSupplyModel) (*WorkspaceSupplyModel, error)
	UpsertOffer(context.Context, WorkspaceSupplyOffer) (*WorkspaceSupplyOffer, error)
	Reserve(context.Context, WorkspaceSupplyReserveInput) (*WorkspaceSupplyReservation, error)
	Settle(context.Context, WorkspaceSupplySettleInput) error
}

type WorkspaceSupplyProjectionSource interface {
	WorkspaceSupplyProjection(context.Context, int64) (bool, []string, map[string][]string, error)
}

type WorkspaceSupplyUsecase struct {
	repo         WorkspaceSupplyRepo
	workspaces   WorkspaceRepo
	refresher    WorkspaceAPIKeyRefresher
	allowedHosts string
}

func NewWorkspaceSupplyUsecase(repo WorkspaceSupplyRepo, workspaces WorkspaceRepo, refresher WorkspaceAPIKeyRefresher, dataConf *conf.Data) *WorkspaceSupplyUsecase {
	allowedHosts := ""
	if dataConf != nil {
		allowedHosts = dataConf.ProviderUpstreamAllowedHosts
	}
	return &WorkspaceSupplyUsecase{repo: repo, workspaces: workspaces, refresher: refresher, allowedHosts: allowedHosts}
}

func (uc *WorkspaceSupplyUsecase) authorizeManagement(ctx context.Context, userID, workspaceID int64) error {
	if userID <= 0 || workspaceID <= 0 {
		return apierr.New(apierr.ValidationFailed, "workspace_id is required")
	}
	access, err := uc.workspaces.MemberAccess(ctx, userID, workspaceID)
	if err != nil {
		return err
	}
	if access == nil {
		return apierr.New(apierr.WorkspaceForbidden, "not a member of this workspace")
	}
	if access.Role != RoleManager && access.Role != RoleAdmin && !(access.Role == RoleOwner && access.IsCreator) {
		return apierr.New(apierr.PermissionDenied, "requires workspace manager")
	}
	return nil
}

func (uc *WorkspaceSupplyUsecase) ListProviders(ctx context.Context, userID, workspaceID int64) ([]WorkspaceSupplyProvider, error) {
	if err := uc.authorizeManagement(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	return uc.repo.ListProviders(ctx, workspaceID)
}

func (uc *WorkspaceSupplyUsecase) UpsertProvider(ctx context.Context, userID int64, in WorkspaceSupplyProvider) (*WorkspaceSupplyProvider, error) {
	if err := uc.authorizeManagement(ctx, userID, in.WorkspaceID); err != nil {
		return nil, err
	}
	in.Name, in.Protocol, in.BaseURL = strings.TrimSpace(in.Name), strings.TrimSpace(in.Protocol), strings.TrimSpace(in.BaseURL)
	if in.Name == "" || in.BaseURL == "" || (in.Protocol != "openai" && in.Protocol != "anthropic" && in.Protocol != "gemini") {
		return nil, apierr.New(apierr.ValidationFailed, "name, supported protocol and base_url are required")
	}
	if err := ValidateProviderUpstreamBaseURL(in.BaseURL, uc.allowedHosts); err != nil {
		return nil, err
	}
	item, err := uc.repo.UpsertProvider(ctx, in)
	if err == nil && uc.refresher != nil {
		err = uc.refresher.RefreshWorkspace(ctx, in.WorkspaceID)
	}
	return item, err
}

func (uc *WorkspaceSupplyUsecase) CreditProvider(ctx context.Context, userID, workspaceID, providerID int64, amount money.Decimal, key string) (*WorkspaceSupplyLedgerEntry, error) {
	if err := uc.authorizeManagement(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	if amount.Sign() <= 0 || strings.TrimSpace(key) == "" {
		return nil, apierr.New(apierr.ValidationFailed, "positive amount and idempotency_key are required")
	}
	return uc.repo.CreditProvider(ctx, workspaceID, providerID, amount, strings.TrimSpace(key))
}

func (uc *WorkspaceSupplyUsecase) ListLedger(ctx context.Context, userID, workspaceID, providerID int64) ([]WorkspaceSupplyLedgerEntry, error) {
	if err := uc.authorizeManagement(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	return uc.repo.ListLedger(ctx, workspaceID, providerID)
}

func (uc *WorkspaceSupplyUsecase) ListModels(ctx context.Context, userID, workspaceID int64) ([]WorkspaceSupplyModel, error) {
	if err := uc.authorizeManagement(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	return uc.repo.ListModels(ctx, workspaceID)
}

func (uc *WorkspaceSupplyUsecase) UpsertModel(ctx context.Context, userID int64, in WorkspaceSupplyModel) (*WorkspaceSupplyModel, error) {
	if err := uc.authorizeManagement(ctx, userID, in.WorkspaceID); err != nil {
		return nil, err
	}
	in.Slug, in.DisplayName = strings.TrimSpace(in.Slug), strings.TrimSpace(in.DisplayName)
	if in.Slug == "" || in.DisplayName == "" {
		return nil, apierr.New(apierr.ValidationFailed, "slug and display_name are required")
	}
	item, err := uc.repo.UpsertModel(ctx, in)
	if err == nil && uc.refresher != nil {
		err = uc.refresher.RefreshWorkspace(ctx, in.WorkspaceID)
	}
	return item, err
}

func (uc *WorkspaceSupplyUsecase) UpsertOffer(ctx context.Context, userID int64, in WorkspaceSupplyOffer) (*WorkspaceSupplyOffer, error) {
	if err := uc.authorizeManagement(ctx, userID, in.WorkspaceID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.UpstreamModel) == "" || in.InputPrice.Sign() < 0 || in.OutputPrice.Sign() < 0 || in.CachedInputPrice.Sign() < 0 || in.MaxInputTokens <= 0 || in.MaxOutputTokens <= 0 {
		return nil, apierr.New(apierr.ValidationFailed, "valid model offer fields are required")
	}
	item, err := uc.repo.UpsertOffer(ctx, in)
	if err == nil && uc.refresher != nil {
		err = uc.refresher.RefreshWorkspace(ctx, in.WorkspaceID)
	}
	return item, err
}

func (uc *WorkspaceSupplyUsecase) Reserve(ctx context.Context, in WorkspaceSupplyReserveInput) (*WorkspaceSupplyReservation, error) {
	if in.WorkspaceID <= 0 || in.APIKeyID <= 0 || strings.TrimSpace(in.RequestID) == "" || strings.TrimSpace(in.Model) == "" || strings.TrimSpace(in.Protocol) == "" {
		return nil, apierr.New(apierr.ValidationFailed, "workspace_id, apikey_id, request_id, model and protocol are required")
	}
	if _, err := uuid.Parse(in.RequestID); err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "request_id must be a UUID")
	}
	return uc.repo.Reserve(ctx, in)
}

func (uc *WorkspaceSupplyUsecase) Settle(ctx context.Context, in WorkspaceSupplySettleInput) error {
	if in.InputTokens < 0 || in.OutputTokens < 0 || in.CachedInputTokens < 0 || in.ReasoningTokens < 0 || in.CacheWrite5mTokens < 0 || in.CacheWrite1hTokens < 0 {
		return apierr.New(apierr.ValidationFailed, "token counts are invalid")
	}
	if in.Outcome != SupplyOutcomeSucceeded && in.Outcome != SupplyOutcomeFailed && in.Outcome != SupplyOutcomeUnknown {
		return apierr.New(apierr.ValidationFailed, "outcome is invalid")
	}
	return uc.repo.Settle(ctx, in)
}
