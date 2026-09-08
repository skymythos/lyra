package data

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type notifierRepo struct {
	data *Data
	log  *log.Helper
}

// NewNotifierRepo builds the notifier-source repository used by the
// balance_alert_notifier and subscription_expiry_notifier workers.
func NewNotifierRepo(data *Data, logger log.Logger) biz.NotifierRepo {
	return &notifierRepo{data: data, log: log.NewHelper(logger)}
}

// LowBalanceCandidates joins wallets with workspaces and active recipients:
// enterprise admins or the personal workspace owner. Only wallets with a
// positive balance_alert threshold participate — 0 is the opt-out default.
func (r *notifierRepo) LowBalanceCandidates(ctx context.Context) ([]biz.LowBalanceCandidate, error) {
	type row struct {
		WorkspaceID          int64
		WorkspaceLabel       string
		RecipientUserID      int64
		RecipientEmail       string
		BalanceUsdCents      int64
		BalanceAlertUsdCents int64
	}
	var rows []row
	const sql = `
SELECT
	w.workspace_id             AS workspace_id,
	ws.label                   AS workspace_label,
	wm.user_id                 AS recipient_user_id,
	u.email                    AS recipient_email,
	w.balance_usd_cents        AS balance_usd_cents,
	w.balance_alert_usd_cents  AS balance_alert_usd_cents
FROM wallets w
JOIN workspaces ws ON ws.id = w.workspace_id
JOIN workspace_members wm ON wm.workspace_id = w.workspace_id
	AND wm.status = 'active' AND wm.removed_at IS NULL AND wm.user_id IS NOT NULL
JOIN users u ON u.id = wm.user_id AND u.status = 'active'
WHERE w.balance_alert_usd_cents > 0
	AND w.balance_usd_cents < w.balance_alert_usd_cents
	AND (
		(ws.type = 'enterprise' AND wm.role = 'admin')
		OR (ws.type = 'personal' AND wm.user_id = ws.owner_user_id AND wm.role = 'owner')
	)
`
	if err := r.data.primaryDB().WithContext(ctx).Raw(sql).Scan(&rows).Error; err != nil {
		return nil, err
	}
	// Fold recipient rows per workspace.
	byWS := make(map[int64]*biz.LowBalanceCandidate)
	order := make([]int64, 0, len(rows))
	for _, x := range rows {
		c, ok := byWS[x.WorkspaceID]
		if !ok {
			c = &biz.LowBalanceCandidate{
				WorkspaceID:          x.WorkspaceID,
				WorkspaceLabel:       x.WorkspaceLabel,
				BalanceUsdCents:      x.BalanceUsdCents,
				BalanceAlertUsdCents: x.BalanceAlertUsdCents,
			}
			byWS[x.WorkspaceID] = c
			order = append(order, x.WorkspaceID)
		}
		c.Recipients = append(c.Recipients, biz.BalanceAlertRecipient{UserID: x.RecipientUserID, Email: x.RecipientEmail})
	}
	out := make([]biz.LowBalanceCandidate, 0, len(order))
	for _, wsID := range order {
		out = append(out, *byWS[wsID])
	}
	return out, nil
}

// ExpiringSubscriptions returns active subs where current_period_end is within
// the lookahead window and cancel_at_period_end=true. Auto-renewing subs are
// intentionally excluded — they don't need a warning.
func (r *notifierRepo) ExpiringSubscriptions(ctx context.Context, lookahead time.Duration) ([]biz.ExpiringSubscription, error) {
	type row struct {
		WorkspaceID    int64
		WorkspaceLabel string
		OwnerUserID    int64
		Tier           string
		PeriodEnd      time.Time
	}
	var rows []row
	deadline := time.Now().Add(lookahead)
	const sql = `
SELECT
	s.workspace_id             AS workspace_id,
	ws.label                   AS workspace_label,
	wm.user_id                 AS owner_user_id,
	s.tier                     AS tier,
	s.current_period_end       AS period_end
FROM subscriptions s
JOIN workspaces ws ON ws.id = s.workspace_id
JOIN workspace_members wm ON wm.workspace_id = s.workspace_id
	AND wm.user_id = ws.owner_user_id AND wm.status = 'active'
WHERE s.status = 'active'
	AND s.cancel_at_period_end = true
	AND s.current_period_end > now()
	AND s.current_period_end <= ?
`
	if err := r.data.primaryDB().WithContext(ctx).Raw(sql, deadline).Scan(&rows).Error; err != nil {
		return nil, err
	}
	byWS := make(map[int64]*biz.ExpiringSubscription)
	order := make([]int64, 0, len(rows))
	for _, x := range rows {
		c, ok := byWS[x.WorkspaceID]
		if !ok {
			c = &biz.ExpiringSubscription{
				WorkspaceID:    x.WorkspaceID,
				WorkspaceLabel: x.WorkspaceLabel,
				Tier:           x.Tier,
				PeriodEnd:      x.PeriodEnd,
			}
			byWS[x.WorkspaceID] = c
			order = append(order, x.WorkspaceID)
		}
		c.OwnerUserIDs = append(c.OwnerUserIDs, x.OwnerUserID)
	}
	out := make([]biz.ExpiringSubscription, 0, len(order))
	for _, wsID := range order {
		out = append(out, *byWS[wsID])
	}
	return out, nil
}
