package biz

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
)

var ErrUserInactiveDuringKeyEnable = errors.New("user became inactive during API key enable")

const (
	APIKeyActive   = "active"
	APIKeyDisabled = "disabled"
	APIKeyDeleted  = "deleted"
)

type APIKey struct {
	ID           int64
	UserID       int64
	OwnerName    string
	Name         string
	Use          string
	SecretPrefix string
	// SecretEncrypted is populated only while creating or rotating a key.
	// Ordinary repository reads use a safe projection; sensitive reads go
	// through APIKeySecretMaterial instead.
	SecretEncrypted  string
	Status           string
	AutoCreated      bool
	DayLimitUsdCents *int64
	D7LimitUsdCents  *int64
	D30LimitUsdCents *int64
	LimitsAnchor     *time.Time
	DaySpendUsdCents int64
	D7SpendUsdCents  int64
	D30SpendUsdCents int64
	DaySpendUSD      string
	D7SpendUSD       string
	D30SpendUSD      string
	LastUsedAt       *time.Time
	CreatedAt        time.Time
	// CanReveal is an actor-specific presentation capability. It is never
	// persisted and never implies that ordinary reads include secret material.
	CanReveal bool
}

type APIKeyLimits struct {
	DayLimitUsdCents *int64
	D7LimitUsdCents  *int64
	D30LimitUsdCents *int64
	SetDay           bool
	SetD7            bool
	SetD30           bool
}

type APIKeySpend struct {
	DayUsdCents int64
	D7UsdCents  int64
	D30UsdCents int64
	DayUSD      string
	D7USD       string
	D30USD      string
}

type APIKeyContextLookup interface {
	LookupByID(ctx context.Context, keyID int64) (*APIKey, error)
}

type APIKeySecretMaterial struct {
	UserID          int64
	SecretEncrypted string
}

type APIKeySpendReader interface {
	Spend(ctx context.Context, keyIDs []int64) (map[int64]APIKeySpend, error)
}

type APIKeyRepo interface {
	List(ctx context.Context, userID *int64, query, status string, offset, limit int) ([]*APIKey, int64, error)
	Get(ctx context.Context, keyID int64) (*APIKey, error)
	GetSecretMaterial(ctx context.Context, keyID int64) (*APIKeySecretMaterial, error)
	LookupByID(ctx context.Context, keyID int64) (*APIKey, error)
	GetBySecretHash(ctx context.Context, secretHash string) (*APIKey, error)
	LookupUserDefault(ctx context.Context, userID int64) (*APIKey, error)
	UpdateLimits(ctx context.Context, keyID int64, limits APIKeyLimits) (*APIKey, error)
	SetStatus(ctx context.Context, keyID int64, status string) (*APIKey, error)
}

type APIKeyUsecase struct {
	repo     APIKeyRepo
	identity *IdentityUsecase
	spend    APIKeySpendReader
}

func NewAPIKeyUsecase(repo APIKeyRepo, identity *IdentityUsecase, spend APIKeySpendReader) *APIKeyUsecase {
	return &APIKeyUsecase{repo: repo, identity: identity, spend: spend}
}
func (uc *APIKeyUsecase) List(ctx context.Context, actorUserID int64, ownedOnly bool, query, status string, offset, limit int) ([]*APIKey, int64, error) {
	identity, err := uc.identity.Resolve(ctx, actorUserID)
	if err != nil {
		return nil, 0, err
	}
	var userID *int64
	if ownedOnly || identity.Role != RoleAdmin {
		userID = &actorUserID
	}
	keys, total, err := uc.repo.List(ctx, userID, query, status, offset, limit)
	if err != nil {
		return nil, 0, err
	}
	for _, key := range keys {
		key.CanReveal = key.UserID == actorUserID
	}
	if err := uc.populateSpend(ctx, keys); err != nil {
		return nil, 0, err
	}
	return keys, total, nil
}
func (uc *APIKeyUsecase) Personal(ctx context.Context, userID int64) (*APIKey, error) {
	if _, err := uc.identity.Resolve(ctx, userID); err != nil {
		return nil, err
	}
	key, err := uc.repo.LookupUserDefault(ctx, userID)
	if err != nil {
		return nil, err
	}
	if key == nil {
		return nil, apierr.New(apierr.KeyNotFound, "user API key not found")
	}
	key.CanReveal = true
	if err := uc.populateSpend(ctx, []*APIKey{key}); err != nil {
		return nil, err
	}
	return key, nil
}
func (uc *APIKeyUsecase) Detail(ctx context.Context, actorUserID, keyID int64) (*APIKey, error) {
	identity, err := uc.identity.Resolve(ctx, actorUserID)
	if err != nil {
		return nil, err
	}
	key, err := uc.repo.Get(ctx, keyID)
	if err != nil {
		return nil, err
	}
	if key == nil {
		return nil, apierr.New(apierr.KeyNotFound, "key not found")
	}
	if identity.Role != RoleAdmin && key.UserID != actorUserID {
		return nil, apierr.New(apierr.PermissionDenied, "not allowed to view this key")
	}
	key.CanReveal = key.UserID == actorUserID
	if err := uc.populateSpend(ctx, []*APIKey{key}); err != nil {
		return nil, err
	}
	return key, nil
}
func (uc *APIKeyUsecase) Reveal(ctx context.Context, userID, keyID int64) (string, error) {
	key, err := uc.Detail(ctx, userID, keyID)
	if err != nil {
		return "", err
	}
	if key.UserID != userID {
		return "", apierr.New(apierr.PermissionDenied, "only the assigned user may reveal this API key")
	}
	if key.Status != APIKeyActive {
		return "", apierr.New(apierr.APIKeyRequired, "API key is disabled")
	}
	material, err := uc.repo.GetSecretMaterial(ctx, keyID)
	if err != nil {
		return "", err
	}
	if material == nil || material.UserID != userID || material.SecretEncrypted == "" {
		return "", apierr.New(apierr.APIKeyRequired, "API key secret is unavailable")
	}
	secret, err := DecryptAPIKeySecret(material.SecretEncrypted, userID)
	if err != nil {
		return "", apierr.New(apierr.InternalError, "decrypt secret").WithCause(err)
	}
	return secret, nil
}
func (uc *APIKeyUsecase) ResolveForChat(ctx context.Context, userID int64, keyID *int64) (string, error) {
	if keyID == nil {
		key, err := uc.Personal(ctx, userID)
		if err != nil {
			return "", err
		}
		keyID = &key.ID
	}
	return uc.Reveal(ctx, userID, *keyID)
}
func (uc *APIKeyUsecase) UpdateLimits(ctx context.Context, userID, keyID int64, limits APIKeyLimits) (*APIKey, error) {
	if _, err := uc.identity.RequireAdmin(ctx, userID); err != nil {
		return nil, err
	}
	if err := validateKeyLimitPyramid(limits); err != nil {
		return nil, err
	}
	key, err := uc.repo.Get(ctx, keyID)
	if err != nil {
		return nil, err
	}
	if key == nil {
		return nil, apierr.New(apierr.KeyNotFound, "key not found")
	}
	return uc.repo.UpdateLimits(ctx, keyID, limits)
}
func (uc *APIKeyUsecase) SetStatus(ctx context.Context, userID, keyID int64, status string) (*APIKey, error) {
	if _, err := uc.identity.RequireAdmin(ctx, userID); err != nil {
		return nil, err
	}
	return uc.setStatus(ctx, userID, keyID, status)
}
func (uc *APIKeyUsecase) AdminSetStatus(ctx context.Context, keyID int64, status string) (*APIKey, error) {
	return uc.setStatus(ctx, 0, keyID, status)
}
func (uc *APIKeyUsecase) setStatus(ctx context.Context, actorUserID, keyID int64, status string) (*APIKey, error) {
	if status != APIKeyActive && status != APIKeyDisabled {
		return nil, apierr.New(apierr.ValidationFailed, "status must be active or disabled")
	}
	key, err := uc.repo.Get(ctx, keyID)
	if err != nil {
		return nil, err
	}
	if key == nil {
		return nil, apierr.New(apierr.KeyNotFound, "key not found")
	}
	key, err = uc.repo.SetStatus(ctx, keyID, status)
	if errors.Is(err, ErrUserInactiveDuringKeyEnable) {
		return nil, apierr.New(apierr.Conflict, "inactive user cannot enable an API key")
	}
	return key, err
}
func (uc *APIKeyUsecase) populateSpend(ctx context.Context, keys []*APIKey) error {
	if uc.spend == nil || len(keys) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(keys))
	for _, k := range keys {
		ids = append(ids, k.ID)
	}
	spendByID, err := uc.spend.Spend(ctx, ids)
	if err != nil {
		return err
	}
	for _, k := range keys {
		if s, ok := spendByID[k.ID]; ok {
			k.DaySpendUsdCents = s.DayUsdCents
			k.D7SpendUsdCents = s.D7UsdCents
			k.D30SpendUsdCents = s.D30UsdCents
			k.DaySpendUSD = s.DayUSD
			k.D7SpendUSD = s.D7USD
			k.D30SpendUSD = s.D30USD
		}
	}
	return nil
}

func validateKeyLimitPyramid(l APIKeyLimits) *apierr.AppError {
	d, w, m := l.DayLimitUsdCents, l.D7LimitUsdCents, l.D30LimitUsdCents
	for _, value := range []*int64{d, w, m} {
		if value != nil && *value < 0 {
			return apierr.New(apierr.ValidationFailed, "spend limits must be non-negative")
		}
	}
	if d != nil && w != nil && *d > *w {
		return apierr.New(apierr.ValidationFailed, "day limit must be <= week limit")
	}
	if w != nil && m != nil && *w > *m {
		return apierr.New(apierr.ValidationFailed, "week limit must be <= month limit")
	}
	if d != nil && m != nil && *d > *m {
		return apierr.New(apierr.ValidationFailed, "day limit must be <= month limit")
	}
	return nil
}

func maskSecretBiz(full string) string {
	if len(full) <= 12 {
		return full
	}
	return full[:11] + "…" + full[len(full)-4:]
}

func deriveAPIKeyEncKeyHex(userID int64) string {
	return crypto.HashSHA256("apikey:" + strconv.FormatInt(userID, 10))
}

func EncryptAPIKeySecret(fullSecret string, userID int64) (string, error) {
	return crypto.Encrypt(fullSecret, deriveAPIKeyEncKeyHex(userID))
}

func DecryptAPIKeySecret(ciphertext string, userID int64) (string, error) {
	return crypto.Decrypt(ciphertext, deriveAPIKeyEncKeyHex(userID))
}
