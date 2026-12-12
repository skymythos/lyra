package biz

import (
	"context"
	"io"
	"sort"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type routingIdentityRepo struct{ role string }

func (r routingIdentityRepo) ResolveUserIdentity(context.Context, int64) (*UserIdentity, error) {
	return &UserIdentity{UserID: 1, Role: r.role}, nil
}

type routingRepoFake struct {
	policies map[int64]*RoutingPolicy
	bindings map[int64]int64
}

func newRoutingRepoFake() *routingRepoFake {
	return &routingRepoFake{map[int64]*RoutingPolicy{}, map[int64]int64{}}
}
func (r *routingRepoFake) Get(_ context.Context, id int64) (*RoutingPolicy, error) {
	return r.policies[id], nil
}
func (r *routingRepoFake) List(_ context.Context, f RoutingPolicyFilter, off, lim int) ([]*RoutingPolicy, int64, error) {
	var out []*RoutingPolicy
	for _, p := range r.policies {
		if (f.Status == "" || p.Status == f.Status) && (f.Query == "" || strings.Contains(strings.ToLower(p.Name), strings.ToLower(f.Query))) {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	total := int64(len(out))
	if lim > 0 {
		a := min(off, len(out))
		b := min(a+lim, len(out))
		out = out[a:b]
	}
	return out, total, nil
}
func (r *routingRepoFake) Create(_ context.Context, p *RoutingPolicy, ids []int64) (*RoutingPolicy, error) {
	r.policies[p.ID] = p
	for _, id := range ids {
		r.bindings[id] = p.ID
	}
	return p, nil
}
func (r *routingRepoFake) Update(_ context.Context, p *RoutingPolicy, ids []int64) (*RoutingPolicy, error) {
	r.policies[p.ID] = p
	for k, v := range r.bindings {
		if v == p.ID {
			delete(r.bindings, k)
		}
	}
	for _, id := range ids {
		r.bindings[id] = p.ID
	}
	return p, nil
}
func (r *routingRepoFake) SetStatus(_ context.Context, id int64, status string, _ int) (*RoutingPolicy, error) {
	r.policies[id].Status = status
	return r.policies[id], nil
}
func (r *routingRepoFake) Delete(_ context.Context, id int64, _ int) error {
	delete(r.policies, id)
	return nil
}
func (r *routingRepoFake) Bind(_ context.Context, pid, kid int64, _ int) error {
	r.bindings[kid] = pid
	return nil
}
func (r *routingRepoFake) Unbind(_ context.Context, pid, kid int64) error {
	if pid == 0 || r.bindings[kid] == pid {
		delete(r.bindings, kid)
	}
	return nil
}
func (r *routingRepoFake) GetPolicyForAPIKey(_ context.Context, kid int64) (*RoutingPolicy, error) {
	return r.policies[r.bindings[kid]], nil
}
func (r *routingRepoFake) ListAPIKeysForPolicy(_ context.Context, pid int64) ([]int64, error) {
	var ids []int64
	for k, v := range r.bindings {
		if v == pid {
			ids = append(ids, k)
		}
	}
	return ids, nil
}

type routingKeyFake map[int64]*APIKey

func (f routingKeyFake) LookupByID(_ context.Context, id int64) (*APIKey, error) { return f[id], nil }

type routingCacheFake struct {
	changed   []int64
	refreshes int
	err       error
}

func (f *routingCacheFake) OnAPIKeyChange(_ context.Context, id int64) {
	f.changed = append(f.changed, id)
}
func (*routingCacheFake) OnPlatformChange(context.Context)        {}
func (f *routingCacheFake) RefreshPlatform(context.Context) error { f.refreshes++; return f.err }
func (*routingCacheFake) HydrateBySecretHash(context.Context, string) (int64, bool, error) {
	return 0, false, nil
}
func (*routingCacheFake) DeleteByHashes(context.Context, int64, []string) {}
func (f *routingCacheFake) HydrateAll(context.Context) (int, error)       { f.refreshes++; return 0, f.err }

type routingCatalogFake struct{}

func (routingCatalogFake) List(context.Context, ModelFilter) ([]*CatalogModel, error) {
	return nil, nil
}
func (routingCatalogFake) Top(context.Context, string, int) ([]*CatalogModel, error) { return nil, nil }
func (routingCatalogFake) Get(_ context.Context, slug string) (*CatalogModel, error) {
	return &CatalogModel{Slug: slug, APIProtocols: []string{APIProtocolOpenAIChatCompletions}}, nil
}
func routingUC(role string) (*RoutingUsecase, *routingRepoFake, *routingCacheFake) {
	r := newRoutingRepoFake()
	c := &routingCacheFake{}
	return NewRoutingUsecase(r, NewIdentityUsecase(routingIdentityRepo{role}), c, routingKeyFake{7: {ID: 7, UserID: 2}}, routingCatalogFake{}, log.NewStdLogger(io.Discard)), r, c
}

func TestRoutingRequiresAdministrator(t *testing.T) {
	uc, _, _ := routingUC(RoleMember)
	_, _, err := uc.List(context.Background(), 1, RoutingPolicyFilter{}, 0, 0)
	if apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("error=%v", err)
	}
}
func TestRoutingCreateValidatesKeyAndRefreshesInstance(t *testing.T) {
	uc, repo, cache := routingUC(RoleAdmin)
	p, err := uc.Create(context.Background(), 1, PolicyInput{Name: "Primary", APIKeyIDs: []int64{7}, AllowedModels: []string{"gpt-5"}})
	if err != nil {
		t.Fatal(err)
	}
	if repo.bindings[7] != p.ID || cache.refreshes != 1 {
		t.Fatalf("binding=%v refreshes=%d", repo.bindings, cache.refreshes)
	}
}
func TestRoutingBindingRejectsUnknownKey(t *testing.T) {
	uc, repo, _ := routingUC(RoleAdmin)
	repo.policies[9] = &RoutingPolicy{ID: 9, APIKeyScope: RoutingAPIKeyScopeSelected}
	err := uc.Bind(context.Background(), 1, 9, 404)
	if apierr.From(err).Code != apierr.ResourceNotFound {
		t.Fatalf("error=%v", err)
	}
}

func TestRoutingUpdateRejectsStaleVersionAndAcceptsLegacyClients(t *testing.T) {
	uc, repo, _ := routingUC(RoleAdmin)
	created, err := uc.Create(context.Background(), 1, PolicyInput{Name: "Primary", APIKeyIDs: []int64{7}, AllowedModels: []string{"gpt-5"}})
	if err != nil {
		t.Fatal(err)
	}
	first, err := uc.Update(context.Background(), 1, PolicyInput{PolicyID: created.ID, Name: "First rename", AllowedModels: []string{"gpt-5"}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = uc.Update(context.Background(), 1, PolicyInput{PolicyID: created.ID, ExpectedVersion: &created.Version, Name: "stale edit", AllowedModels: []string{"gpt-5"}})
	if err == nil || apierr.From(err).Code != apierr.Conflict || repo.policies[created.ID].Name != "First rename" {
		t.Fatalf("stale edit = %v, policy = %+v", err, repo.policies[created.ID])
	}
	second, err := uc.Update(context.Background(), 1, PolicyInput{PolicyID: created.ID, Name: "Second rename", Priority: 9, AllowedModels: []string{"gpt-5"}})
	if err != nil {
		t.Fatal(err)
	}
	final := repo.policies[created.ID]
	if final.Name != "Second rename" || final.Priority != 9 {
		t.Fatalf("final=%+v", final)
	}
	if first.Version != 2 || second.Version != 3 || final.Version != 3 {
		t.Fatalf("versions: first=%d second=%d final=%d", first.Version, second.Version, final.Version)
	}
}
