package data

import (
	"context"
	"fmt"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

type billingRepo struct {
	data *Data
	log  *log.Helper
}

func NewBillingRepo(data *Data, logger log.Logger) biz.BillingRepo {
	return &billingRepo{data: data, log: log.NewHelper(logger)}
}

func (r *billingRepo) ListRecords(ctx context.Context, query biz.BillingRecordsQuery) ([]*biz.BillingRecord, int64, error) {
	bucket := "date_trunc('day', timezone(settings.timezone, usage.ts))::date"
	bucketEnd := "(bucket_start + 1)"
	if query.Period == biz.BillingPeriodMonth {
		bucket = "date_trunc('month', timezone(settings.timezone, usage.ts))::date"
		bucketEnd = "(bucket_start + INTERVAL '1 month')::date"
	}
	userPredicate := ""
	args := []any{query.From, query.To}
	if query.UserID != nil {
		userPredicate = " AND usage.user_id = ?"
		args = append(args, *query.UserID)
	}

	base := fmt.Sprintf(`
WITH settings AS (
    SELECT timezone
      FROM platform_settings
     WHERE id = 1
), grouped AS (
    SELECT %s AS bucket_start,
           settings.timezone,
           COUNT(*)::bigint AS requests,
           COALESCE(SUM(usage.input_tokens), 0)::bigint AS input_tokens,
           COALESCE(SUM(usage.output_tokens), 0)::bigint AS output_tokens,
           COALESCE(SUM(usage.cost_usd), 0)::numeric(38,18) AS amount_usd
      FROM usage_records AS usage
      CROSS JOIN settings
	 WHERE usage.ts >= ((?::date)::timestamp AT TIME ZONE settings.timezone)
	   AND usage.ts < (((?::date + 1)::date)::timestamp AT TIME ZONE settings.timezone)%s
     GROUP BY bucket_start, settings.timezone
)
SELECT GREATEST(bucket_start, ?::date)::text AS period_start,
       LEAST((%s - 1), ?::date)::text AS period_end,
       timezone, requests, input_tokens, output_tokens,
       amount_usd::text AS amount_usd
  FROM grouped`, bucket, userPredicate, bucketEnd)

	countArgs := append(append([]any{}, args...), query.From, query.To)
	var total int64
	if err := r.data.analyticsDB().WithContext(ctx).
		Raw("SELECT COUNT(*) FROM ("+base+") AS billing_periods", countArgs...).
		Scan(&total).Error; err != nil {
		return nil, 0, err
	}

	type row struct {
		PeriodStart  string
		PeriodEnd    string
		Timezone     string
		Requests     int64
		InputTokens  int64
		OutputTokens int64
		AmountUSD    string
	}
	var rows []row
	listArgs := append(countArgs, query.Limit, query.Offset)
	if err := r.data.analyticsDB().WithContext(ctx).
		Raw(base+" ORDER BY period_start DESC LIMIT ? OFFSET ?", listArgs...).
		Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]*biz.BillingRecord, 0, len(rows))
	for i := range rows {
		amount, err := money.ParseDecimal(strings.TrimSpace(rows[i].AmountUSD))
		if err != nil {
			return nil, 0, fmt.Errorf("invalid aggregated usage amount: %w", err)
		}
		out = append(out, &biz.BillingRecord{
			PeriodStart: rows[i].PeriodStart, PeriodEnd: rows[i].PeriodEnd, Timezone: rows[i].Timezone,
			Requests: rows[i].Requests, InputTokens: rows[i].InputTokens, OutputTokens: rows[i].OutputTokens,
			AmountUSD: amount.String(),
		})
	}
	return out, total, nil
}
