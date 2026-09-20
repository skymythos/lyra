package biz

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
)

var ErrOwnerInactiveDuringKeyEnable = errors.New("key owner became inactive during API key enable")

const (
	APIKeyActive   = "active"
	APIKeyDisabled = "disabled"
	APIKeyDeleted  = "deleted"
)

// API key ownership scopes. 'user' keys belong to a single member, 'project'
// keys to a project; both share the one-non-deleted-key-per-subject rule.
const (
	APIKeyScopeUser    = "user"
	APIKeyScopeProject = "project"
)

// Project lifecycle states. Updating a project writes the matching status onto
// its API key; the gateway then reads only api_keys.status.
const (
	ProjectActive   = "active"
	ProjectDisabled = "disabled"
)

type APIKey struct {
	ID        int64
	ScopeType string
	ScopeID   int64
	// UserID is a read-only convenience: ScopeID when ScopeType is 'user'.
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
	// ReservedUSD carries in-flight budget reservations for the active fixed
	// periods; the period remaining is limit - spent - reserved.
	DayReservedUSD string
	D7ReservedUSD  string
	D30ReservedUSD string
	LastUsedAt     *time.Time
	CreatedAt      time.Time
	// CanReveal is an actor-specific presentation capability. It is never
	// persisted and never implies that ordinary reads include secret material.
	CanReveal bool
}

// APIKeyVisibility bounds a key listing. A nil value means platform-wide
// (administrator) access; otherwise the actor sees their own personal keys
// plus the keys of the listed projects.
type APIKeyVisibility struct {
	UserID     int64
	ProjectIDs []int64
}

func (v *APIKeyVisibility) NonEmptyProjectIDs() []int64 {
	if v == nil {
		return nil
	}
	ids := make([]int64, 0, len(v.ProjectIDs))
	for _, id := range v.ProjectIDs {
		if id > 0 {
			ids = append(ids, id)
		}
	}
	return ids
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
	DayUsdCents    int64
	D7UsdCents     int64
	D30UsdCents    int64
	DayUSD         string
	D7USD          string
	D30USD         string
	DayReservedUSD string
	D7ReservedUSD  string
	D30ReservedUSD string
}

type APIKeyContextLookup interface {
	LookupByID(ctx context.Context, keyID int64) (*APIKey, error)
}

// ProjectMembershipReader answers project membership questions for key
// visibility and reveal authorization.
type ProjectMembershipReader interface {
	IsProjectMember(ctx context.Context, projectID, userID int64) (bool, error)
	ProjectIDsByUser(ctx context.Context, userID int64) ([]int64, error)
}

type APIKeySecretMaterial struct {
	ScopeType       string
	ScopeID         int64
	SecretEncrypted string
}

type APIKeySpendReader interface {
	Spend(ctx context.Context, keyIDs []int64) (map[int64]APIKeySpend, error)
}

type APIKeyRepo interface {
	List(ctx context.Context, vis *APIKeyVisibility, query, status, scopeType string, ownerUserID int64, offset, limit int) ([]*APIKey, int64, error)
	Get(ctx context.Context, keyID int64) (*APIKey, error)
	GetSecretMaterial(ctx context.Context, keyID int64) (*APIKeySecretMaterial, error)
	LookupByID(ctx context.Context, keyID int64) (*APIKey, error)
	GetBySecretHash(ctx context.Context, secretHash string) (*APIKey, error)
	LookupUserDefault(ctx context.Context, userID int64) (*APIKey, error)
	// CreateForUser provisions the member's single personal API key. The
	// plaintext secret is returned only on success and never stored again.
	CreateForUser(ctx context.Context, userID int64, name, use string, limits APIKeyLimits) (*APIKey, string, error)
	// ReassignForUser soft-deletes any existing personal key and issues a new
	// one. Returns the plaintext secret once.
	ReassignForUser(ctx context.Context, userID int64) (*APIKey, string, error)
	UpdateLimits(ctx context.Context, keyID int64, limits APIKeyLimits) (*APIKey, error)
	SetStatus(ctx context.Context, keyID int64, status string) (*APIKey, error)
}

type APIKeyUsecase struct {
	repo     APIKeyRepo
	identity *IdentityUsecase
	spend    APIKeySpendReader
	projects ProjectMembershipReader
}

func NewAPIKeyUsecase(repo APIKeyRepo, identity *IdentityUsecase, spend APIKeySpendReader, projects ProjectMembershipReader) *APIKeyUsecase {
	return &APIKeyUsecase{repo: repo, identity: identity, spend: spend, projects: projects}
}

// canView reports whether the actor may see this key at all: administrators
// see everything, members see their own personal keys and the keys of the
// projects they belong to.
func (uc *APIKeyUsecase) canView(ctx context.Context, actorUserID int64, identity *UserIdentity, key *APIKey) (bool, error) {
	if identity.Role == RoleAdmin {
		return true, nil
	}
	if key.ScopeType == APIKeyScopeUser {
		return key.ScopeID == actorUserID, nil
	}
	if key.ScopeType == APIKeyScopeProject {
		if uc.projects == nil {
			return false, nil
		}
		return uc.projects.IsProjectMember(ctx, key.ScopeID, actorUserID)
	}
	return false, nil
}

func (uc *APIKeyUsecase) List(ctx context.Context, actorUserID int64, ownedOnly bool, query, status, scopeType string, ownerUserID int64, offset, limit int) ([]*APIKey, int64, error) {
	identity, err := uc.identity.Resolve(ctx, actorUserID)
	if err != nil {
		return nil, 0, err
	}
	var vis *APIKeyVisibility
	if ownedOnly || identity.Role != RoleAdmin {
		vis = &APIKeyVisibility{UserID: actorUserID}
		if !ownedOnly && uc.projects != nil {
			projectIDs, err := uc.projects.ProjectIDsByUser(ctx, actorUserID)
			if err != nil {
				return nil, 0, err
			}
			vis.ProjectIDs = projectIDs
		}
	}
	keys, total, err := uc.repo.List(ctx, vis, query, status, scopeType, ownerUserID, offset, limit)
	if err != nil {
		return nil, 0, err
	}
	for _, key := range keys {
		key.CanReveal = key.ScopeType == APIKeyScopeUser && key.ScopeID == actorUserID
		if key.ScopeType == APIKeyScopeProject {
			// Administrators provisioned the project key and may reveal it
			// at any time; members reveal through their own membership.
			key.CanReveal = identity.Role == RoleAdmin
			if !key.CanReveal && uc.projects != nil {
				member, err := uc.projects.IsProjectMember(ctx, key.ScopeID, actorUserID)
				if err == nil && member {
					key.CanReveal = true
				}
			}
		}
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
	allowed, err := uc.canView(ctx, actorUserID, identity, key)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, apierr.New(apierr.PermissionDenied, "not allowed to view this key")
	}
	key.CanReveal = key.ScopeType == APIKeyScopeUser && key.ScopeID == actorUserID
	if key.ScopeType == APIKeyScopeProject {
		key.CanReveal = identity.Role == RoleAdmin
		if !key.CanReveal && uc.projects != nil {
			member, err := uc.projects.IsProjectMember(ctx, key.ScopeID, actorUserID)
			if err != nil {
				return nil, err
			}
			key.CanReveal = member
		}
	}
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
	if !key.CanReveal {
		return "", apierr.New(apierr.PermissionDenied, "only the key owner or a project member may reveal this API key")
	}
	if key.Status != APIKeyActive {
		return "", apierr.New(apierr.APIKeyInactive, "API key is disabled")
	}
	material, err := uc.repo.GetSecretMaterial(ctx, keyID)
	if err != nil {
		return "", err
	}
	if material == nil || material.SecretEncrypted == "" ||
		material.ScopeType != key.ScopeType || material.ScopeID != key.ScopeID {
		return "", apierr.New(apierr.APIKeyRequired, "API key secret is unavailable")
	}
	secret, err := DecryptAPIKeySecret(material.SecretEncrypted, material.ScopeType, material.ScopeID)
	if err != nil {
		return "", apierr.New(apierr.InternalError, "decrypt secret").WithCause(err)
	}
	return secret, nil
}

// Create assigns a personal API key to an active member. Administrators only;
// each member may hold at most one non-deleted personal key.
func (uc *APIKeyUsecase) Create(ctx context.Context, actorUserID, targetUserID int64, name, use string, limits APIKeyLimits) (*APIKey, string, error) {
	if _, err := uc.identity.RequireAdmin(ctx, actorUserID); err != nil {
		return nil, "", err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, "", apierr.New(apierr.ValidationFailed, "name is required")
	}
	if targetUserID <= 0 {
		return nil, "", apierr.New(apierr.ValidationFailed, "user_id is required")
	}
	if err := validateKeyLimitPyramid(limits); err != nil {
		return nil, "", err
	}
	key, secret, err := uc.repo.CreateForUser(ctx, targetUserID, name, strings.TrimSpace(use), limits)
	if err != nil {
		return nil, "", err
	}
	if err := uc.populateSpend(ctx, []*APIKey{key}); err != nil {
		return nil, "", err
	}
	return key, secret, nil
}

// Reassign replaces a member's personal API key with a newly issued secret.
// Administrators only. Prefer this over Create when an existing key may already
// be present.
func (uc *APIKeyUsecase) Reassign(ctx context.Context, actorUserID, targetUserID int64) (*APIKey, string, error) {
	if _, err := uc.identity.RequireAdmin(ctx, actorUserID); err != nil {
		return nil, "", err
	}
	if targetUserID <= 0 {
		return nil, "", apierr.New(apierr.ValidationFailed, "user_id is required")
	}
	key, secret, err := uc.repo.ReassignForUser(ctx, targetUserID)
	if err != nil {
		return nil, "", err
	}
	if err := uc.populateSpend(ctx, []*APIKey{key}); err != nil {
		return nil, "", err
	}
	return key, secret, nil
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
	identity, err := uc.identity.Resolve(ctx, userID)
	if err != nil {
		return nil, err
	}
	if identity.Role != RoleAdmin {
		// Members may only toggle their own personal key; project keys are
		// rejected for everyone in setStatus below.
		key, err := uc.repo.Get(ctx, keyID)
		if err != nil {
			return nil, err
		}
		if key == nil {
			return nil, apierr.New(apierr.KeyNotFound, "key not found")
		}
		if key.ScopeType != APIKeyScopeUser || key.ScopeID != userID {
			return nil, apierr.New(apierr.PermissionDenied, "only the assigned user may change this API key")
		}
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
	// A project key's status mirrors its project row; flipping it here would
	// desync the pair, so only the project status endpoints may move it.
	if key.ScopeType == APIKeyScopeProject {
		return nil, apierr.New(apierr.PermissionDenied, "project key status follows its project; change the project status instead")
	}
	key, err = uc.repo.SetStatus(ctx, keyID, status)
	if errors.Is(err, ErrOwnerInactiveDuringKeyEnable) {
		return nil, apierr.New(apierr.KeyOwnerInactive, "inactive owner cannot enable an API key")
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
			k.DayReservedUSD = s.DayReservedUSD
			k.D7ReservedUSD = s.D7ReservedUSD
			k.D30ReservedUSD = s.D30ReservedUSD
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

// deriveAPIKeyEncKeyHex derives the AES key for a key's stored secret. User
// keys are encrypted per owner; project keys use their own derivation so no
// user identity can decrypt a project secret.
func deriveAPIKeyEncKeyHex(scopeType string, scopeID int64) string {
	if scopeType == APIKeyScopeProject {
		return crypto.HashSHA256("apikey:project:" + strconv.FormatInt(scopeID, 10))
	}
	return crypto.HashSHA256("apikey:" + strconv.FormatInt(scopeID, 10))
}

func EncryptAPIKeySecret(fullSecret, scopeType string, scopeID int64) (string, error) {
	return crypto.Encrypt(fullSecret, deriveAPIKeyEncKeyHex(scopeType, scopeID))
}

func DecryptAPIKeySecret(ciphertext, scopeType string, scopeID int64) (string, error) {
	return crypto.Decrypt(ciphertext, deriveAPIKeyEncKeyHex(scopeType, scopeID))
}
