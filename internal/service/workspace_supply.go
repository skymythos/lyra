package service

import (
	"net/http"
	"strconv"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/gin-gonic/gin"
)

type WorkspaceSupplyService struct{ uc *biz.WorkspaceSupplyUsecase }

func NewWorkspaceSupplyService(uc *biz.WorkspaceSupplyUsecase) *WorkspaceSupplyService {
	return &WorkspaceSupplyService{uc: uc}
}

func RegisterWorkspaceSupplyRoutes(public, inner *gin.RouterGroup, svc *WorkspaceSupplyService) {
	public.GET("/workspace/providers", svc.listProviders)
	public.POST("/workspace/providers/upsert", svc.upsertProvider)
	public.POST("/workspace/providers/credit", svc.creditProvider)
	public.GET("/workspace/providers/ledger", svc.listLedger)
	public.GET("/workspace/models", svc.listModels)
	public.POST("/workspace/models/upsert", svc.upsertModel)
	public.POST("/workspace/model-offers/upsert", svc.upsertOffer)
	inner.POST("/workspace-supply/reserve", svc.reserve)
	inner.POST("/workspace-supply/settle", svc.settle)
}

func supplySuccess(c *gin.Context, data any) {
	c.JSON(http.StatusOK, gin.H{"code": 0, "message": "success", "data": data})
}
func supplyFail(c *gin.Context, err error) {
	e := apierr.From(err)
	c.JSON(e.HTTPStatus, gin.H{"code": e.Code, "message": e.Message, "data": nil, "details": e.Details})
}
func supplyInnerFail(c *gin.Context, err error) {
	e := apierr.From(err)
	status := http.StatusInternalServerError
	switch e.Code {
	case apierr.InsufficientBalance:
		status = http.StatusPaymentRequired
	case apierr.PermissionDenied, apierr.WorkspaceForbidden:
		status = http.StatusForbidden
	case apierr.ResourceNotFound, apierr.KeyNotFound, apierr.ModelNotAvailable:
		status = http.StatusNotFound
	case apierr.ValidationFailed:
		status = http.StatusUnprocessableEntity
	case apierr.Conflict:
		status = http.StatusConflict
	case apierr.Unauthenticated, apierr.InvalidToken:
		status = http.StatusUnauthorized
	}
	c.JSON(status, gin.H{"code": e.Code, "message": e.Message, "data": nil, "details": e.Details})
}
func supplyUserID(c *gin.Context) (int64, error) {
	encoded := middleware.UserIDFromContext(c.Request.Context())
	id, err := idcodec.Decode(idcodec.PrefixUser, encoded)
	if err != nil || id <= 0 {
		return 0, apierr.New(apierr.Unauthenticated, "not authenticated")
	}
	return id, nil
}
func supplyID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, apierr.New(apierr.ValidationFailed, "invalid id")
	}
	return id, nil
}
func supplyWorkspaceID(raw string) (int64, error) {
	if id, err := idcodec.Decode(idcodec.PrefixWorkspace, raw); err == nil {
		return id, nil
	}
	return supplyID(raw)
}
func supplyTime(v time.Time) string { return v.UTC().Format(time.RFC3339) }

func providerView(v *biz.WorkspaceSupplyProvider) gin.H {
	return gin.H{"id": strconv.FormatInt(v.ID, 10), "workspace_id": idcodec.Encode(idcodec.PrefixWorkspace, v.WorkspaceID), "name": v.Name, "protocol": v.Protocol, "base_url": v.BaseURL, "api_key_configured": v.APIKeyConfigured, "enabled": v.Enabled, "available_balance": v.AvailableBalance, "created_at": supplyTime(v.CreatedAt), "updated_at": supplyTime(v.UpdatedAt)}
}
func offerView(v biz.WorkspaceSupplyOffer) gin.H {
	return gin.H{"id": strconv.FormatInt(v.ID, 10), "model_id": strconv.FormatInt(v.ModelID, 10), "provider_id": strconv.FormatInt(v.ProviderID, 10), "provider_name": v.ProviderName, "protocol": v.Protocol, "upstream_model": v.UpstreamModel, "input_price": v.InputPrice.String(), "output_price": v.OutputPrice.String(), "cached_input_price": v.CachedInputPrice.String(), "priority": v.Priority, "max_input_tokens": v.MaxInputTokens, "max_output_tokens": v.MaxOutputTokens, "enabled": v.Enabled, "created_at": supplyTime(v.CreatedAt), "updated_at": supplyTime(v.UpdatedAt)}
}
func supplyModelView(v *biz.WorkspaceSupplyModel) gin.H {
	offers := make([]gin.H, 0, len(v.Offers))
	for _, o := range v.Offers {
		offers = append(offers, offerView(o))
	}
	return gin.H{"id": strconv.FormatInt(v.ID, 10), "workspace_id": idcodec.Encode(idcodec.PrefixWorkspace, v.WorkspaceID), "slug": v.Slug, "display_name": v.DisplayName, "offers": offers, "created_at": supplyTime(v.CreatedAt), "updated_at": supplyTime(v.UpdatedAt)}
}

func (s *WorkspaceSupplyService) listProviders(c *gin.Context) {
	u, e := supplyUserID(c)
	if e != nil {
		supplyFail(c, e)
		return
	}
	w, e := supplyWorkspaceID(c.Query("workspace_id"))
	if e != nil {
		supplyFail(c, e)
		return
	}
	items, e := s.uc.ListProviders(c.Request.Context(), u, w)
	if e != nil {
		supplyFail(c, e)
		return
	}
	views := make([]gin.H, 0, len(items))
	for i := range items {
		views = append(views, providerView(&items[i]))
	}
	supplySuccess(c, gin.H{"items": views})
}

type providerRequest struct {
	WorkspaceID string `json:"workspace_id"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Protocol    string `json:"protocol"`
	BaseURL     string `json:"base_url"`
	APIKey      string `json:"api_key"`
	Enabled     bool   `json:"enabled"`
}

func (s *WorkspaceSupplyService) upsertProvider(c *gin.Context) {
	u, e := supplyUserID(c)
	var q providerRequest
	if e == nil {
		e = c.ShouldBindJSON(&q)
	}
	var w, id int64
	if e == nil {
		w, e = supplyWorkspaceID(q.WorkspaceID)
	}
	if e == nil && q.ID != "" {
		id, e = supplyID(q.ID)
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	v, e := s.uc.UpsertProvider(c.Request.Context(), u, biz.WorkspaceSupplyProvider{ID: id, WorkspaceID: w, Name: q.Name, Protocol: q.Protocol, BaseURL: q.BaseURL, APIKey: q.APIKey, Enabled: q.Enabled})
	if e != nil {
		supplyFail(c, e)
		return
	}
	supplySuccess(c, providerView(v))
}

func (s *WorkspaceSupplyService) creditProvider(c *gin.Context) {
	u, e := supplyUserID(c)
	var q struct {
		WorkspaceID    string `json:"workspace_id"`
		ProviderID     string `json:"provider_id"`
		Amount         string `json:"amount"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if e == nil {
		e = c.ShouldBindJSON(&q)
	}
	w, we := supplyWorkspaceID(q.WorkspaceID)
	p, pe := supplyID(q.ProviderID)
	a, ae := money.ParseDecimal(q.Amount)
	if e == nil {
		e = we
	}
	if e == nil {
		e = pe
	}
	if e == nil {
		e = ae
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	v, e := s.uc.CreditProvider(c.Request.Context(), u, w, p, a, q.IdempotencyKey)
	if e != nil {
		supplyFail(c, e)
		return
	}
	supplySuccess(c, ledgerView(v))
}
func ledgerView(v *biz.WorkspaceSupplyLedgerEntry) gin.H {
	return gin.H{"id": strconv.FormatInt(v.ID, 10), "workspace_id": idcodec.Encode(idcodec.PrefixWorkspace, v.WorkspaceID), "provider_id": strconv.FormatInt(v.ProviderID, 10), "kind": v.Kind, "amount": v.Amount, "balance_after": v.BalanceAfter, "settled_cost": v.SettledCost, "idempotency_key": v.IdempotencyKey, "reservation_id": v.ReservationID, "created_at": supplyTime(v.CreatedAt)}
}
func (s *WorkspaceSupplyService) listLedger(c *gin.Context) {
	u, e := supplyUserID(c)
	w, we := supplyWorkspaceID(c.Query("workspace_id"))
	p, pe := supplyID(c.Query("provider_id"))
	if e == nil {
		e = we
	}
	if e == nil {
		e = pe
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	items, e := s.uc.ListLedger(c.Request.Context(), u, w, p)
	if e != nil {
		supplyFail(c, e)
		return
	}
	views := make([]gin.H, 0, len(items))
	for i := range items {
		views = append(views, ledgerView(&items[i]))
	}
	supplySuccess(c, gin.H{"items": views})
}
func (s *WorkspaceSupplyService) listModels(c *gin.Context) {
	u, e := supplyUserID(c)
	w, we := supplyWorkspaceID(c.Query("workspace_id"))
	if e == nil {
		e = we
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	items, e := s.uc.ListModels(c.Request.Context(), u, w)
	if e != nil {
		supplyFail(c, e)
		return
	}
	views := make([]gin.H, 0, len(items))
	for i := range items {
		views = append(views, supplyModelView(&items[i]))
	}
	supplySuccess(c, gin.H{"items": views})
}
func (s *WorkspaceSupplyService) upsertModel(c *gin.Context) {
	u, e := supplyUserID(c)
	var q struct {
		WorkspaceID string `json:"workspace_id"`
		ID          string `json:"id"`
		Slug        string `json:"slug"`
		DisplayName string `json:"display_name"`
	}
	if e == nil {
		e = c.ShouldBindJSON(&q)
	}
	w, we := supplyWorkspaceID(q.WorkspaceID)
	if e == nil {
		e = we
	}
	var id int64
	if q.ID != "" {
		id, e = supplyID(q.ID)
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	v, e := s.uc.UpsertModel(c.Request.Context(), u, biz.WorkspaceSupplyModel{ID: id, WorkspaceID: w, Slug: q.Slug, DisplayName: q.DisplayName})
	if e != nil {
		supplyFail(c, e)
		return
	}
	supplySuccess(c, supplyModelView(v))
}
func (s *WorkspaceSupplyService) upsertOffer(c *gin.Context) {
	u, e := supplyUserID(c)
	var q struct {
		WorkspaceID      string `json:"workspace_id"`
		ID               string `json:"id"`
		ModelID          string `json:"model_id"`
		ProviderID       string `json:"provider_id"`
		UpstreamModel    string `json:"upstream_model"`
		InputPrice       string `json:"input_price"`
		OutputPrice      string `json:"output_price"`
		CachedInputPrice string `json:"cached_input_price"`
		Priority         int    `json:"priority"`
		MaxInputTokens   int64  `json:"max_input_tokens"`
		MaxOutputTokens  int64  `json:"max_output_tokens"`
		Enabled          bool   `json:"enabled"`
	}
	if e == nil {
		e = c.ShouldBindJSON(&q)
	}
	w, we := supplyWorkspaceID(q.WorkspaceID)
	if e == nil {
		e = we
	}
	var id int64
	if q.ID != "" {
		id, e = supplyID(q.ID)
	}
	m, me := supplyID(q.ModelID)
	p, pe := supplyID(q.ProviderID)
	ip, ie := money.ParseDecimal(q.InputPrice)
	op, oe := money.ParseDecimal(q.OutputPrice)
	cp, ce := money.ParseDecimal(q.CachedInputPrice)
	for _, x := range []error{me, pe, ie, oe, ce} {
		if e == nil {
			e = x
		}
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	v, e := s.uc.UpsertOffer(c.Request.Context(), u, biz.WorkspaceSupplyOffer{ID: id, WorkspaceID: w, ModelID: m, ProviderID: p, UpstreamModel: q.UpstreamModel, InputPrice: ip, OutputPrice: op, CachedInputPrice: cp, Priority: q.Priority, MaxInputTokens: q.MaxInputTokens, MaxOutputTokens: q.MaxOutputTokens, Enabled: q.Enabled})
	if e != nil {
		supplyFail(c, e)
		return
	}
	supplySuccess(c, offerView(*v))
}
func (s *WorkspaceSupplyService) reserve(c *gin.Context) {
	var q struct {
		WorkspaceID     int64  `json:"workspace_id"`
		APIKeyID        int64  `json:"apikey_id"`
		RequestID       string `json:"request_id"`
		Model           string `json:"model"`
		Protocol        string `json:"protocol"`
		MaxOutputTokens *int64 `json:"max_output_tokens"`
		InputBound      *int64 `json:"input_bound"`
	}
	if e := c.ShouldBindJSON(&q); e != nil {
		supplyInnerFail(c, apierr.New(apierr.ValidationFailed, "invalid request body"))
		return
	}
	if q.WorkspaceID <= 0 {
		supplyInnerFail(c, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
		return
	}
	v, e := s.uc.Reserve(c.Request.Context(), biz.WorkspaceSupplyReserveInput{WorkspaceID: q.WorkspaceID, APIKeyID: q.APIKeyID, RequestID: q.RequestID, Model: q.Model, Protocol: q.Protocol, MaxOutputTokens: q.MaxOutputTokens, InputBound: q.InputBound})
	if e != nil {
		supplyInnerFail(c, e)
		return
	}
	supplySuccess(c, gin.H{"reservation_id": v.ReservationID, "provider_id": strconv.FormatInt(v.ProviderID, 10), "offer_id": strconv.FormatInt(v.OfferID, 10), "replayed": v.Replayed, "protocol": v.Protocol, "base_url": v.BaseURL, "api_key": v.APIKey, "upstream_model": v.UpstreamModel, "max_input_tokens": v.MaxInputTokens, "max_output_tokens": v.MaxOutputTokens})
}
func (s *WorkspaceSupplyService) settle(c *gin.Context) {
	var q struct {
		ReservationID      string `json:"reservation_id"`
		RequestID          string `json:"request_id"`
		WorkspaceID        int64  `json:"workspace_id"`
		Outcome            string `json:"outcome"`
		InputTokens        int    `json:"input_tokens"`
		OutputTokens       int    `json:"output_tokens"`
		CachedInputTokens  int    `json:"cached_input_tokens"`
		ReasoningTokens    int    `json:"reasoning_tokens"`
		CacheWrite5mTokens int    `json:"cache_write_5m_tokens"`
		CacheWrite1hTokens int    `json:"cache_write_1h_tokens"`
	}
	if e := c.ShouldBindJSON(&q); e != nil {
		supplyInnerFail(c, apierr.New(apierr.ValidationFailed, "invalid request body"))
		return
	}
	if q.WorkspaceID <= 0 {
		supplyInnerFail(c, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
		return
	}
	e := s.uc.Settle(c.Request.Context(), biz.WorkspaceSupplySettleInput{ReservationID: q.ReservationID, RequestID: q.RequestID, WorkspaceID: q.WorkspaceID, InputTokens: int64(q.InputTokens), OutputTokens: int64(q.OutputTokens), CachedInputTokens: int64(q.CachedInputTokens), ReasoningTokens: int64(q.ReasoningTokens), CacheWrite5mTokens: int64(q.CacheWrite5mTokens), CacheWrite1hTokens: int64(q.CacheWrite1hTokens), Outcome: q.Outcome})
	if e != nil {
		supplyInnerFail(c, e)
		return
	}
	supplySuccess(c, gin.H{"settled": true})
}
