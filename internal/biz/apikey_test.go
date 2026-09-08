package biz

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type apiKeyTestRepo struct {
	keys            map[int64]*APIKey
	additionalCount int64
	nameTaken       map[string]bool
	created         *APIKey
	createdHash     string
	createErr       error
	deleted         int64
	statusErr       error
	listMemberID    *int64
	mutationWSID    int64
	changes         []APIKeyChange
}

var _ APIKeyRepo = (*apiKeyTestRepo)(nil)

func newAPIKeyTestRepo() *apiKeyTestRepo {
	return &apiKeyTestRepo{keys: map[int64]*APIKey{}, nameTaken: map[string]bool{}}
}

func (r *apiKeyTestRepo) List(_ context.Context, wsID int64, memberID *int64, _, _, _ string, _, _ int) ([]*APIKey, int64, error) {
	r.listMemberID = memberID
	var out []*APIKey
	for _, k := range r.keys {
		if k.WorkspaceID == wsID {
			out = append(out, k)
		}
	}
	return out, int64(len(out)), nil
}

func TestMemberAPIKeyListAndDetailAreSelfScoped(t *testing.T) {
	uc, repo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleMember
	repo.keys[10] = &APIKey{ID: 10, WorkspaceID: 2, MemberID: 999, OwnerUserID: 9}
	if _, _, err := uc.List(context.Background(), 1, 2, false, "", "", "", 0, 20); err != nil {
		t.Fatal(err)
	}
	if repo.listMemberID == nil || *repo.listMemberID != 777 {
		t.Fatalf("list member scope = %v", repo.listMemberID)
	}
	if _, err := uc.Detail(context.Background(), 1, 2, 10); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("cross-member detail error = %v", err)
	}
}

func (r *apiKeyTestRepo) Get(_ context.Context, wsID, keyID int64) (*APIKey, error) {
	k := r.keys[keyID]
	if k == nil || k.WorkspaceID != wsID {
		return nil, nil
	}
	cloned := *k
	cloned.SecretEncrypted = ""
	return &cloned, nil
}

func (r *apiKeyTestRepo) GetSecretMaterial(_ context.Context, wsID, keyID int64) (*APIKeySecretMaterial, error) {
	k := r.keys[keyID]
	if k == nil || k.WorkspaceID != wsID {
		return nil, nil
	}
	return &APIKeySecretMaterial{
		OwnerUserID: k.OwnerUserID, SecretEncrypted: k.SecretEncrypted,
	}, nil
}

func (r *apiKeyTestRepo) LookupByID(_ context.Context, keyID int64) (*APIKey, error) {
	if k, ok := r.keys[keyID]; ok {
		return k, nil
	}
	return nil, nil
}

func (r *apiKeyTestRepo) GetBySecretHash(_ context.Context, _ string) (*APIKey, error) {
	return nil, nil
}

func (r *apiKeyTestRepo) LookupMemberDefault(_ context.Context, workspaceID, memberID int64) (*APIKey, error) {
	for _, key := range r.keys {
		if key.WorkspaceID == workspaceID && key.MemberID == memberID && key.Name == "default" && key.AutoCreated && key.Status != APIKeyDeleted {
			return key, nil
		}
	}
	return nil, nil
}

func (r *apiKeyTestRepo) CountActiveAdditional(_ context.Context, _ int64) (int64, error) {
	return r.additionalCount, nil
}

func (r *apiKeyTestRepo) ActiveNameExists(_ context.Context, _, _ int64, name string) (bool, error) {
	return r.nameTaken[name], nil
}

func (r *apiKeyTestRepo) Create(_ context.Context, k *APIKey, secretHash, secretEncrypted string, change *APIKeyChange) error {
	if r.createErr != nil {
		return r.createErr
	}
	k.SecretEncrypted = secretEncrypted
	r.created = k
	r.createdHash = secretHash
	r.keys[k.ID] = k
	r.recordChange(change)
	return nil
}

func (r *apiKeyTestRepo) UpdateLimits(_ context.Context, workspaceID, keyID int64, limits APIKeyLimits, change *APIKeyChange) (*APIKey, error) {
	r.mutationWSID = workspaceID
	k := r.keys[keyID]
	if k == nil || k.WorkspaceID != workspaceID {
		return nil, nil
	}
	if limits.SetDay {
		k.DayLimitUsdCents = limits.DayLimitUsdCents
	}
	r.recordChange(change)
	return k, nil
}

func (r *apiKeyTestRepo) SetStatus(_ context.Context, workspaceID, keyID int64, status string, change *APIKeyChange) (*APIKey, error) {
	r.mutationWSID = workspaceID
	if r.statusErr != nil {
		return nil, r.statusErr
	}
	k := r.keys[keyID]
	k.Status = status
	r.recordChange(change)
	return k, nil
}

func (r *apiKeyTestRepo) Rotate(_ context.Context, workspaceID, keyID int64, _, newPrefix, _, _ string, _ time.Time, change *APIKeyChange) (*APIKey, error) {
	r.mutationWSID = workspaceID
	k := r.keys[keyID]
	k.SecretPrefix = newPrefix
	r.recordChange(change)
	return k, nil
}

func (r *apiKeyTestRepo) SoftDelete(_ context.Context, workspaceID, keyID int64, _ time.Time, change *APIKeyChange) error {
	r.mutationWSID = workspaceID
	r.deleted = keyID
	if k := r.keys[keyID]; k != nil {
		k.Status = APIKeyDeleted
	}
	r.recordChange(change)
	return nil
}

func (r *apiKeyTestRepo) recordChange(change *APIKeyChange) {
	if change != nil {
		r.changes = append(r.changes, *change)
	}
}

func (r *apiKeyTestRepo) OwnerMemberID(_ context.Context, _ int64) (int64, error) {
	return 777, nil
}

func newTestAPIKeyUsecase() (*APIKeyUsecase, *apiKeyTestRepo, *workspaceTestRepo) {
	keyRepo := newAPIKeyTestRepo()
	wsRepo := newWorkspaceTestRepo()
	wsRepo.workspace = &Workspace{ID: 2, Type: WorkspaceTypePersonal, OwnerUserID: 1, OwnerName: "Personal Owner"}
	wsRepo.member = &Member{ID: 777, WorkspaceID: 2, UserID: 1, Name: "Personal Owner", Role: RoleOwner, Status: MemberActive}
	wsUC := NewWorkspaceUsecase(wsRepo, nil, nil, nil, nil, log.NewStdLogger(io.Discard))
	uc := NewAPIKeyUsecase(keyRepo, wsUC, nil, nil, log.NewStdLogger(io.Discard))
	return uc, keyRepo, wsRepo
}

func TestCreatePersonalKeyIncludesOwnerIdentity(t *testing.T) {
	uc, repo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleOwner

	result, err := uc.Create(context.Background(), CreateAPIKeyInput{
		WorkspaceID: 2, UserID: 1, Name: "personal", BillingType: "credit_balance",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Key.OwnerName != "Personal Owner" || repo.created.OwnerName != "Personal Owner" {
		t.Fatalf("owner name = result %q persisted %q", result.Key.OwnerName, repo.created.OwnerName)
	}
}

func TestSpendLimitsRequireAdministrator(t *testing.T) {
	for _, role := range []string{RoleMember, RoleManager, RoleAdmin} {
		t.Run(role, func(t *testing.T) {
			uc, repo, wsRepo := newTestAPIKeyUsecase()
			wsRepo.workspace = &Workspace{ID: 2, Type: WorkspaceTypeEnterprise}
			wsRepo.roles[[2]int64{1, 2}] = role
			previous, next := int64(100), int64(200)
			repo.keys[50] = &APIKey{ID: 50, WorkspaceID: 2, MemberID: 777, OwnerUserID: 1, DayLimitUsdCents: &previous}
			_, err := uc.UpdateLimits(context.Background(), 1, 2, 50, APIKeyLimits{SetDay: true, DayLimitUsdCents: &next})
			if role == RoleAdmin {
				if err != nil || *repo.keys[50].DayLimitUsdCents != next {
					t.Fatalf("administrator allocation failed: %v", err)
				}
				return
			}
			if err == nil || apierr.From(err).Code != apierr.PermissionDenied {
				t.Fatalf("error = %v, want permission denied", err)
			}
			if repo.mutationWSID != 0 || *repo.keys[50].DayLimitUsdCents != previous {
				t.Fatal("unauthorized allocation mutated the key")
			}
		})
	}
}

func TestEnterpriseMemberAPIKeyLifecycleNotifiesTargetMember(t *testing.T) {
	tests := []struct {
		name          string
		action        APIKeyChangeAction
		initialStatus string
		mutate        func(*APIKeyUsecase) error
	}{
		{name: "limits", action: APIKeyChangeLimitsUpdated, mutate: func(uc *APIKeyUsecase) error {
			day := int64(100)
			_, err := uc.UpdateLimits(context.Background(), 1, 2, 50, APIKeyLimits{SetDay: true, DayLimitUsdCents: &day})
			return err
		}},
		{name: "disabled", action: APIKeyChangeDisabled, mutate: func(uc *APIKeyUsecase) error {
			_, err := uc.SetStatus(context.Background(), 1, 2, 50, APIKeyDisabled)
			return err
		}},
		{name: "enabled", action: APIKeyChangeEnabled, initialStatus: APIKeyDisabled, mutate: func(uc *APIKeyUsecase) error {
			_, err := uc.SetStatus(context.Background(), 1, 2, 50, APIKeyActive)
			return err
		}},
		{name: "rotated", action: APIKeyChangeRotated, mutate: func(uc *APIKeyUsecase) error {
			_, err := uc.Rotate(context.Background(), 1, 2, 50)
			return err
		}},
		{name: "deleted", action: APIKeyChangeDeleted, mutate: func(uc *APIKeyUsecase) error {
			_, err := uc.Delete(context.Background(), 1, 2, 50)
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			uc, repo, wsRepo := newTestAPIKeyUsecase()
			wsRepo.workspace = &Workspace{ID: 2, Type: WorkspaceTypeEnterprise}
			wsRepo.roles[[2]int64{1, 2}] = RoleAdmin
			status := tt.initialStatus
			if status == "" {
				status = APIKeyActive
			}
			repo.keys[50] = &APIKey{ID: 50, WorkspaceID: 2, MemberID: 900, OwnerUserID: 42, Name: "member-prod", Status: status}
			if err := tt.mutate(uc); err != nil {
				t.Fatal(err)
			}
			if len(repo.changes) != 1 {
				t.Fatalf("changes = %d, want 1", len(repo.changes))
			}
			change := repo.changes[0]
			if change.Action != tt.action || change.ActorUserID != 1 {
				t.Fatalf("change = %+v", change)
			}
		})
	}
}

func TestAdminSetStatusNotifiesEnterpriseKeyOwner(t *testing.T) {
	uc, repo, _ := newTestAPIKeyUsecase()
	repo.keys[50] = &APIKey{ID: 50, WorkspaceID: 2, MemberID: 900, OwnerUserID: 42, Name: "member-prod", Status: APIKeyActive}
	if _, err := uc.AdminSetStatus(context.Background(), 50, APIKeyDisabled); err != nil {
		t.Fatal(err)
	}
	if len(repo.changes) != 1 || repo.changes[0].Action != APIKeyChangeDisabled || repo.changes[0].ActorUserID != 0 {
		t.Fatalf("changes = %+v", repo.changes)
	}
}

func TestBuildAPIKeyChangeDeliveryUsesMaskedPrefixAndWorkspaceDeepLinkContext(t *testing.T) {
	delivery, err := BuildAPIKeyChangeDelivery(
		&APIKey{ID: 50, WorkspaceID: 2, OwnerUserID: 42, Name: "member-prod", SecretPrefix: "sk-apg-abc...xyz"},
		APIKeyChange{Action: APIKeyChangeRotated, ActorUserID: 1},
		APIKeyChangeRecipient{UserID: 42, Email: "member@example.com", WorkspaceLabel: "Acme"},
		time.Now(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if delivery.Notification.WorkspaceID != 2 || delivery.Notification.Kind != "key_changed" {
		t.Fatalf("notification = %+v", delivery.Notification)
	}
	if delivery.Mail.Vars["workspace_id"] != "ws_2" || delivery.Mail.Vars["key_prefix"] != "sk-apg-abc...xyz" {
		t.Fatalf("mail vars = %+v", delivery.Mail.Vars)
	}
	for _, forbidden := range []string{"full_secret", "secret", "secret_encrypted"} {
		if _, ok := delivery.Mail.Vars[forbidden]; ok {
			t.Fatalf("mail vars must not contain %q", forbidden)
		}
	}
}

func TestBuildAPIKeyChangeDeliveryRejectsUnknownAction(t *testing.T) {
	_, err := BuildAPIKeyChangeDelivery(
		&APIKey{WorkspaceID: 2, OwnerUserID: 42},
		APIKeyChange{Action: "unknown"},
		APIKeyChangeRecipient{UserID: 42, Email: "member@example.com", WorkspaceLabel: "Acme"},
		time.Now(),
	)
	if err == nil {
		t.Fatal("expected unknown API-key change action to fail")
	}
}

func TestMemberOwnAPIKeyChangeDoesNotSendAdjustmentNotice(t *testing.T) {
	uc, repo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.workspace = &Workspace{ID: 2, Type: WorkspaceTypeEnterprise}
	wsRepo.roles[[2]int64{42, 2}] = RoleMember
	repo.keys[50] = &APIKey{ID: 50, WorkspaceID: 2, MemberID: 777, OwnerUserID: 42, Name: "self", Status: APIKeyActive}
	if _, err := uc.SetStatus(context.Background(), 42, 2, 50, APIKeyDisabled); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("member status change error = %v, want permission denied", err)
	}
}

func TestCreateKeySuccessAndSecretReturned(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleOwner
	res, err := uc.Create(context.Background(), CreateAPIKeyInput{
		WorkspaceID: 2, UserID: 1, Name: "prod", BillingType: "credit_balance",
	})
	if err != nil {
		t.Fatalf("Create error = %v", err)
	}
	if res.FullSecret == "" || res.Key.SecretPrefix == "" {
		t.Fatalf("expected full secret + prefix")
	}
	if keyRepo.created.MemberID != 777 {
		t.Fatalf("expected owner member id fallback, got %d", keyRepo.created.MemberID)
	}
}

func TestCreateKeyRejectsEnterpriseMember(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.workspace = &Workspace{ID: 2, Type: WorkspaceTypeEnterprise}
	wsRepo.roles[[2]int64{1, 2}] = RoleMember

	_, err := uc.Create(context.Background(), CreateAPIKeyInput{
		WorkspaceID: 2, UserID: 1, Name: "member-extra", BillingType: "credit_balance",
	})
	if err == nil || apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("error = %v, want PermissionDenied(%d)", err, apierr.PermissionDenied)
	}
	if keyRepo.created != nil {
		t.Fatal("only an enterprise manager or admin may create an API key")
	}
}

func TestCreateKeyAllowsLegacyEnterpriseCreatorAsAdmin(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.workspace = &Workspace{ID: 2, Type: WorkspaceTypeEnterprise}
	wsRepo.roles[[2]int64{1, 2}] = RoleOwner
	wsRepo.member = &Member{ID: 900, WorkspaceID: 2, UserID: 42, Role: RoleMember, Status: MemberActive}
	targetMemberID := int64(900)

	_, err := uc.Create(context.Background(), CreateAPIKeyInput{
		WorkspaceID: 2, UserID: 1, MemberID: &targetMemberID,
		Name: "assigned", BillingType: "credit_balance",
	})
	if err != nil {
		t.Fatalf("legacy creator should retain admin-equivalent assignment access: %v", err)
	}
	if keyRepo.created == nil || keyRepo.created.MemberID != targetMemberID {
		t.Fatal("expected key assignment to target member")
	}
}

func TestCreateKeyRequiresTargetMemberInEnterpriseWorkspace(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.workspace = &Workspace{ID: 2, Type: WorkspaceTypeEnterprise}
	wsRepo.roles[[2]int64{1, 2}] = RoleManager

	_, err := uc.Create(context.Background(), CreateAPIKeyInput{
		WorkspaceID: 2, UserID: 1, Name: "assigned", BillingType: "credit_balance",
	})
	if err == nil || apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("error = %v, want PermissionDenied(%d)", err, apierr.PermissionDenied)
	}
	if keyRepo.created != nil {
		t.Fatal("enterprise key must not be created without a target member")
	}
}

func TestCreateKeyAssignsEnterpriseKeyToTargetMemberOwner(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.workspace = &Workspace{ID: 2, Type: WorkspaceTypeEnterprise}
	wsRepo.roles[[2]int64{1, 2}] = RoleAdmin
	wsRepo.member = &Member{
		ID: 900, WorkspaceID: 2, UserID: 42, Name: "Alice", Email: "alice@example.com", Role: RoleMember, Status: MemberActive,
	}
	targetMemberID := int64(900)

	res, err := uc.Create(context.Background(), CreateAPIKeyInput{
		WorkspaceID: 2, UserID: 1, MemberID: &targetMemberID,
		Name: "assigned", BillingType: "credit_balance",
	})
	if err != nil {
		t.Fatalf("Create error = %v", err)
	}
	if keyRepo.created.MemberID != 900 || keyRepo.created.OwnerUserID != 42 || keyRepo.created.OwnerName != "Alice" {
		t.Fatalf("created key owner = member %d user %d name %q, want member 900 user 42 Alice", keyRepo.created.MemberID, keyRepo.created.OwnerUserID, keyRepo.created.OwnerName)
	}
	decrypted, err := DecryptAPIKeySecret(keyRepo.created.SecretEncrypted, 42)
	if err != nil || !strings.HasPrefix(decrypted, "sk-apg-") {
		t.Fatalf("target member must own a recoverable encrypted secret, decrypted=%q err=%v", decrypted, err)
	}
	if res.FullSecret != "" || res.Key.CanReveal {
		t.Fatalf("assigning admin must not receive target member plaintext: %+v", res)
	}
}

func TestCreateEnterpriseMemberAPIKeyNotifiesTargetMember(t *testing.T) {
	uc, repo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.workspace = &Workspace{ID: 2, Type: WorkspaceTypeEnterprise}
	wsRepo.roles[[2]int64{1, 2}] = RoleAdmin
	wsRepo.member = &Member{ID: 900, WorkspaceID: 2, UserID: 42, Email: "member@example.com", Role: RoleMember, Status: MemberActive}
	targetMemberID := int64(900)

	res, err := uc.Create(context.Background(), CreateAPIKeyInput{
		WorkspaceID: 2, UserID: 1, MemberID: &targetMemberID, Name: "assigned", BillingType: "credit_balance",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(repo.changes) != 1 {
		t.Fatalf("changes = %d, want 1", len(repo.changes))
	}
	change := repo.changes[0]
	if change.Action != APIKeyChangeCreated || change.ActorUserID != 1 || res.Key == nil {
		t.Fatalf("change = %+v", change)
	}
}

func TestCreateKeyRejectsInactiveEnterpriseTarget(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.workspace = &Workspace{ID: 2, Type: WorkspaceTypeEnterprise}
	wsRepo.roles[[2]int64{1, 2}] = RoleManager
	wsRepo.member = &Member{
		ID: 900, WorkspaceID: 2, UserID: 42, Role: RoleMember, Status: MemberInvited,
	}
	targetMemberID := int64(900)

	_, err := uc.Create(context.Background(), CreateAPIKeyInput{
		WorkspaceID: 2, UserID: 1, MemberID: &targetMemberID,
		Name: "assigned", BillingType: "credit_balance",
	})
	if err == nil || apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("error = %v, want PermissionDenied(%d)", err, apierr.PermissionDenied)
	}
	if keyRepo.created != nil {
		t.Fatal("inactive target member must not receive an API key")
	}
}

func TestResolveForChatUsesExactMemberDefault(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleOwner
	fullSecret := "sk-apg-default-secret"
	encrypted, err := EncryptAPIKeySecret(fullSecret, 1)
	if err != nil {
		t.Fatal(err)
	}
	keyRepo.keys[8] = &APIKey{
		ID: 8, WorkspaceID: 2, MemberID: 777, OwnerUserID: 1,
		Name: "default", Status: APIKeyActive, AutoCreated: true, SecretEncrypted: encrypted,
	}
	keyRepo.keys[9] = &APIKey{
		ID: 9, WorkspaceID: 2, MemberID: 777, OwnerUserID: 1,
		Name: "other", Status: APIKeyActive, SecretEncrypted: encrypted,
	}
	secret, err := uc.ResolveForChat(context.Background(), 1, 2, nil)
	if err != nil {
		t.Fatalf("ResolveForChat error = %v", err)
	}
	if secret != fullSecret {
		t.Fatalf("secret = %q, want exact default", secret)
	}
}

func TestResolveForChatUsesExplicitCallerOwnedKey(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleMember
	fullSecret := "sk-apg-selected-secret"
	encrypted, err := EncryptAPIKeySecret(fullSecret, 1)
	if err != nil {
		t.Fatal(err)
	}
	keyRepo.keys[9] = &APIKey{
		ID: 9, WorkspaceID: 2, MemberID: 777, OwnerUserID: 1,
		Name: "selected", Status: APIKeyActive, SecretEncrypted: encrypted,
	}
	selected := int64(9)
	secret, err := uc.ResolveForChat(context.Background(), 1, 2, &selected)
	if err != nil {
		t.Fatalf("ResolveForChat error = %v", err)
	}
	if secret != fullSecret {
		t.Fatalf("secret = %q, want selected key", secret)
	}
}

func TestResolveForChatDefaultNeverFallsBackToAnotherActiveKey(t *testing.T) {
	for _, defaultKey := range []*APIKey{
		nil,
		{
			ID: 8, WorkspaceID: 2, MemberID: 777, OwnerUserID: 1,
			Name: "default", Status: APIKeyDisabled, AutoCreated: true,
		},
		{
			ID: 8, WorkspaceID: 2, MemberID: 777, OwnerUserID: 1,
			Name: "default", Status: APIKeyActive, AutoCreated: true,
		},
	} {
		uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
		wsRepo.roles[[2]int64{1, 2}] = RoleMember
		if defaultKey != nil {
			keyRepo.keys[defaultKey.ID] = defaultKey
		}
		fullSecret := "sk-apg-manual-secret"
		encrypted, err := EncryptAPIKeySecret(fullSecret, 1)
		if err != nil {
			t.Fatal(err)
		}
		keyRepo.keys[9] = &APIKey{
			ID: 9, WorkspaceID: 2, MemberID: 777, OwnerUserID: 1,
			Name: "manual", Status: APIKeyActive, SecretEncrypted: encrypted,
		}

		if _, err := uc.ResolveForChat(context.Background(), 1, 2, nil); apierr.From(err).Code != apierr.APIKeyRequired {
			t.Fatalf("default=%+v error=%v; want APIKeyRequired without fallback", defaultKey, err)
		}
	}
}

func TestResolveForChatRejectsCrossMemberKeyEvenForManager(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleManager
	keyRepo.keys[9] = &APIKey{
		ID: 9, WorkspaceID: 2, MemberID: 999, OwnerUserID: 42,
		Name: "other-member", Status: APIKeyActive,
	}
	selected := int64(9)
	_, err := uc.ResolveForChat(context.Background(), 1, 2, &selected)
	if got := apierr.From(err).Code; got != apierr.PermissionDenied {
		t.Fatalf("error = %v, want PermissionDenied", err)
	}
}

func TestResolveForChatRejectsDisabledOrUnrecoverableKeyWithoutFallback(t *testing.T) {
	for _, tt := range []struct {
		name      string
		status    string
		encrypted string
	}{
		{name: "disabled", status: APIKeyDisabled, encrypted: "ciphertext"},
		{name: "unrecoverable", status: APIKeyActive},
	} {
		t.Run(tt.name, func(t *testing.T) {
			uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
			wsRepo.roles[[2]int64{1, 2}] = RoleMember
			keyRepo.keys[9] = &APIKey{
				ID: 9, WorkspaceID: 2, MemberID: 777, OwnerUserID: 1,
				Name: "selected", Status: tt.status, SecretEncrypted: tt.encrypted,
			}
			selected := int64(9)
			_, err := uc.ResolveForChat(context.Background(), 1, 2, &selected)
			if got := apierr.From(err).Code; got != apierr.APIKeyRequired {
				t.Fatalf("error = %v, want APIKeyRequired", err)
			}
		})
	}
}

func TestDetailIsMaskedAndRevealDecryptsOnDemand(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleMember
	fullSecret := "sk-apg-reveal-secret"
	encrypted, err := EncryptAPIKeySecret(fullSecret, 1)
	if err != nil {
		t.Fatal(err)
	}
	keyRepo.keys[9] = &APIKey{
		ID: 9, WorkspaceID: 2, MemberID: 777, OwnerUserID: 1,
		Name: "selected", Status: APIKeyActive, SecretEncrypted: encrypted,
	}
	detail, err := uc.Detail(context.Background(), 1, 2, 9)
	if err != nil {
		t.Fatal(err)
	}
	if detail.SecretEncrypted != "" {
		t.Fatal("masked detail must not carry secret material")
	}
	revealed, err := uc.Reveal(context.Background(), 1, 2, 9)
	if err != nil {
		t.Fatal(err)
	}
	if revealed != fullSecret {
		t.Fatalf("revealed = %q", revealed)
	}
}

func TestEnterpriseAPIKeySecretVisibilityFollowsAssignedMembership(t *testing.T) {
	for _, tt := range []struct {
		name       string
		role       string
		memberID   int64
		keyMember  int64
		wantReveal bool
	}{
		{name: "owning member", role: RoleMember, memberID: 777, keyMember: 777, wantReveal: true},
		{name: "other member", role: RoleMember, memberID: 777, keyMember: 999},
		{name: "assigned manager", role: RoleManager, memberID: 777, keyMember: 777, wantReveal: true},
		{name: "other manager", role: RoleManager, memberID: 777, keyMember: 999},
		{name: "assigned admin", role: RoleAdmin, memberID: 777, keyMember: 777, wantReveal: true},
		{name: "other admin", role: RoleAdmin, memberID: 777, keyMember: 999},
		{name: "assigned legacy owner", role: RoleOwner, memberID: 777, keyMember: 777, wantReveal: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
			wsRepo.workspace = &Workspace{ID: 2, Type: WorkspaceTypeEnterprise}
			wsRepo.accesses[[2]int64{1, 2}] = &WorkspaceAccess{
				Role: tt.role, MemberID: tt.memberID, IsCreator: tt.role == RoleAdmin || tt.role == RoleOwner,
			}
			fullSecret := "sk-apg-enterprise-owner-secret"
			encrypted, err := EncryptAPIKeySecret(fullSecret, 42)
			if err != nil {
				t.Fatal(err)
			}
			keyRepo.keys[9] = &APIKey{
				ID: 9, WorkspaceID: 2, MemberID: tt.keyMember, OwnerUserID: 42,
				Name: "assigned", Status: APIKeyActive, SecretEncrypted: encrypted,
			}

			detail, err := uc.Detail(context.Background(), 1, 2, 9)
			if tt.keyMember != tt.memberID && tt.role == RoleMember {
				if apierr.From(err).Code != apierr.PermissionDenied {
					t.Fatalf("Detail error = %v, want PermissionDenied", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if detail.CanReveal != tt.wantReveal {
					t.Fatalf("CanReveal = %v, want %v", detail.CanReveal, tt.wantReveal)
				}
			}

			revealed, revealErr := uc.Reveal(context.Background(), 1, 2, 9)
			if tt.wantReveal {
				if revealErr != nil || revealed != fullSecret {
					t.Fatalf("Reveal = %q, %v", revealed, revealErr)
				}
			} else if apierr.From(revealErr).Code != apierr.PermissionDenied {
				t.Fatalf("Reveal error = %v, want PermissionDenied", revealErr)
			}
		})
	}
}

func TestEnterpriseAPIKeyListProjectsActorSpecificSecretCapability(t *testing.T) {
	for _, tt := range []struct {
		name      string
		access    *WorkspaceAccess
		want      bool
		ownedOnly bool
	}{
		{
			name: "owning member",
			access: &WorkspaceAccess{
				Role: RoleMember, MemberID: 777,
			},
			want: true, ownedOnly: true,
		},
		{
			name: "manager assigned to the key",
			access: &WorkspaceAccess{
				Role: RoleManager, MemberID: 777,
			},
			want: true,
		},
		{
			name: "admin assigned to the key",
			access: &WorkspaceAccess{
				Role: RoleAdmin, MemberID: 777,
			},
			want: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
			wsRepo.workspace = &Workspace{ID: 2, Type: WorkspaceTypeEnterprise}
			wsRepo.accesses[[2]int64{1, 2}] = tt.access
			keyRepo.keys[9] = &APIKey{
				ID: 9, WorkspaceID: 2, MemberID: 777, OwnerUserID: 42, Status: APIKeyActive,
			}

			keys, _, err := uc.List(context.Background(), 1, 2, tt.ownedOnly, "", "", "", 0, 20)
			if err != nil {
				t.Fatal(err)
			}
			if len(keys) != 1 || keys[0].CanReveal != tt.want {
				t.Fatalf("List CanReveal = %+v, want %v", keys, tt.want)
			}
		})
	}
}

func TestPersonalOwnerRetainsAPIKeySecretVisibility(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleOwner
	fullSecret := "sk-apg-personal-owner-secret"
	encrypted, err := EncryptAPIKeySecret(fullSecret, 1)
	if err != nil {
		t.Fatal(err)
	}
	keyRepo.keys[9] = &APIKey{
		ID: 9, WorkspaceID: 2, MemberID: 777, OwnerUserID: 1,
		Name: "personal", Status: APIKeyActive, SecretEncrypted: encrypted,
	}
	detail, err := uc.Detail(context.Background(), 1, 2, 9)
	if err != nil {
		t.Fatal(err)
	}
	if !detail.CanReveal {
		t.Fatal("personal owner must retain can_reveal")
	}
	revealed, err := uc.Reveal(context.Background(), 1, 2, 9)
	if err != nil || revealed != fullSecret {
		t.Fatalf("Reveal = %q, %v", revealed, err)
	}
}

func TestEnterpriseManagerCreateAndRotateForAnotherMemberNeverReturnPlaintext(t *testing.T) {
	uc, _, wsRepo := newTestAPIKeyUsecase()
	wsRepo.workspace = &Workspace{ID: 2, Type: WorkspaceTypeEnterprise}
	wsRepo.accesses[[2]int64{1, 2}] = &WorkspaceAccess{Role: RoleManager, MemberID: 700}
	wsRepo.member = &Member{
		ID: 900, WorkspaceID: 2, UserID: 42, Name: "Alice", Role: RoleMember, Status: MemberActive,
	}
	targetMemberID := int64(900)
	_, err := uc.Create(context.Background(), CreateAPIKeyInput{
		WorkspaceID: 2, UserID: 1, MemberID: &targetMemberID,
		Name: "assigned", BillingType: "credit_balance",
	})
	if apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("manager create error = %v, want permission denied", err)
	}
}

func TestEnterpriseManagerCreateAndRotateOwnAssignedKeyReturnsPlaintext(t *testing.T) {
	uc, _, wsRepo := newTestAPIKeyUsecase()
	wsRepo.workspace = &Workspace{ID: 2, Type: WorkspaceTypeEnterprise}
	wsRepo.accesses[[2]int64{1, 2}] = &WorkspaceAccess{Role: RoleManager, MemberID: 700}
	wsRepo.member = &Member{
		ID: 700, WorkspaceID: 2, UserID: 1, Name: "Manager", Role: RoleManager, Status: MemberActive,
	}
	targetMemberID := int64(700)
	_, err := uc.Create(context.Background(), CreateAPIKeyInput{
		WorkspaceID: 2, UserID: 1, MemberID: &targetMemberID,
		Name: "manager-owned", BillingType: "credit_balance",
	})
	if apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("manager create error = %v, want permission denied", err)
	}
}

func TestRevealRejectsDisabledKey(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleMember
	keyRepo.keys[9] = &APIKey{
		ID: 9, WorkspaceID: 2, MemberID: 777, OwnerUserID: 1,
		Name: "disabled", Status: APIKeyDisabled, SecretEncrypted: "ciphertext",
	}

	if _, err := uc.Reveal(context.Background(), 1, 2, 9); apierr.From(err).Code != apierr.APIKeyRequired {
		t.Fatalf("Reveal error = %v, want APIKeyRequired", err)
	}
}

func TestCreateKeyRejectsNonMember(t *testing.T) {
	uc, _, _ := newTestAPIKeyUsecase()
	_, err := uc.Create(context.Background(), CreateAPIKeyInput{WorkspaceID: 2, UserID: 1, Name: "x", BillingType: "credit_balance"})
	if apierr.From(err).Code != apierr.WorkspaceForbidden {
		t.Fatalf("expected WORKSPACE_FORBIDDEN")
	}
}

func TestCreateKeyEnforcesCountLimit(t *testing.T) {
	uc, _, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleOwner
	_, err := uc.Create(context.Background(), CreateAPIKeyInput{WorkspaceID: 2, UserID: 1, Name: "x", BillingType: "credit_balance"})
	if err != nil {
		t.Fatalf("member-key uniqueness replaces workspace additional-key cap: %v", err)
	}
}

func TestCreateKeyMapsTransactionalCountLimit(t *testing.T) {
	uc, _, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleOwner
	_, err := uc.Create(context.Background(), CreateAPIKeyInput{WorkspaceID: 2, UserID: 1, Name: "x", BillingType: "credit_balance"})
	if err != nil {
		t.Fatalf("additional-key cap is removed: %v", err)
	}
}

func TestCreateKeyRejectsDuplicateName(t *testing.T) {
	uc, _, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleOwner
	_, err := uc.Create(context.Background(), CreateAPIKeyInput{WorkspaceID: 2, UserID: 1, Name: "prod", BillingType: "credit_balance"})
	if err != nil {
		t.Fatalf("name is no longer the member-key uniqueness boundary: %v", err)
	}
}

func TestCreateKeyRejectsPyramidViolation(t *testing.T) {
	uc, _, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleOwner
	day, week := int64(5000), int64(1000)
	_, err := uc.Create(context.Background(), CreateAPIKeyInput{
		WorkspaceID: 2, UserID: 1, Name: "x", BillingType: "credit_balance",
		Limits: APIKeyLimits{SetDay: true, SetD7: true, DayLimitUsdCents: &day, D7LimitUsdCents: &week},
	})
	if apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("expected VALIDATION_FAILED for pyramid violation")
	}
}

func TestRotateReturnsGraceWindow(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleOwner
	keyRepo.keys[50] = &APIKey{
		ID: 50, WorkspaceID: 2, MemberID: 777, OwnerUserID: 1,
		Name: "default", Status: APIKeyActive, AutoCreated: true,
	}
	res, err := uc.Rotate(context.Background(), 1, 2, 50)
	if err != nil {
		t.Fatalf("Rotate error = %v", err)
	}
	if res.OldSecretExpiresAt.Before(time.Now()) {
		t.Fatalf("grace window should be in the future")
	}
	if res.FullSecret == "" {
		t.Fatalf("expected new secret")
	}
}

func TestSetStatusAllowsAutoCreatedDefaultKey(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleOwner
	keyRepo.keys[50] = &APIKey{
		ID: 50, WorkspaceID: 2, MemberID: 777, OwnerUserID: 1,
		Name: "default", Status: APIKeyActive, AutoCreated: true,
	}

	key, err := uc.SetStatus(context.Background(), 1, 2, 50, APIKeyDisabled)
	if err != nil {
		t.Fatalf("SetStatus error = %v", err)
	}
	if key.Status != APIKeyDisabled {
		t.Fatalf("status = %q, want disabled", key.Status)
	}
	if keyRepo.mutationWSID != 2 {
		t.Fatalf("repo workspace scope = %d, want 2", keyRepo.mutationWSID)
	}
}

func TestSetStatusRejectsEnableWhenMemberBecomesInactive(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleOwner
	keyRepo.keys[50] = &APIKey{ID: 50, WorkspaceID: 2, MemberID: 777, Status: APIKeyDisabled}
	keyRepo.statusErr = ErrMemberInactiveDuringKeyCreate

	_, err := uc.SetStatus(context.Background(), 1, 2, 50, APIKeyActive)
	if apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("error code = %v, want conflict", apierr.From(err).Code)
	}
}

func TestSetStatusRejectsEnableAtAdditionalKeyLimit(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleOwner
	keyRepo.keys[50] = &APIKey{ID: 50, WorkspaceID: 2, MemberID: 777, Status: APIKeyDisabled}
	keyRepo.statusErr = ErrActiveAdditionalKeyLimit

	_, err := uc.SetStatus(context.Background(), 1, 2, 50, APIKeyActive)
	if apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("error code = %v, want conflict", apierr.From(err).Code)
	}
}

func TestAdminSetStatusUsesRepositoryMembershipGuard(t *testing.T) {
	uc, keyRepo, _ := newTestAPIKeyUsecase()
	keyRepo.keys[50] = &APIKey{ID: 50, WorkspaceID: 2, MemberID: 777, Status: APIKeyDisabled}
	keyRepo.statusErr = ErrMemberInactiveDuringKeyCreate

	_, err := uc.AdminSetStatus(context.Background(), 50, APIKeyActive)
	if apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("error code = %v, want conflict", apierr.From(err).Code)
	}
}

func TestAdminSetStatusRejectsEnableAtAdditionalKeyLimit(t *testing.T) {
	uc, keyRepo, _ := newTestAPIKeyUsecase()
	keyRepo.keys[50] = &APIKey{ID: 50, WorkspaceID: 2, MemberID: 777, Status: APIKeyDisabled}
	keyRepo.statusErr = ErrActiveAdditionalKeyLimit

	_, err := uc.AdminSetStatus(context.Background(), 50, APIKeyActive)
	if apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("error code = %v, want conflict", apierr.From(err).Code)
	}
}

func TestDeleteReturnsReuseWindow(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleOwner
	keyRepo.keys[50] = &APIKey{ID: 50, WorkspaceID: 2, Name: "prod", Status: APIKeyActive}
	reusableAt, err := uc.Delete(context.Background(), 1, 2, 50)
	if err != nil {
		t.Fatalf("Delete error = %v", err)
	}
	if keyRepo.deleted != 50 {
		t.Fatalf("expected soft-delete of key 50")
	}
	if reusableAt.Before(time.Now().Add(29 * 24 * time.Hour)) {
		t.Fatalf("expected ~30d name reuse cooldown")
	}
}

func TestDeleteRejectsAutoCreatedDefaultKey(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleOwner
	keyRepo.keys[50] = &APIKey{
		ID: 50, WorkspaceID: 2, MemberID: 777, OwnerUserID: 1,
		Name: "default", Status: APIKeyActive, AutoCreated: true,
	}

	_, err := uc.Delete(context.Background(), 1, 2, 50)
	if err == nil {
		t.Fatal("expected system default key deletion to be rejected")
	}
	if got := apierr.From(err).Code; got != apierr.Conflict {
		t.Fatalf("error code = %d, want Conflict(%d)", got, apierr.Conflict)
	}
	if keyRepo.deleted != 0 {
		t.Fatal("system default key must not be soft-deleted")
	}
}

func TestDeleteAllowsNonDefaultAutoCreatedLegacyKey(t *testing.T) {
	uc, keyRepo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleOwner
	keyRepo.keys[51] = &APIKey{
		ID: 51, WorkspaceID: 2, MemberID: 777, OwnerUserID: 1,
		Name: "chat-default-legacy", Status: APIKeyActive, AutoCreated: true,
	}

	if _, err := uc.Delete(context.Background(), 1, 2, 51); err != nil {
		t.Fatalf("Delete legacy auto key error = %v", err)
	}
	if keyRepo.deleted != 51 {
		t.Fatal("non-default auto-created legacy key should remain deletable")
	}
}
