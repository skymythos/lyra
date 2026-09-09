package data

import (
	"context"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

// workspaceMissingCustomerScanner implements
// biz.WorkspacesMissingCustomerScanner. Used by StripeCustomerBackfillWorker
// to find workspaces that still have no payment_methods row.
type workspaceMissingCustomerScanner struct {
	data *Data
	log  *log.Helper
}

// NewWorkspaceMissingCustomerScanner constructs the scanner. Bound to
// biz.WorkspacesMissingCustomerScanner during application composition.
func NewWorkspaceMissingCustomerScanner(data *Data, logger log.Logger) *workspaceMissingCustomerScanner {
	return &workspaceMissingCustomerScanner{data: data, log: log.NewHelper(logger)}
}

type missingCustomerRow struct {
	ID                        int64
	Type                      string
	Label                     string
	Email                     string
	Name                      string
	StripeCustomerID          *string
	StripeCustomerNameLabel   *string
	StripeCustomerNameVersion *int16
}

// ScanBatch runs the LEFT JOIN query documented in the plan. Ordering by
// workspace id ascending is what makes the cursor monotonic. The legacy
// stripe_customer_name_version column versions the complete Stripe-facing
// profile (name + preferred locale), so a contract bump selects existing rows.
func (s *workspaceMissingCustomerScanner) ScanBatch(ctx context.Context, cursor int64, limit int) ([]biz.MissingCustomerWorkspace, error) {
	if limit <= 0 {
		return nil, nil
	}
	var rows []missingCustomerRow
	err := s.data.primaryDB().WithContext(ctx).
		Raw(`
SELECT w.id AS id,
       w.type AS type,
       w.label AS label,
       u.email AS email,
       u.name AS name,
       pm.stripe_customer_id,
       pm.stripe_customer_name_label,
       pm.stripe_customer_name_version
FROM workspaces w
JOIN users u ON u.id = w.owner_user_id
LEFT JOIN payment_methods pm ON pm.workspace_id = w.id
WHERE w.id > ?
  AND (
    pm.workspace_id IS NULL
    OR pm.stripe_customer_name_label IS DISTINCT FROM w.label
    OR pm.stripe_customer_name_version IS DISTINCT FROM ?
  )
ORDER BY w.id ASC
LIMIT ?`, cursor, biz.StripeCustomerProfileVersion, limit).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]biz.MissingCustomerWorkspace, 0, len(rows))
	for i := range rows {
		item := biz.MissingCustomerWorkspace{
			WorkspaceID:   rows[i].ID,
			WorkspaceKind: rows[i].Type,
			WorkspaceName: rows[i].Label,
			OwnerEmail:    rows[i].Email,
			OwnerName:     rows[i].Name,
		}
		if rows[i].StripeCustomerID != nil {
			item.StripeCustomerID = *rows[i].StripeCustomerID
		}
		if rows[i].StripeCustomerNameLabel != nil {
			item.StripeCustomerNameLabel = *rows[i].StripeCustomerNameLabel
		}
		if rows[i].StripeCustomerNameVersion != nil {
			item.StripeCustomerNameVersion = *rows[i].StripeCustomerNameVersion
		}
		out = append(out, item)
	}
	return out, nil
}
