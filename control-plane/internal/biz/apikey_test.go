package biz

import (
	"context"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type keyIdentityRepo struct{ roles map[int64]string }

func (r *keyIdentityRepo) ResolveUserIdentity(_ context.Context, id int64) (*UserIdentity, error) {
	role, ok := r.roles[id]
	if !ok {
		return nil, nil
	}
	return &UserIdentity{UserID: id, Role: role}, nil
}

type testAPIKeyRepo struct {
	APIKeyRepo
	keys        map[int64]*APIKey
	vis         *APIKeyVisibility
	secretReads int
	secret      *APIKeySecretMaterial
	setErr      error
	nextID      int64
}

func (r *testAPIKeyRepo) Get(_ context.Context, id int64) (*APIKey, error) {
	if k := r.keys[id]; k != nil {
		copy := *k
		return &copy, nil
	}
	return nil, nil
}
func (r *testAPIKeyRepo) LookupUserDefault(ctx context.Context, id int64) (*APIKey, error) {
	for _, k := range r.keys {
		if k.ScopeType == APIKeyScopeUser && k.ScopeID == id {
			return r.Get(ctx, k.ID)
		}
	}
	return nil, nil
}
func (r *testAPIKeyRepo) List(ctx context.Context, vis *APIKeyVisibility, _, _, _ string, _ int64, _, _ int) ([]*APIKey, int64, error) {
	r.vis = vis
	out := []*APIKey{}
	for _, k := range r.keys {
		if vis == nil || (k.ScopeType == APIKeyScopeUser && k.ScopeID == vis.UserID) {
			v, _ := r.Get(ctx, k.ID)
			out = append(out, v)
		}
	}
	return out, int64(len(out)), nil
}
func (r *testAPIKeyRepo) GetSecretMaterial(context.Context, int64) (*APIKeySecretMaterial, error) {
	r.secretReads++
	return r.secret, nil
}
func (r *testAPIKeyRepo) SetStatus(ctx context.Context, id int64, status string) (*APIKey, error) {
	if r.setErr != nil {
		return nil, r.setErr
	}
	r.keys[id].Status = status
	return r.Get(ctx, id)
}
func (r *testAPIKeyRepo) UpdateLimits(ctx context.Context, id int64, l APIKeyLimits) (*APIKey, error) {
	r.keys[id].DayLimitUsdCents = l.DayLimitUsdCents
	return r.Get(ctx, id)
}
func (r *testAPIKeyRepo) CreateForUser(_ context.Context, userID int64, name, _ string, limits APIKeyLimits) (*APIKey, string, error) {
	for _, k := range r.keys {
		if k.ScopeType == APIKeyScopeUser && k.ScopeID == userID {
			return nil, "", apierr.New(apierr.UserKeyExists, "member already has an API key")
		}
	}
	if r.nextID < 100 {
		r.nextID = 100
	}
	r.nextID++
	id := r.nextID
	key := &APIKey{
		ID: id, ScopeType: APIKeyScopeUser, ScopeID: userID, UserID: userID,
		Name: name, Status: APIKeyActive, DayLimitUsdCents: limits.DayLimitUsdCents,
		D7LimitUsdCents: limits.D7LimitUsdCents, D30LimitUsdCents: limits.D30LimitUsdCents,
	}
	r.keys[id] = key
	copy := *key
	return &copy, "sk-apg-test-secret", nil
}
func (r *testAPIKeyRepo) ReassignForUser(_ context.Context, userID int64) (*APIKey, string, error) {
	for id, k := range r.keys {
		if k.ScopeType == APIKeyScopeUser && k.ScopeID == userID {
			delete(r.keys, id)
		}
	}
	return r.CreateForUser(context.Background(), userID, "default", "", APIKeyLimits{})
}
func newTestAPIKeyUsecase() (*APIKeyUsecase, *testAPIKeyRepo, *keyIdentityRepo) {
	r := &testAPIKeyRepo{keys: map[int64]*APIKey{
		10: {ID: 10, ScopeType: APIKeyScopeUser, ScopeID: 1, UserID: 1, Status: APIKeyActive},
		20: {ID: 20, ScopeType: APIKeyScopeUser, ScopeID: 2, UserID: 2, Status: APIKeyActive},
	}}
	i := &keyIdentityRepo{roles: map[int64]string{1: RoleMember, 2: RoleMember, 3: RoleAdmin}}
	return NewAPIKeyUsecase(r, NewIdentityUsecase(i), nil, nil), r, i
}
func TestAPIKeyAccessUsesUserOwnership(t *testing.T) {
	ctx := context.Background()
	uc, r, _ := newTestAPIKeyUsecase()
	rows, n, err := uc.List(ctx, 1, false, "", "", "", 0, 0, 20)
	if err != nil || n != 1 || len(rows) != 1 || rows[0].UserID != 1 || r.vis == nil || r.vis.UserID != 1 {
		t.Fatalf("member listing: %v %d %v", rows, n, err)
	}
	if _, err := uc.Detail(ctx, 1, 20); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("cross user detail: %v", err)
	}
	rows, n, err = uc.List(ctx, 3, false, "", "", "", 0, 0, 20)
	if err != nil || n != 2 || r.vis != nil {
		t.Fatalf("admin listing: %v %d %v", rows, n, err)
	}
	for _, k := range rows {
		if k.CanReveal {
			t.Fatal("admin may not reveal others' secrets")
		}
	}
	if _, err := uc.Reveal(ctx, 3, 10); apierr.From(err).Code != apierr.PermissionDenied || r.secretReads != 0 {
		t.Fatalf("admin secret access: %v reads=%d", err, r.secretReads)
	}
}
func TestAPIKeyRevealRechecksSecretOwnershipAndStatus(t *testing.T) {
	ctx := context.Background()
	uc, r, _ := newTestAPIKeyUsecase()
	encrypted, err := EncryptAPIKeySecret("sk-owned-key", APIKeyScopeUser, 1)
	if err != nil {
		t.Fatal(err)
	}
	r.secret = &APIKeySecretMaterial{ScopeType: APIKeyScopeUser, ScopeID: 1, SecretEncrypted: encrypted}
	secret, err := uc.Reveal(ctx, 1, 10)
	if err != nil || secret != "sk-owned-key" {
		t.Fatalf("reveal: %q %v", secret, err)
	}
	r.secret.ScopeID = 2
	if _, err := uc.Reveal(ctx, 1, 10); err == nil {
		t.Fatal("changed owner revealed secret")
	}
	r.secret.ScopeID = 1
	r.keys[10].Status = APIKeyDisabled
	r.secretReads = 0
	if _, err := uc.Reveal(ctx, 1, 10); err == nil || r.secretReads != 0 {
		t.Fatal("disabled key reached secret material")
	}
}
func TestAPIKeyStatusRules(t *testing.T) {
	ctx := context.Background()
	uc, r, _ := newTestAPIKeyUsecase()
	// Members may toggle their own personal key.
	if _, err := uc.SetStatus(ctx, 1, 10, APIKeyDisabled); err != nil {
		t.Fatalf("own key status: %v", err)
	}
	// Members may not toggle anyone else's key.
	if _, err := uc.SetStatus(ctx, 1, 20, APIKeyDisabled); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("foreign key status: %v", err)
	}
	// Limits stay administrator-only.
	if _, err := uc.UpdateLimits(ctx, 1, 10, APIKeyLimits{}); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("member limits: %v", err)
	}
	r.setErr = ErrOwnerInactiveDuringKeyEnable
	if _, err := uc.SetStatus(ctx, 3, 10, APIKeyActive); apierr.From(err).Code != apierr.KeyOwnerInactive {
		t.Fatalf("concurrent enable: %v", err)
	}
	r.setErr = nil
	// Project keys mirror their project; no caller may flip them directly.
	r.keys[30] = &APIKey{ID: 30, ScopeType: APIKeyScopeProject, ScopeID: 9, Status: APIKeyActive}
	if _, err := uc.SetStatus(ctx, 3, 30, APIKeyDisabled); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("admin project key status: %v", err)
	}
	if _, err := uc.AdminSetStatus(ctx, 30, APIKeyDisabled); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("inner admin project key status: %v", err)
	}
	if r.keys[30].Status != APIKeyActive {
		t.Fatalf("project key status changed: %s", r.keys[30].Status)
	}
}
func TestAPIKeyLimitValidation(t *testing.T) {
	ptr := func(v int64) *int64 { return &v }
	for _, l := range []APIKeyLimits{{DayLimitUsdCents: ptr(-1)}, {DayLimitUsdCents: ptr(2), D7LimitUsdCents: ptr(1)}, {D7LimitUsdCents: ptr(2), D30LimitUsdCents: ptr(1)}, {DayLimitUsdCents: ptr(2), D30LimitUsdCents: ptr(1)}} {
		if validateKeyLimitPyramid(l) == nil {
			t.Fatalf("accepted invalid limits: %+v", l)
		}
	}
	if err := validateKeyLimitPyramid(APIKeyLimits{DayLimitUsdCents: ptr(0), D7LimitUsdCents: ptr(1), D30LimitUsdCents: ptr(2)}); err != nil {
		t.Fatal(err)
	}
}
func TestProjectKeySecretUsesSeparateDerivation(t *testing.T) {
	ciphertext, err := EncryptAPIKeySecret("sk-project-key", APIKeyScopeProject, 77)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecryptAPIKeySecret(ciphertext, APIKeyScopeUser, 77); err == nil {
		t.Fatal("user derivation decrypted project secret")
	}
	plain, err := DecryptAPIKeySecret(ciphertext, APIKeyScopeProject, 77)
	if err != nil || plain != "sk-project-key" {
		t.Fatalf("project decrypt: %q %v", plain, err)
	}
}

func TestAPIKeyCreateAdminAssigns(t *testing.T) {
	ctx := context.Background()
	uc, _, _ := newTestAPIKeyUsecase()
	if _, _, err := uc.Create(ctx, 1, 99, "agent", "", APIKeyLimits{}); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("member create: %v", err)
	}
	if _, _, err := uc.Create(ctx, 3, 1, "dup", "", APIKeyLimits{}); apierr.From(err).Code != apierr.UserKeyExists {
		t.Fatalf("duplicate create: %v", err)
	}
	key, secret, err := uc.Create(ctx, 3, 99, "ops", "support", APIKeyLimits{})
	if err != nil || key == nil || key.ScopeID != 99 || key.Name != "ops" || secret == "" {
		t.Fatalf("admin create: key=%+v secret=%q err=%v", key, secret, err)
	}
}

func TestAPIKeyReassignReplacesExisting(t *testing.T) {
	ctx := context.Background()
	uc, r, _ := newTestAPIKeyUsecase()
	if _, _, err := uc.Reassign(ctx, 1, 99); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("member reassign: %v", err)
	}
	first, secret, err := uc.Reassign(ctx, 3, 1)
	if err != nil || first == nil || secret == "" || first.ScopeID != 1 {
		t.Fatalf("reassign existing: %+v %q %v", first, secret, err)
	}
	if _, ok := r.keys[10]; ok {
		t.Fatal("old personal key still present")
	}
	second, nextSecret, err := uc.Reassign(ctx, 3, 1)
	if err != nil || second == nil || nextSecret == "" || second.ID == first.ID {
		t.Fatalf("second reassign: %+v %q %v", second, nextSecret, err)
	}
}
