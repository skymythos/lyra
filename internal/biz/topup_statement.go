package biz

import (
	"context"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

const maxTopupStatementRecords = 500

// TopupStatementItem is one posted Stripe balance top-up in a workspace-scoped
// consolidated statement. The statement is an account document, not a Stripe
// Invoice or a tax invoice.
type TopupStatementItem struct {
	BillingRecordID int64
	PaymentID       int64
	WorkspaceID     int64
	PostedAt        time.Time
	AmountUsdCents  int64
	StripeSessionID string
	InvoiceID       string
	BillingEmail    string
	TaxID           string
	PONumber        string
}

type TopupStatementRequest struct {
	WorkspaceID      int64
	BillingRecordIDs []int64
	From             *time.Time
	To               *time.Time
	Timezone         string
	Format           string
}

type TopupStatementRepo interface {
	ExportTopups(ctx context.Context, workspaceID int64, billingRecordIDs []int64, from, to *time.Time) ([]TopupStatementItem, error)
}

type TopupStatementRenderer interface {
	Render(workspaceID int64, timezone, format string, items []TopupStatementItem) (content []byte, fileName string, err error)
}

type TopupStatementUsecase struct {
	repo     TopupStatementRepo
	renderer TopupStatementRenderer
	ws       *WorkspaceUsecase
	log      *log.Helper
}

func NewTopupStatementUsecase(repo TopupStatementRepo, renderer TopupStatementRenderer, ws *WorkspaceUsecase, logger log.Logger) *TopupStatementUsecase {
	return &TopupStatementUsecase{repo: repo, renderer: renderer, ws: ws, log: log.NewHelper(logger)}
}

func (uc *TopupStatementUsecase) Export(ctx context.Context, userID int64, req TopupStatementRequest) ([]byte, string, error) {
	if req.WorkspaceID <= 0 {
		return nil, "", apierr.New(apierr.ValidationFailed, "workspace_id is required")
	}
	workspace, err := uc.ws.RequireBillingExportWorkspace(ctx, userID, req.WorkspaceID)
	if err != nil {
		return nil, "", err
	}
	req.Timezone = workspace.Timezone
	req.Format = strings.ToLower(strings.TrimSpace(req.Format))
	if req.Format == "xls" {
		req.Format = "xlsx"
	}
	if req.Format != "csv" && req.Format != "xlsx" {
		return nil, "", apierr.New(apierr.ValidationFailed, "format must be csv or xlsx")
	}
	selected := len(req.BillingRecordIDs) > 0
	ranged := req.From != nil || req.To != nil
	if selected == ranged {
		return nil, "", apierr.New(apierr.ValidationFailed, "provide either billing_record_ids or from/to")
	}
	if selected {
		if len(req.BillingRecordIDs) > maxTopupStatementRecords {
			return nil, "", apierr.New(apierr.ValidationFailed, fmt.Sprintf("at most %d billing records can be exported", maxTopupStatementRecords))
		}
		seen := make(map[int64]struct{}, len(req.BillingRecordIDs))
		for _, id := range req.BillingRecordIDs {
			if id <= 0 {
				return nil, "", apierr.New(apierr.ValidationFailed, "invalid billing_record_id")
			}
			if _, ok := seen[id]; ok {
				return nil, "", apierr.New(apierr.ValidationFailed, "duplicate billing_record_id")
			}
			seen[id] = struct{}{}
		}
	} else {
		if req.From == nil || req.To == nil || !req.From.Before(*req.To) {
			return nil, "", apierr.New(apierr.ValidationFailed, "from must be before to")
		}
		from, to, err := normalizeWorkspaceBillingRange(*req.From, *req.To, req.Timezone)
		if err != nil {
			return nil, "", err
		}
		req.From, req.To = &from, &to
	}
	items, err := uc.repo.ExportTopups(ctx, req.WorkspaceID, req.BillingRecordIDs, req.From, req.To)
	if err != nil {
		return nil, "", err
	}
	if selected && len(items) != len(req.BillingRecordIDs) {
		// Do not silently omit records that belong to another workspace or are
		// not posted top-ups; treating them as invisible prevents enumeration.
		return nil, "", apierr.New(apierr.ResourceNotFound, "billing record not found")
	}
	if len(items) > maxTopupStatementRecords {
		return nil, "", apierr.New(apierr.ValidationFailed, fmt.Sprintf("at most %d billing records can be exported", maxTopupStatementRecords))
	}
	for _, item := range items {
		if item.WorkspaceID != req.WorkspaceID {
			uc.log.Errorw("msg", "topup statement repository returned cross-workspace row", "workspace_id", req.WorkspaceID, "row_workspace_id", item.WorkspaceID, "billing_record_id", item.BillingRecordID)
			return nil, "", apierr.New(apierr.ResourceNotFound, "billing record not found")
		}
	}
	return uc.renderer.Render(req.WorkspaceID, req.Timezone, req.Format, items)
}

func normalizeWorkspaceBillingRange(from, to time.Time, timezone string) (time.Time, time.Time, error) {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return time.Time{}, time.Time{}, apierr.New(apierr.ValidationFailed, "workspace timezone must be a valid IANA timezone")
	}
	fromYear, fromMonth, fromDay := from.In(loc).Date()
	toYear, toMonth, toDay := to.In(loc).Date()
	startDate := time.Date(fromYear, fromMonth, fromDay, 0, 0, 0, 0, time.UTC)
	endDate := time.Date(toYear, toMonth, toDay, 0, 0, 0, 0, time.UTC)
	if !startDate.Before(endDate) {
		return time.Time{}, time.Time{}, apierr.New(apierr.ValidationFailed, "from must be before to in workspace timezone")
	}
	if endDate.Sub(startDate) > 366*24*time.Hour {
		return time.Time{}, time.Time{}, apierr.New(apierr.ValidationFailed, "statement range cannot exceed 366 days")
	}
	start, err := localDateStart(fromYear, fromMonth, fromDay, loc)
	if err != nil {
		return time.Time{}, time.Time{}, apierr.New(apierr.ValidationFailed, "from begins on a skipped civil date")
	}
	end, err := localDateStart(toYear, toMonth, toDay, loc)
	if err != nil {
		return time.Time{}, time.Time{}, apierr.New(apierr.ValidationFailed, "to begins on a skipped civil date")
	}
	return start.UTC(), end.UTC(), nil
}
