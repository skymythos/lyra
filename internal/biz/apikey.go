package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
)

// ErrMemberInactiveDuringKeyCreate closes the race between membership
// suspension/removal and API-key insertion.
var ErrMemberInactiveDuringKeyCreate = errors.New("member became inactive during api key creation")

// ErrActiveAdditionalKeyLimit is returned by the repository when the
// workspace-scoped additional-key cap is reached inside its write lock.
var ErrActiveAdditionalKeyLimit = errors.New("active additional api key limit reached")

// API-key statuses and limits.
const (
	APIKeyActive   = "active"
	APIKeyDisabled = "disabled"
	APIKeyDeleted  = "deleted"

	MaxActiveAdditionalKeysPerWorkspace = 20
	RotateGraceWindow                   = 60 * time.Second
	NameReuseCooldown                   = 30 * 24 * time.Hour
)

// APIKey is the biz view of a platform key with live spend + limits.
type APIKey struct {
	ID            int64
	WorkspaceID   int64
	WorkspaceType string
	MemberID      int64
	OwnerUserID   int64
	OwnerKind     string
	OwnerName     string
	Name          string
	Use           string
	BillingType   string
	SecretPrefix  string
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

// APIKeyLimits carries optional day / rolling-7-day / rolling-30-day spend caps
// (daily and rolling windows in the UI). Each field pairs with a Set* flag
// so a partial update only touches the columns the caller intends to change.
type APIKeyLimits struct {
	DayLimitUsdCents *int64
	D7LimitUsdCents  *int64
	D30LimitUsdCents *int64
	SetDay           bool
	SetD7            bool
	SetD30           bool
}

// APIKeySpend is the active fixed-period spend for an API key.
type APIKeySpend struct {
	DayUsdCents int64
	D7UsdCents  int64
	D30UsdCents int64
	DayUSD      string
	D7USD       string
	D30USD      string
}

// APIKeyContextLookup returns basic apikey context needed by the internal
// usage/report handler (workspace_id, member_id, owner_user_id, billing_type).
// Kept as a narrow port so service can pin down the write side.
type APIKeyContextLookup interface {
	LookupByID(ctx context.Context, keyID int64) (*APIKey, error)
}

// APIKeySecretMaterial is the narrow sensitive projection used only by Chat
// credential resolution and explicit reveal. Summary/detail reads never carry it.
type APIKeySecretMaterial struct {
	OwnerUserID     int64
	SecretEncrypted string
}

// APIKeyRepo is the persistence port for api keys.
type APIKeyRepo interface {
	List(ctx context.Context, workspaceID int64, memberID *int64, query, status, billingType string, offset, limit int) ([]*APIKey, int64, error)
	Get(ctx context.Context, workspaceID, keyID int64) (*APIKey, error)
	GetSecretMaterial(ctx context.Context, workspaceID, keyID int64) (*APIKeySecretMaterial, error)
	// LookupByID resolves an api key by id only (no workspace scope). Used by
	// the internal usage/report handler which trusts gateway to supply id but
	// needs to pull workspace/member context. Returns (nil,nil) on miss.
	LookupByID(ctx context.Context, keyID int64) (*APIKey, error)
	// GetBySecretHash resolves an API key by its sha256 secret hash, ignoring
	// workspace scope. Used by §10.5 /models/by_api_key.
	GetBySecretHash(ctx context.Context, secretHash string) (*APIKey, error)
	// LookupMemberDefault returns the protected system default key regardless
	// of active/disabled status. It never returns secret material.
	LookupMemberDefault(ctx context.Context, workspaceID, memberID int64) (*APIKey, error)
	CountActiveAdditional(ctx context.Context, workspaceID int64) (int64, error)
	ActiveNameExists(ctx context.Context, workspaceID, memberID int64, name string) (bool, error)
	Create(ctx context.Context, k *APIKey, secretHash, secretEncrypted string, change *APIKeyChange) error
	UpdateLimits(ctx context.Context, workspaceID, keyID int64, limits APIKeyLimits, change *APIKeyChange) (*APIKey, error)
	SetStatus(ctx context.Context, workspaceID, keyID int64, status string, change *APIKeyChange) (*APIKey, error)
	Rotate(ctx context.Context, workspaceID, keyID int64, newHash, newPrefix, newEncrypted, oldHash string, graceUntil time.Time, change *APIKeyChange) (*APIKey, error)
	SoftDelete(ctx context.Context, workspaceID, keyID int64, nameReusableAt time.Time, change *APIKeyChange) error
	// MemberIDForWorkspaceOwner returns the owner member id of a personal
	// workspace (used when member_id is omitted for personal workspaces).
	OwnerMemberID(ctx context.Context, workspaceID int64) (int64, error)
}

// APIKeySpendReader reads active API-key spend periods.
type APIKeySpendReader interface {
	Spend(ctx context.Context, keyIDs []int64) (map[int64]APIKeySpend, error)
}

type APIKeyChangeAction string

const (
	APIKeyChangeCreated       APIKeyChangeAction = "created"
	APIKeyChangeLimitsUpdated APIKeyChangeAction = "limits_updated"
	APIKeyChangeEnabled       APIKeyChangeAction = "enabled"
	APIKeyChangeDisabled      APIKeyChangeAction = "disabled"
	APIKeyChangeRotated       APIKeyChangeAction = "rotated"
	APIKeyChangeDeleted       APIKeyChangeAction = "deleted"
)

// APIKeyChange carries the mutation context needed by the repository to append
// member notifications atomically with the API-key write.
type APIKeyChange struct {
	Action      APIKeyChangeAction
	ActorUserID int64
}

type APIKeyChangeRecipient struct {
	UserID         int64
	Email          string
	WorkspaceLabel string
}

type APIKeyChangeDelivery struct {
	Notification *Notification
	Mail         MailIntent
}

// BuildAPIKeyChangeDelivery owns the user-facing notification policy. The data
// adapter only resolves the recipient and persists this intent atomically with
// the API-key mutation.
func BuildAPIKeyChangeDelivery(key *APIKey, change APIKeyChange, recipient APIKeyChangeRecipient, now time.Time) (*APIKeyChangeDelivery, error) {
	zhAction, enAction, severity, err := apiKeyChangePresentation(change.Action)
	if err != nil {
		return nil, err
	}
	title, _ := json.Marshal(map[string]string{"zh": "API Key 已调整", "en": "API key changed"})
	body, _ := json.Marshal(map[string]string{
		"zh": fmt.Sprintf("企业 Workspace「%s」中的 API Key「%s」已%s。", recipient.WorkspaceLabel, key.Name, zhAction),
		"en": fmt.Sprintf("API key %q in enterprise workspace %q was %s.", key.Name, recipient.WorkspaceLabel, enAction),
	})
	cta, _ := json.Marshal(map[string]any{
		"href":  "/console/api-keys",
		"label": map[string]string{"zh": "查看 API Key", "en": "View API key"},
	})
	return &APIKeyChangeDelivery{
		Notification: &Notification{
			UserID: recipient.UserID, WorkspaceID: key.WorkspaceID, Kind: "key_changed",
			Severity: severity, Title: title, Body: body, CTA: cta, CreatedAt: now,
		},
		Mail: MailIntent{
			Kind: "apikey.changed", To: recipient.Email, ExpiresAt: now.Add(7 * 24 * time.Hour),
			Vars: map[string]string{
				"workspace_label": recipient.WorkspaceLabel,
				"workspace_id":    idcodec.Encode(idcodec.PrefixWorkspace, key.WorkspaceID),
				"key_name":        key.Name,
				"key_prefix":      key.SecretPrefix,
				"action":          string(change.Action),
			},
		},
	}, nil
}

func apiKeyChangePresentation(action APIKeyChangeAction) (zh, en, severity string, err error) {
	switch action {
	case APIKeyChangeCreated:
		return "由管理员创建", "created by an administrator", "info", nil
	case APIKeyChangeLimitsUpdated:
		return "由管理员调整使用额度", "updated by an administrator", "info", nil
	case APIKeyChangeEnabled:
		return "由管理员启用", "enabled by an administrator", "info", nil
	case APIKeyChangeDisabled:
		return "由管理员停用", "disabled by an administrator", "warn", nil
	case APIKeyChangeRotated:
		return "由管理员轮换", "rotated by an administrator", "warn", nil
	case APIKeyChangeDeleted:
		return "由管理员删除", "deleted by an administrator", "warn", nil
	default:
		return "", "", "", fmt.Errorf("unknown API key change action %q", action)
	}
}

// APIKeyUsecase implements the key lifecycle (§4).
type APIKeyUsecase struct {
	repo   APIKeyRepo
	ws     *WorkspaceUsecase
	spend  APIKeySpendReader
	notify NotificationEmitter
	log    *log.Helper
}

// NewAPIKeyUsecase constructs the api-key usecase. spend / notify may be nil.
func NewAPIKeyUsecase(repo APIKeyRepo, ws *WorkspaceUsecase, spend APIKeySpendReader, notify NotificationEmitter, logger log.Logger) *APIKeyUsecase {
	return &APIKeyUsecase{repo: repo, ws: ws, spend: spend, notify: notify, log: log.NewHelper(logger)}
}

// List returns keys for a workspace with live spend populated (§4.1).
func (uc *APIKeyUsecase) List(ctx context.Context, userID, workspaceID int64, ownedOnly bool, query, status, billingType string, offset, limit int) ([]*APIKey, int64, error) {
	access, err := uc.ws.ResolveAccess(ctx, userID, workspaceID)
	if err != nil {
		return nil, 0, err
	}
	scope := memberScope(access)
	if ownedOnly {
		scope = &access.MemberID
	}
	keys, total, err := uc.repo.List(ctx, workspaceID, scope, query, status, billingType, offset, limit)
	if err != nil {
		return nil, 0, err
	}
	workspace, err := uc.ws.Get(ctx, userID, workspaceID)
	if err != nil {
		return nil, 0, err
	}
	for _, key := range keys {
		key.CanReveal = canRevealAPIKeySecret(workspace.Type, access, key)
	}
	if err := uc.populateSpend(ctx, keys); err != nil {
		return nil, 0, err
	}
	return keys, total, nil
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

// CreateInput is the apikey/create request (§4.2).
type CreateAPIKeyInput struct {
	WorkspaceID int64
	UserID      int64
	Name        string
	Use         string
	BillingType string
	MemberID    *int64
	OwnerKind   string
	Limits      APIKeyLimits
}

// CreateResult carries the created key plus its one-time full secret.
type CreateResult struct {
	Key        *APIKey
	FullSecret string
	Warnings   []string
}

// Create provisions a new key and returns the full secret once (§4.2).
func (uc *APIKeyUsecase) Create(ctx context.Context, in CreateAPIKeyInput) (*CreateResult, error) {
	access, err := uc.ws.ResolveAccess(ctx, in.UserID, in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	workspace, err := uc.ws.Get(ctx, in.UserID, in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if access.Role != RoleAdmin && !(access.Role == RoleOwner && access.IsCreator) {
		return nil, apierr.New(apierr.PermissionDenied, "only a workspace admin may manage API keys")
	}
	ownerKind := strings.TrimSpace(in.OwnerKind)
	if ownerKind == "" {
		ownerKind = "member"
	}
	if ownerKind != "member" && ownerKind != "workspace" {
		return nil, apierr.New(apierr.ValidationFailed, "owner_kind must be member or workspace")
	}
	memberID, ownerUserID, ownerName := int64(0), int64(0), ""
	if ownerKind == "member" {
		targetMemberID := access.MemberID
		if in.MemberID != nil {
			targetMemberID = *in.MemberID
		}
		if workspace.Type == WorkspaceTypeEnterprise && in.MemberID == nil {
			return nil, apierr.New(apierr.ValidationFailed, "member_id is required for a member API key")
		}
		target, targetErr := uc.ws.ResolveAssignableMember(ctx, in.UserID, in.WorkspaceID, targetMemberID)
		if targetErr != nil {
			return nil, targetErr
		}
		memberID, ownerUserID = target.ID, target.UserID
		ownerName = strings.TrimSpace(target.Name)
		if ownerName == "" {
			ownerName = strings.TrimSpace(target.Email)
		}
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 64 {
		return nil, apierr.New(apierr.ValidationFailed, "name must be 1-64 characters")
	}
	if in.BillingType != "coding_plan" && in.BillingType != "credit_balance" {
		return nil, apierr.New(apierr.ValidationFailed, "invalid billing_type")
	}
	zero := int64(0)
	limits := APIKeyLimits{SetDay: true, SetD7: true, SetD30: true, DayLimitUsdCents: &zero, D7LimitUsdCents: &zero, D30LimitUsdCents: &zero}
	if in.Limits.SetDay {
		limits.DayLimitUsdCents = cloneInt64(in.Limits.DayLimitUsdCents)
	}
	if in.Limits.SetD7 {
		limits.D7LimitUsdCents = cloneInt64(in.Limits.D7LimitUsdCents)
	}
	if in.Limits.SetD30 {
		limits.D30LimitUsdCents = cloneInt64(in.Limits.D30LimitUsdCents)
	}
	if err := validateKeyLimitPyramid(limits); err != nil {
		return nil, err
	}

	fullSecret, secretEncrypted, err := generateEncryptedAPIKeySecret(ownerUserID)
	if err != nil {
		return nil, err
	}

	key := &APIKey{
		ID:               newID(),
		WorkspaceID:      in.WorkspaceID,
		MemberID:         memberID,
		OwnerUserID:      ownerUserID,
		OwnerKind:        ownerKind,
		OwnerName:        ownerName,
		Name:             name,
		Use:              strings.TrimSpace(in.Use),
		BillingType:      in.BillingType,
		SecretPrefix:     maskSecretBiz(fullSecret),
		Status:           APIKeyActive,
		DayLimitUsdCents: limits.DayLimitUsdCents,
		D7LimitUsdCents:  limits.D7LimitUsdCents,
		D30LimitUsdCents: limits.D30LimitUsdCents,
		LimitsAnchor:     timePtr(time.Now().UTC()),
		CreatedAt:        time.Now(),
	}
	if err := uc.repo.Create(ctx, key, crypto.HashAPIKey(fullSecret), secretEncrypted, memberKeyChange(in.UserID, key, APIKeyChangeCreated)); err != nil {
		if errors.Is(err, ErrMemberInactiveDuringKeyCreate) {
			return nil, apierr.New(apierr.Conflict, "member is no longer active")
		}
		if errors.Is(err, ErrActiveAdditionalKeyLimit) {
			return nil, apierr.New(apierr.Conflict, "active key limit reached").
				WithDetails(map[string]any{"reason": "key_count_limit"})
		}
		return nil, err
	}
	key.CanReveal = canRevealAPIKeySecret(workspace.Type, access, key)
	if !key.CanReveal {
		fullSecret = ""
	}
	return &CreateResult{Key: key, FullSecret: fullSecret}, nil
}

func timePtr(v time.Time) *time.Time { return &v }

func mergeAPIKeyLimits(template *APIKeyDefaultLimits, explicit APIKeyLimits) APIKeyLimits {
	merged := APIKeyLimits{
		SetDay: true, SetD7: true, SetD30: true,
	}
	if template != nil {
		merged.DayLimitUsdCents = cloneInt64(template.DayLimitUsdCents)
		merged.D7LimitUsdCents = cloneInt64(template.D7LimitUsdCents)
		merged.D30LimitUsdCents = cloneInt64(template.D30LimitUsdCents)
	}
	if explicit.SetDay {
		merged.DayLimitUsdCents = cloneInt64(explicit.DayLimitUsdCents)
	}
	if explicit.SetD7 {
		merged.D7LimitUsdCents = cloneInt64(explicit.D7LimitUsdCents)
	}
	if explicit.SetD30 {
		merged.D30LimitUsdCents = cloneInt64(explicit.D30LimitUsdCents)
	}
	return merged
}

func cloneInt64(value *int64) *int64 {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

// ResolveForChat resolves exactly one caller-owned active credential. A nil
// key ID means the protected member default; an explicit ID never falls back.
func (uc *APIKeyUsecase) ResolveForChat(ctx context.Context, userID, workspaceID int64, keyID *int64) (string, error) {
	access, err := uc.ws.ResolveAccess(ctx, userID, workspaceID)
	if err != nil {
		return "", err
	}
	var key *APIKey
	if keyID == nil {
		key, err = uc.repo.LookupMemberDefault(ctx, workspaceID, access.MemberID)
	} else {
		key, err = uc.repo.Get(ctx, workspaceID, *keyID)
	}
	if err != nil {
		return "", err
	}
	if key == nil {
		if keyID == nil {
			return "", apierr.New(apierr.APIKeyRequired, "default API Key 不存在")
		}
		return "", apierr.New(apierr.KeyNotFound, "key not found")
	}
	if key.MemberID != access.MemberID {
		return "", apierr.New(apierr.PermissionDenied, "not allowed to use this key for chat")
	}
	if key.Status != APIKeyActive {
		return "", apierr.New(apierr.APIKeyRequired, "所选 API Key 已停用")
	}
	material, err := uc.repo.GetSecretMaterial(ctx, workspaceID, key.ID)
	if err != nil {
		return "", err
	}
	if material == nil || material.SecretEncrypted == "" {
		return "", apierr.New(apierr.APIKeyRequired, "所选 API Key 无法恢复明文，请先轮换")
	}
	secret, err := DecryptAPIKeySecret(material.SecretEncrypted, material.OwnerUserID)
	if err != nil {
		return "", apierr.New(apierr.UpstreamError, "无法解密 API Key").WithCause(err)
	}
	return secret, nil
}

func generateEncryptedAPIKeySecret(ownerUserID int64) (string, string, error) {
	rawSecret, err := crypto.GenerateRandomToken(24)
	if err != nil {
		return "", "", apierr.New(apierr.InternalError, "generate secret").WithCause(err)
	}
	fullSecret := "sk-apg-" + rawSecret
	encrypted, err := EncryptAPIKeySecret(fullSecret, ownerUserID)
	if err != nil {
		return "", "", apierr.New(apierr.InternalError, "encrypt secret").WithCause(err)
	}
	return fullSecret, encrypted, nil
}

// UpdateLimits changes a key's day/week/month caps (§4.3).
func (uc *APIKeyUsecase) UpdateLimits(ctx context.Context, userID, workspaceID, keyID int64, limits APIKeyLimits) (*APIKey, error) {
	if err := uc.requireAPIKeyAdmin(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	access, err := uc.ws.ResolveAccess(ctx, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	if access.Role != RoleAdmin && !(access.Role == RoleOwner && access.IsCreator) {
		return nil, apierr.New(apierr.PermissionDenied, "only workspace administrators can allocate spend limits")
	}
	key, err := uc.manageableKey(ctx, userID, workspaceID, keyID)
	if err != nil {
		return nil, err
	}
	if err := validateKeyLimitPyramid(limits); err != nil {
		return nil, err
	}
	return uc.repo.UpdateLimits(ctx, workspaceID, keyID, limits, memberKeyChange(userID, key, APIKeyChangeLimitsUpdated))
}

// SetStatus enables/disables a key (§4.4).
func (uc *APIKeyUsecase) SetStatus(ctx context.Context, userID, workspaceID, keyID int64, status string) (*APIKey, error) {
	if status != APIKeyActive && status != APIKeyDisabled {
		return nil, apierr.New(apierr.ValidationFailed, "status must be active or disabled")
	}
	manageable, err := uc.manageableKey(ctx, userID, workspaceID, keyID)
	if err != nil {
		return nil, err
	}
	key, err := uc.repo.SetStatus(ctx, workspaceID, keyID, status, memberKeyChange(userID, manageable, apiKeyStatusChangeAction(status)))
	if err != nil {
		if errors.Is(err, ErrMemberInactiveDuringKeyCreate) {
			return nil, apierr.New(apierr.Conflict, "inactive member cannot enable an API key")
		}
		if errors.Is(err, ErrActiveAdditionalKeyLimit) {
			return nil, apierr.New(apierr.Conflict, "active key limit reached").
				WithDetails(map[string]any{"reason": "key_count_limit"})
		}
		return nil, err
	}
	if status == APIKeyDisabled && uc.notify != nil {
		title := "API Key 已被停用"
		body := "- Key：**" + key.Name + "**（前缀 " + key.SecretPrefix + "）\n- Workspace ID：" + strconv.FormatInt(workspaceID, 10) + "\n- 操作用户 ID：" + strconv.FormatInt(userID, 10)
		if err := uc.notify.Emit(ctx, NotifyKindAPIKeyDisabled, strconv.FormatInt(keyID, 10), title, body); err != nil {
			uc.log.Warnw("msg", "notify apikey disabled", "key_id", keyID, "err", err)
		}
	}
	return key, nil
}

// AdminSetStatus applies a key status change from the trusted internal admin
// surface. Repository-side membership locking still enforces that an inactive
// or removed member can never have a key re-enabled.
func (uc *APIKeyUsecase) AdminSetStatus(ctx context.Context, keyID int64, status string) (*APIKey, error) {
	if status != APIKeyActive && status != APIKeyDisabled {
		return nil, apierr.New(apierr.ValidationFailed, "status must be active or disabled")
	}
	key, err := uc.repo.LookupByID(ctx, keyID)
	if err != nil {
		return nil, err
	}
	if key == nil || key.Status == APIKeyDeleted {
		return nil, apierr.New(apierr.KeyNotFound, "key not found")
	}
	updated, err := uc.repo.SetStatus(ctx, key.WorkspaceID, keyID, status, &APIKeyChange{Action: apiKeyStatusChangeAction(status)})
	if errors.Is(err, ErrMemberInactiveDuringKeyCreate) {
		return nil, apierr.New(apierr.Conflict, "inactive member cannot enable an API key")
	}
	if errors.Is(err, ErrActiveAdditionalKeyLimit) {
		return nil, apierr.New(apierr.Conflict, "active key limit reached").
			WithDetails(map[string]any{"reason": "key_count_limit"})
	}
	return updated, err
}

// RotateResult carries the rotated key, new secret, and the grace expiry.
type RotateResult struct {
	Key                *APIKey
	FullSecret         string
	OldSecretExpiresAt time.Time
}

// Rotate mints a new secret, keeping the old valid for a 60s grace window (§4.5).
func (uc *APIKeyUsecase) Rotate(ctx context.Context, userID, workspaceID, keyID int64) (*RotateResult, error) {
	existing, err := uc.manageableKey(ctx, userID, workspaceID, keyID)
	if err != nil {
		return nil, err
	}
	access, err := uc.ws.ResolveAccess(ctx, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	workspace, err := uc.ws.Get(ctx, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	canReveal := canRevealAPIKeySecret(workspace.Type, access, existing)
	rawSecret, err := crypto.GenerateRandomToken(24)
	if err != nil {
		return nil, apierr.New(apierr.InternalError, "generate secret").WithCause(err)
	}
	fullSecret := "sk-apg-" + rawSecret
	secretEncrypted, err := EncryptAPIKeySecret(fullSecret, existing.OwnerUserID)
	if err != nil {
		return nil, apierr.New(apierr.InternalError, "encrypt secret").WithCause(err)
	}
	graceUntil := time.Now().Add(RotateGraceWindow)
	// oldHash is unknown here (we store only the new one); the repo copies the
	// current secret into api_key_secret_history before overwriting.
	key, err := uc.repo.Rotate(ctx, workspaceID, keyID, crypto.HashAPIKey(fullSecret), maskSecretBiz(fullSecret), secretEncrypted, "", graceUntil, memberKeyChange(userID, existing, APIKeyChangeRotated))
	if err != nil {
		return nil, err
	}
	key.CanReveal = canReveal
	if !canReveal {
		fullSecret = ""
	}
	return &RotateResult{Key: key, FullSecret: fullSecret, OldSecretExpiresAt: graceUntil}, nil
}

// Detail returns one masked key with live spend. It never reads secret material.
func (uc *APIKeyUsecase) Detail(ctx context.Context, userID, workspaceID, keyID int64) (*APIKey, error) {
	access, err := uc.ws.ResolveAccess(ctx, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	key, err := uc.repo.Get(ctx, workspaceID, keyID)
	if err != nil {
		return nil, err
	}
	if key == nil {
		return nil, apierr.New(apierr.KeyNotFound, "key not found")
	}
	if access.Role == RoleMember && key.MemberID != access.MemberID {
		return nil, apierr.New(apierr.PermissionDenied, "not allowed to view this key")
	}
	workspace, err := uc.ws.Get(ctx, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	key.CanReveal = canRevealAPIKeySecret(workspace.Type, access, key)
	if err := uc.populateSpend(ctx, []*APIKey{key}); err != nil {
		return nil, err
	}
	return key, nil
}

// Reveal decrypts one key only after an explicit action by its secret owner.
func (uc *APIKeyUsecase) Reveal(ctx context.Context, userID, workspaceID, keyID int64) (string, error) {
	access, err := uc.ws.ResolveAccess(ctx, userID, workspaceID)
	if err != nil {
		return "", err
	}
	workspace, err := uc.ws.Get(ctx, userID, workspaceID)
	if err != nil {
		return "", err
	}
	key, err := uc.repo.Get(ctx, workspaceID, keyID)
	if err != nil {
		return "", err
	}
	if key == nil {
		return "", apierr.New(apierr.KeyNotFound, "key not found")
	}
	if !canRevealAPIKeySecret(workspace.Type, access, key) {
		return "", apierr.New(apierr.PermissionDenied, "only the assigned member may reveal this API key")
	}
	if key.Status != APIKeyActive {
		return "", apierr.New(apierr.APIKeyRequired, "已停用的 API Key 不能复制原文")
	}
	material, err := uc.repo.GetSecretMaterial(ctx, workspaceID, key.ID)
	if err != nil {
		return "", err
	}
	if material == nil || material.SecretEncrypted == "" {
		return "", apierr.New(apierr.APIKeyRequired, "API Key 无法恢复明文，请先轮换")
	}
	full, err := DecryptAPIKeySecret(material.SecretEncrypted, material.OwnerUserID)
	if err != nil {
		return "", apierr.New(apierr.InternalError, "decrypt secret").WithCause(err)
	}
	return full, nil
}

func canRevealAPIKeySecret(workspaceType string, access *WorkspaceAccess, key *APIKey) bool {
	if access == nil || key == nil {
		return false
	}
	if key.OwnerKind == "workspace" {
		return access.Role == RoleAdmin || (access.Role == RoleOwner && access.IsCreator)
	}
	if workspaceType == WorkspaceTypeEnterprise {
		return access.MemberID != 0 && key.MemberID == access.MemberID
	}
	// Personal workspaces have one active membership. Preserve visibility for
	// legacy rows whose member_id predates the current membership invariant.
	return true
}

// Delete soft-deletes a key; its name is reserved for 30 days (§4.6).
func (uc *APIKeyUsecase) Delete(ctx context.Context, userID, workspaceID, keyID int64) (time.Time, error) {
	key, err := uc.manageableKey(ctx, userID, workspaceID, keyID)
	if err != nil {
		return time.Time{}, err
	}
	if key.AutoCreated && key.Name == "default" {
		return time.Time{}, apierr.New(apierr.Conflict, "系统 default API Key 不能删除").
			WithDetails(map[string]any{"reason": "default_key_protected"})
	}
	reusableAt := time.Now().Add(NameReuseCooldown)
	if err := uc.repo.SoftDelete(ctx, workspaceID, keyID, reusableAt, memberKeyChange(userID, key, APIKeyChangeDeleted)); err != nil {
		return time.Time{}, err
	}
	return reusableAt, nil
}

func memberKeyChange(actorUserID int64, key *APIKey, action APIKeyChangeAction) *APIKeyChange {
	if key == nil || key.OwnerUserID == 0 || key.OwnerUserID == actorUserID {
		return nil
	}
	return &APIKeyChange{Action: action, ActorUserID: actorUserID}
}

func apiKeyStatusChangeAction(status string) APIKeyChangeAction {
	if status == APIKeyDisabled {
		return APIKeyChangeDisabled
	}
	return APIKeyChangeEnabled
}

func (uc *APIKeyUsecase) manageableKey(ctx context.Context, userID, workspaceID, keyID int64) (*APIKey, error) {
	access, err := uc.ws.ResolveAccess(ctx, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	key, err := uc.repo.Get(ctx, workspaceID, keyID)
	if err != nil {
		return nil, err
	}
	if key == nil {
		return nil, apierr.New(apierr.KeyNotFound, "key not found")
	}
	if access.Role != RoleAdmin && !(access.Role == RoleOwner && access.IsCreator) {
		return nil, apierr.New(apierr.PermissionDenied, "not allowed to manage this key")
	}
	return key, nil
}

func (uc *APIKeyUsecase) requireAPIKeyAdmin(ctx context.Context, userID, workspaceID int64) error {
	access, err := uc.ws.ResolveAccess(ctx, userID, workspaceID)
	if err != nil {
		return err
	}
	if access.Role != RoleAdmin && !(access.Role == RoleOwner && access.IsCreator) {
		return apierr.New(apierr.PermissionDenied, "only a workspace admin may update API key limits")
	}
	return nil
}

// validateKeyLimitPyramid enforces day<=week<=month among the set limits.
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

// deriveAPIKeyEncKeyHex derives the AES-256 key (64 hex chars = 32 bytes) used
// to encrypt a key's full secret. The key material is the owner's user id — no
// secret is stored server-side; it is re-derived on every encrypt/decrypt.
func deriveAPIKeyEncKeyHex(ownerUserID int64) string {
	return crypto.HashSHA256("apikey:" + strconv.FormatInt(ownerUserID, 10))
}

// EncryptAPIKeySecret encrypts a full secret with a key derived from the owner
// user id. Shared by the biz create/rotate paths and the data-layer
// registration auto-key path so both stay decryptable by Detail.
func EncryptAPIKeySecret(fullSecret string, ownerUserID int64) (string, error) {
	return crypto.Encrypt(fullSecret, deriveAPIKeyEncKeyHex(ownerUserID))
}

// DecryptAPIKeySecret reverses EncryptAPIKeySecret.
func DecryptAPIKeySecret(ciphertext string, ownerUserID int64) (string, error) {
	return crypto.Decrypt(ciphertext, deriveAPIKeyEncKeyHex(ownerUserID))
}
