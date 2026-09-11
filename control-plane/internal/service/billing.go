package service

import (
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/pagination"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type BillingService struct{ uc *biz.BillingUsecase }

func NewBillingService(uc *biz.BillingUsecase) *BillingService { return &BillingService{uc: uc} }

type billingRecordView struct {
	PeriodStart  string `json:"period_start"`
	PeriodEnd    string `json:"period_end"`
	Timezone     string `json:"timezone"`
	Requests     int64  `json:"requests"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	AmountUSD    string `json:"amount_usd"`
	Currency     string `json:"currency"`
}

func (s *BillingService) Records(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	page := pagination.Normalize(atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), 20))
	records, total, err := s.uc.ListRecords(ctx, userID, q.Get("period"), q.Get("from"), q.Get("to"), page.Offset(), page.Limit())
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]billingRecordView, 0, len(records))
	for _, record := range records {
		views = append(views, billingRecordView{
			PeriodStart: record.PeriodStart, PeriodEnd: record.PeriodEnd, Timezone: record.Timezone,
			Requests: record.Requests, InputTokens: record.InputTokens, OutputTokens: record.OutputTokens,
			AmountUSD: record.AmountUSD, Currency: "USD",
		})
	}
	return success(ctx, pagination.NewPage(views, total, page))
}
