package data

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/data/apikeycache"
	"github.com/redis/go-redis/v9"
)

// apiKeySpendReader reads the same Workspace-local spend projection enforced
// by Gateway. A missing spend_timezone uses legacy UTC keys only during rollout.
type apiKeySpendReader struct {
	rdb redis.UniversalClient
	now func() time.Time
}

// NewAPIKeySpendReader builds the fixed-period PostgreSQL spend reader.
func NewAPIKeySpendReader(data *Data) biz.APIKeySpendReader {
	return &fixedBudgetSpendReader{db: data.primaryDB(), now: time.Now}
}

func (r *apiKeySpendReader) Spend(ctx context.Context, keyIDs []int64) (map[int64]biz.APIKeySpend, error) {
	out := make(map[int64]biz.APIKeySpend, len(keyIDs))
	if r == nil || r.rdb == nil || len(keyIDs) == 0 {
		return out, nil
	}
	now := time.Now()
	if r.now != nil {
		now = r.now()
	}

	type slot struct {
		days              []*redis.StringCmd
		generation        int64
		projectionKey     string
		projectionVersion int64
	}
	for attempt := 0; attempt < 3; attempt++ {
		cfgPipe := r.rdb.Pipeline()
		cfgCmds := make(map[int64]*redis.MapStringStringCmd, len(keyIDs))
		for _, id := range keyIDs {
			cfgCmds[id] = cfgPipe.HGetAll(ctx, fmt.Sprintf("rl:apikey:%d:cfg", id))
		}
		if _, err := cfgPipe.Exec(ctx); err != nil {
			return nil, fmt.Errorf("read API key spend configs: %w", err)
		}
		projectionPipe := r.rdb.Pipeline()
		projectionCmds := make(map[int64]*redis.MapStringStringCmd, len(keyIDs))
		for _, id := range keyIDs {
			cfg := cfgCmds[id].Val()
			workspaceID, err := strconv.ParseInt(cfg["workspace_id"], 10, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid API key %d workspace_id: %w", id, err)
			}
			projectionCmds[id] = projectionPipe.HGetAll(ctx, apikeycache.KeyWorkspaceSpendProjection(workspaceID))
		}
		if _, err := projectionPipe.Exec(ctx); err != nil {
			return nil, fmt.Errorf("read workspace spend projections: %w", err)
		}

		// Fetch all local-day buckets, then verify cfg generation in a separate
		// round-trip. Cross-slot Redis Cluster pipelines do not provide ordering
		// between cfg and spend keys.
		pipe := r.rdb.Pipeline()
		slots := make(map[int64]slot, len(keyIDs))
		for _, id := range keyIDs {
			cfg, err := cfgCmds[id].Result()
			if err != nil {
				return nil, fmt.Errorf("read API key %d spend config: %w", id, err)
			}
			timezone := cfg[apikeycache.SpendTimezoneField]
			projection := projectionCmds[id].Val()
			projectionVersion := int64(0)
			projectionKey := ""
			if len(projection) > 0 {
				timezone = projection[apikeycache.WorkspaceSpendTimezoneField]
				projectionVersion, err = strconv.ParseInt(projection[apikeycache.SpendProjectionVersionField], 10, 64)
				if err != nil || projectionVersion <= 0 {
					return nil, fmt.Errorf("invalid API key %d workspace spend projection version", id)
				}
				workspaceID, _ := strconv.ParseInt(cfg["workspace_id"], 10, 64)
				projectionKey = apikeycache.KeyWorkspaceSpendProjection(workspaceID)
			}
			generation, err := strconv.ParseInt(cfg[apikeycache.CfgFieldGen], 10, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid API key %d cfg generation: %w", id, err)
			}
			s := slot{days: make([]*redis.StringCmd, 30), generation: generation, projectionKey: projectionKey, projectionVersion: projectionVersion}
			var dateCursor time.Time
			if timezone != "" {
				currentDate, err := apikeycache.SpendDate(now, timezone)
				if err != nil {
					return nil, err
				}
				dateCursor, _ = time.Parse("2006-01-02", currentDate)
			}
			for i := 0; i < 30; i++ {
				key := apikeycache.KeySpendDay(id, now.AddDate(0, 0, -i))
				if timezone != "" {
					key, err = apikeycache.KeySpendDateInTimezone(id, dateCursor.AddDate(0, 0, -i).Format("2006-01-02"), timezone)
					if err != nil {
						return nil, err
					}
				}
				s.days[i] = pipe.HGet(ctx, key, apikeycache.SpendFieldCents)
			}
			slots[id] = s
		}
		if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
			return nil, fmt.Errorf("read API key spend buckets: %w", err)
		}
		stable := true
		for id, s := range slots {
			generation, err := r.rdb.HGet(ctx, fmt.Sprintf("rl:apikey:%d:cfg", id), apikeycache.CfgFieldGen).Int64()
			if err != nil {
				return nil, fmt.Errorf("recheck API key %d cfg generation: %w", id, err)
			}
			if generation != s.generation {
				stable = false
				break
			}
			if s.projectionKey != "" {
				version, err := r.rdb.HGet(ctx, s.projectionKey, apikeycache.SpendProjectionVersionField).Int64()
				if err != nil {
					return nil, fmt.Errorf("recheck API key %d workspace spend projection: %w", id, err)
				}
				if version != s.projectionVersion {
					stable = false
					break
				}
			}
		}
		if !stable {
			continue
		}

		for id, s := range slots {
			var day, d7, d30 int64
			for i, cmd := range s.days {
				v, err := parseCentsCmd(cmd)
				if err != nil {
					return nil, fmt.Errorf("read API key %d spend bucket: %w", id, err)
				}
				if v == 0 {
					continue
				}
				if i == 0 {
					day = v
				}
				if i < 7 {
					d7 += v
				}
				d30 += v
			}
			out[id] = biz.APIKeySpend{
				DayUsdCents: day,
				D7UsdCents:  d7,
				D30UsdCents: d30,
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("API key spend config changed while reading buckets")
}

func parseCentsCmd(cmd *redis.StringCmd) (int64, error) {
	if cmd == nil {
		return 0, fmt.Errorf("missing Redis command")
	}
	v, err := cmd.Result()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid spent_cents %q: %w", v, err)
	}
	return n, nil
}
