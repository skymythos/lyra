package data

import (
	"context"
	"encoding/json"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

// exportPayloadRepo implements biz.ExportPayloadRepo by joining the domain
// repos we already have. Analytics reads go through the analytics pool.
type exportPayloadRepo struct {
	data *Data
	log  *log.Helper
}

// NewExportPayloadRepo builds the payload collector for privacy exports.
func NewExportPayloadRepo(data *Data, logger log.Logger) biz.ExportPayloadRepo {
	return &exportPayloadRepo{data: data, log: log.NewHelper(logger)}
}

func (r *exportPayloadRepo) AccountProfile(ctx context.Context, userID int64) (any, error) {
	var user User
	if err := r.data.primaryDB().WithContext(ctx).Where("id = ?", userID).First(&user).Error; err != nil {
		return nil, err
	}
	var oauth []OAuthAccount
	_ = r.data.primaryDB().WithContext(ctx).Where("user_id = ?", userID).Find(&oauth).Error
	return map[string]any{
		"exported_at": time.Now().UTC().Format(time.RFC3339),
		"user": map[string]any{
			"id":                  user.ID,
			"email":               user.Email,
			"name":                user.Name,
			"status":              user.Status,
			"locale":              user.Locale,
			"timezone":            user.Timezone,
			"last_login_at":       user.LastLoginAt,
			"password_changed_at": user.PasswordChangedAt,
			"account_contact":     user.AccountContact,
			"billing_contact":     user.BillingContact,
		},
		"oauth_bindings": oauth,
	}, nil
}

func (r *exportPayloadRepo) CallLogs(ctx context.Context, workspaceID int64, memberID *int64, limit int) (any, error) {
	var rows []UsageRecord
	db := r.data.analyticsDB().WithContext(ctx)
	table, err := r.data.analyticsUsageTable(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	query := db.Table(table).Where("workspace_id = ?", workspaceID)
	if memberID != nil {
		query = query.Where("member_id = ?", *memberID)
	}
	if err := query.Order("ts DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, u := range rows {
		out = append(out, callLogExportRecord(&u))
	}
	return map[string]any{
		"exported_at": time.Now().UTC().Format(time.RFC3339),
		"records":     out,
		"count":       len(out),
	}, nil
}

func callLogExportRecord(u *UsageRecord) map[string]any {
	var routeTrace any
	if len(u.RouteTrace) > 0 {
		routeTrace = json.RawMessage(append([]byte(nil), u.RouteTrace...))
	}
	var toolFacts any
	if len(u.ToolFacts) > 0 {
		toolFacts = json.RawMessage(append([]byte(nil), u.ToolFacts...))
	}
	return map[string]any{
		"request_id":              u.RequestID,
		"client_ip":               u.ClientIP,
		"is_stream":               u.IsStream,
		"request_path":            u.RequestPath,
		"route_trace":             routeTrace,
		"tool_facts":              toolFacts,
		"model":                   u.Model,
		"family":                  u.Family,
		"vendor":                  u.Vendor,
		"billing_type":            u.BillingType,
		"first_token_ms":          u.FirstTokenMs,
		"duration_ms":             u.DurationMs,
		"input_tokens":            u.InputTokens,
		"output_tokens":           u.OutputTokens,
		"original_cost_usd_cents": u.OriginalCostUsdCents,
		"cost_usd_cents":          u.CostUsdCents,
		"original_cost_usd":       u.OriginalCostUSD,
		"cost_usd":                u.CostUSD,
		"is_fallback":             u.IsFallback,
		"ok":                      u.OK,
		"error_code":              u.ErrorCode,
		"ts":                      u.Ts.UTC().Format(time.RFC3339),
	}
}

func (r *exportPayloadRepo) BillingRecords(ctx context.Context, workspaceID int64) (any, error) {
	var rows []BillingRecord
	if err := r.data.analyticsDB().WithContext(ctx).
		Where("workspace_id = ?", workspaceID).Order("time DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, b := range rows {
		out = append(out, map[string]any{
			"id":               b.ID,
			"time":             b.Time.UTC().Format(time.RFC3339),
			"type":             b.Type,
			"amount_usd_cents": b.AmountUsdCents,
			"status":           b.Status,
			"source":           b.Source,
			"source_ref":       b.SourceRef,
		})
	}
	return map[string]any{
		"exported_at": time.Now().UTC().Format(time.RFC3339),
		"records":     out,
		"count":       len(out),
	}, nil
}

// ProvidePrivacyUsecase wires the privacy usecase with its dir + HMAC secret
// derived from the platform config. The file dir defaults to
// ./var/privacy-exports; the HMAC key falls back to the JWT secret so a
// single "secret" env var covers both.
func ProvidePrivacyUsecase(
	repo biz.PrivacyRepo,
	payload biz.ExportPayloadRepo,
	ws *biz.WorkspaceUsecase,
	authConf *conf.Auth,
	logger log.Logger,
) *biz.PrivacyUsecase {
	secret := ""
	if authConf != nil {
		secret = authConf.JWTSecret
	}
	return biz.NewPrivacyUsecase(repo, payload, ws, "./var/privacy-exports", secret, logger)
}
