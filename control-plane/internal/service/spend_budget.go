package service

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/gin-gonic/gin"
)

type SpendBudgetService struct{ uc *biz.SpendBudgetUsecase }

type spendBudgetUpdateRequest struct {
	WorkspaceID, MemberID string
	Day, D7, D30          json.RawMessage
}

func NewSpendBudgetService(uc *biz.SpendBudgetUsecase) *SpendBudgetService {
	return &SpendBudgetService{uc: uc}
}

func spendBudgetID(raw, prefix string) (int64, error) {
	if id, err := idcodec.Decode(prefix, raw); err == nil {
		return id, nil
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, apierr.New(apierr.ValidationFailed, "invalid id")
	}
	return id, nil
}

func spendLimitInput(raw json.RawMessage, field string) (*int64, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	var amount money.Decimal
	if raw[0] == '"' {
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, apierr.New(apierr.ValidationFailed, field+" must be a decimal USD string or null")
		}
		parsed, err := money.ParseDecimal(value)
		if err != nil {
			return nil, apierr.New(apierr.ValidationFailed, field+" must be a decimal USD string or null")
		}
		amount = parsed
	} else if err := json.Unmarshal(raw, &amount); err != nil {
		return nil, apierr.New(apierr.ValidationFailed, field+" must be a decimal USD string or null")
	}
	cents, err := exactUSDCents(&amount, field, false)
	if err != nil {
		return nil, apierr.New(apierr.ValidationFailed, err.Error())
	}
	return &cents, nil
}

func decodeSpendBudgetUpdate(raw map[string]json.RawMessage) (spendBudgetUpdateRequest, error) {
	for _, field := range []string{"workspace_id", "member_id", "day_limit_usd", "d7_limit_usd", "d30_limit_usd"} {
		if _, ok := raw[field]; !ok {
			return spendBudgetUpdateRequest{}, apierr.New(apierr.ValidationFailed, field+" is required")
		}
	}
	var request spendBudgetUpdateRequest
	if err := json.Unmarshal(raw["workspace_id"], &request.WorkspaceID); err != nil || request.WorkspaceID == "" {
		return spendBudgetUpdateRequest{}, apierr.New(apierr.ValidationFailed, "workspace_id is required")
	}
	if err := json.Unmarshal(raw["member_id"], &request.MemberID); err != nil || request.MemberID == "" {
		return spendBudgetUpdateRequest{}, apierr.New(apierr.ValidationFailed, "member_id is required")
	}
	request.Day, request.D7, request.D30 = raw["day_limit_usd"], raw["d7_limit_usd"], raw["d30_limit_usd"]
	return request, nil
}

func spendLimitUSD(cents *int64) any {
	if cents == nil {
		return nil
	}
	return moneyDecimalFromCents(*cents)
}

func moneyDecimalFromCents(cents int64) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	return sign + strconv.FormatInt(cents/100, 10) + "." + strconv.FormatInt(cents%100+100, 10)[1:]
}

func spendPeriodsView(periods []biz.SpendBudgetPeriod) []gin.H {
	out := make([]gin.H, 0, len(periods))
	for _, period := range periods {
		out = append(out, gin.H{"period_days": period.PeriodDays, "limit_usd": spendLimitUSD(period.LimitUsdCents), "spent_usd": period.SpentUSD, "reserved_usd": period.ReservedUSD, "remaining_usd": period.RemainingUSD, "period_started_at": period.PeriodStartedAt.UTC().Format(time.RFC3339), "resets_at": period.ResetAt.UTC().Format(time.RFC3339)})
	}
	return out
}

func spendBudgetFail(c *gin.Context, err error) {
	e := apierr.From(err)
	c.JSON(e.HTTPStatus, gin.H{"code": e.Code, "message": e.Message, "details": e.Details})
}

func (s *SpendBudgetService) GetMember(c *gin.Context) {
	userID, err := supplyUserID(c)
	if err != nil {
		spendBudgetFail(c, err)
		return
	}
	workspaceID, err := spendBudgetID(c.Query("workspace_id"), idcodec.PrefixWorkspace)
	if err != nil {
		spendBudgetFail(c, err)
		return
	}
	memberID, err := spendBudgetID(c.Query("member_id"), idcodec.PrefixMember)
	if err != nil {
		spendBudgetFail(c, err)
		return
	}
	budget, err := s.uc.GetMember(c.Request.Context(), userID, workspaceID, memberID)
	if err != nil {
		spendBudgetFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 0, "message": "success", "data": gin.H{"limits_anchor": budget.LimitsAnchor.UTC().Format(time.RFC3339), "periods": spendPeriodsView(budget.Periods)}})
}

func (s *SpendBudgetService) UpdateMember(c *gin.Context) {
	userID, err := supplyUserID(c)
	var request spendBudgetUpdateRequest
	if err == nil {
		var raw map[string]json.RawMessage
		if bindErr := c.ShouldBindJSON(&raw); bindErr != nil {
			err = apierr.New(apierr.ValidationFailed, "invalid request body")
		} else {
			request, err = decodeSpendBudgetUpdate(raw)
		}
	}
	workspaceID, werr := spendBudgetID(request.WorkspaceID, idcodec.PrefixWorkspace)
	memberID, merr := spendBudgetID(request.MemberID, idcodec.PrefixMember)
	day, derr := spendLimitInput(request.Day, "day_limit_usd")
	d7, d7err := spendLimitInput(request.D7, "d7_limit_usd")
	d30, d30err := spendLimitInput(request.D30, "d30_limit_usd")
	for _, candidate := range []error{werr, merr, derr, d7err, d30err} {
		if err == nil && candidate != nil {
			err = candidate
		}
	}
	if err != nil {
		spendBudgetFail(c, err)
		return
	}
	budget, err := s.uc.UpdateMember(c.Request.Context(), userID, workspaceID, memberID, biz.SpendBudgetLimits{DayLimitUsdCents: day, D7LimitUsdCents: d7, D30LimitUsdCents: d30})
	if err != nil {
		spendBudgetFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 0, "message": "success", "data": gin.H{"limits_anchor": budget.LimitsAnchor.UTC().Format(time.RFC3339), "periods": spendPeriodsView(budget.Periods)}})
}

func (s *SpendBudgetService) GetAPIKey(c *gin.Context) {
	userID, err := supplyUserID(c)
	if err != nil {
		spendBudgetFail(c, err)
		return
	}
	workspaceID, err := spendBudgetID(c.Query("workspace_id"), idcodec.PrefixWorkspace)
	if err != nil {
		spendBudgetFail(c, err)
		return
	}
	apiKeyID, err := spendBudgetID(c.Query("apikey_id"), idcodec.PrefixAPIKey)
	if err != nil {
		spendBudgetFail(c, err)
		return
	}
	budget, err := s.uc.GetAPIKey(c.Request.Context(), userID, workspaceID, apiKeyID)
	if err != nil {
		spendBudgetFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 0, "message": "success", "data": gin.H{"limits_anchor": budget.LimitsAnchor.UTC().Format(time.RFC3339), "periods": spendPeriodsView(budget.Periods)}})
}
