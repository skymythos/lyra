package biz

import (
	"context"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

const billingDateLayout = "2006-01-02"

type BillingPeriod string

const (
	BillingPeriodDay   BillingPeriod = "day"
	BillingPeriodMonth BillingPeriod = "month"
)

type BillingRecord struct {
	PeriodStart  string
	PeriodEnd    string
	Timezone     string
	Requests     int64
	InputTokens  int64
	OutputTokens int64
	AmountUSD    string
}

type BillingRecordsQuery struct {
	Period BillingPeriod
	From   string
	To     string
	UserID *int64
	Offset int
	Limit  int
}

type BillingRepo interface {
	ListRecords(context.Context, BillingRecordsQuery) ([]*BillingRecord, int64, error)
}

type BillingUsecase struct {
	repo     BillingRepo
	identity *IdentityUsecase
}

func NewBillingUsecase(repo BillingRepo, identity *IdentityUsecase) *BillingUsecase {
	return &BillingUsecase{repo: repo, identity: identity}
}

func (uc *BillingUsecase) ListRecords(ctx context.Context, actorUserID int64, period, from, to string, offset, limit int) ([]*BillingRecord, int64, error) {
	parsedPeriod := BillingPeriod(strings.TrimSpace(period))
	if parsedPeriod != BillingPeriodDay && parsedPeriod != BillingPeriodMonth {
		return nil, 0, apierr.New(apierr.ValidationFailed, "period must be day or month")
	}
	fromDate, err := time.Parse(billingDateLayout, strings.TrimSpace(from))
	if err != nil {
		return nil, 0, apierr.New(apierr.ValidationFailed, "from must use YYYY-MM-DD")
	}
	toDate, err := time.Parse(billingDateLayout, strings.TrimSpace(to))
	if err != nil {
		return nil, 0, apierr.New(apierr.ValidationFailed, "to must use YYYY-MM-DD")
	}
	if fromDate.After(toDate) {
		return nil, 0, apierr.New(apierr.ValidationFailed, "from must not be after to")
	}
	scope, err := uc.identity.ResolveUserScope(ctx, actorUserID)
	if err != nil {
		return nil, 0, err
	}
	query := BillingRecordsQuery{
		Period: parsedPeriod, From: fromDate.Format(billingDateLayout), To: toDate.Format(billingDateLayout),
		Offset: offset, Limit: limit,
	}
	if !scope.AllUsers {
		query.UserID = &scope.ActorUserID
	}
	return uc.repo.ListRecords(ctx, query)
}
