package data

import (
	"context"
	"sort"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

// catalogRepo serves the model catalog from the in-memory ModelCatalogSource
// snapshot (synced from the apigo resource center). No Postgres reads: the
// `models` table is retired from the catalog read path.
type catalogRepo struct {
	source *ModelCatalogSource
	log    *log.Helper
}

// NewCatalogRepo builds the model-catalog repository backed by the in-memory source.
func NewCatalogRepo(source *ModelCatalogSource, logger log.Logger) biz.CatalogRepo {
	return &catalogRepo{source: source, log: log.NewHelper(logger)}
}

// List applies the filter in memory over the current snapshot and returns the
// result sorted by publish_timestamp descending (newest first) — the default
// catalog ordering.
func (r *catalogRepo) List(ctx context.Context, f biz.ModelFilter) ([]*biz.CatalogModel, error) {
	snap := r.source.snapshot()
	out := make([]*biz.CatalogModel, 0, len(snap.models))
	for _, m := range snap.models {
		if biz.MatchesModelFilter(m, f) {
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].PublishTimestamp > out[j].PublishTimestamp
	})
	return out, nil
}

// Get returns a single model by slug, or nil when absent.
func (r *catalogRepo) Get(ctx context.Context, slug string) (*biz.CatalogModel, error) {
	snap := r.source.snapshot()
	if m, ok := snap.bySlug[slug]; ok {
		return m, nil
	}
	return nil, nil
}

// Top returns the newest live models. The catalog is in-memory with no
// popularity snapshot, so ranking falls back to publish-time order.
func (r *catalogRepo) Top(ctx context.Context, window string, limit int) ([]*biz.CatalogModel, error) {
	snap := r.source.snapshot()
	out := make([]*biz.CatalogModel, 0, limit)
	for _, m := range snap.models { // snapshot is already newest-first
		if m.Status != "live" {
			continue
		}
		out = append(out, m)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func containsExact(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func matchesFilter(model *biz.CatalogModel, filter biz.ModelFilter) bool {
	return biz.MatchesModelFilter(model, filter)
}
