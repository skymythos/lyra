package service

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/gin-gonic/gin"
)

type LyraService struct{ uc *biz.LyraUsecase }

func NewLyraService(uc *biz.LyraUsecase) *LyraService { return &LyraService{uc: uc} }
func RegisterLyraRoutes(public *gin.RouterGroup, svc *LyraService) {
	public.GET("/lyra/models", svc.list)
	public.GET("/lyra/models/detail", svc.detail)
	public.POST("/lyra/models/upsert", svc.upsert)
	public.POST("/lyra/models/status", svc.status)
	public.GET("/lyra/executions", svc.executions)
	public.GET("/lyra/executions/detail", svc.executionDetail)
}

func RegisterLyraGatewayRoutes(gateway *gin.RouterGroup, svc *LyraService) {
	gateway.POST("/gateway/lyra/executions", svc.recordExecution)
}

func (s *LyraService) recordExecution(c *gin.Context) {
	const maxReportBytes = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxReportBytes+1))
	if err != nil || len(raw) > maxReportBytes {
		supplyInnerFail(c, apierr.New(apierr.PayloadTooLarge, "Lyra execution report exceeds 1 MiB"))
		return
	}
	var report biz.LyraExecutionReport
	if err := json.Unmarshal(raw, &report); err != nil {
		supplyInnerFail(c, apierr.New(apierr.ValidationFailed, "invalid Lyra execution report"))
		return
	}
	report.Raw = raw
	if err := s.uc.SaveExecution(c.Request.Context(), report); err != nil {
		supplyInnerFail(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"recorded": true, "execution_id": report.ExecutionID})
}

func (s *LyraService) executions(c *gin.Context) {
	userID, err := supplyUserID(c)
	if err != nil {
		supplyFail(c, err)
		return
	}
	page := atoiDefault(c.Query("page"), 1)
	pageSize := atoiDefault(c.Query("page_size"), 50)
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 50
	}
	items, total, err := s.uc.Executions(c.Request.Context(), userID, (page-1)*pageSize, pageSize)
	if err != nil {
		supplyFail(c, err)
		return
	}
	supplySuccess(c, gin.H{"items": items, "total": total, "page": page, "page_size": pageSize})
}

func (s *LyraService) executionDetail(c *gin.Context) {
	userID, err := supplyUserID(c)
	if err != nil {
		supplyFail(c, err)
		return
	}
	item, err := s.uc.ExecutionDetail(c.Request.Context(), userID, c.Query("execution_id"))
	if err != nil {
		supplyFail(c, err)
		return
	}
	supplySuccess(c, gin.H{"execution": item})
}

func (s *LyraService) Version(c *gin.Context) {
	var request struct {
		Slug    string `json:"slug"`
		Version int    `json:"version"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.Slug == "" || request.Version < 1 {
		supplyInnerFail(c, apierr.New(apierr.ValidationFailed, "slug and version are required"))
		return
	}
	version, err := s.uc.Version(c.Request.Context(), request.Slug, request.Version)
	if err != nil {
		supplyInnerFail(c, err)
		return
	}
	supplySuccess(c, version)
}
func (s *LyraService) list(c *gin.Context) {
	userID, err := supplyUserID(c)
	if err != nil {
		supplyFail(c, err)
		return
	}
	models, err := s.uc.List(c.Request.Context(), userID)
	if err != nil {
		supplyFail(c, err)
		return
	}
	supplySuccess(c, gin.H{"items": models, "total": len(models)})
}
func (s *LyraService) detail(c *gin.Context) {
	userID, err := supplyUserID(c)
	if err != nil {
		supplyFail(c, err)
		return
	}
	model, err := s.uc.Detail(c.Request.Context(), userID, c.Query("slug"))
	if err != nil {
		supplyFail(c, err)
		return
	}
	supplySuccess(c, gin.H{"model": model})
}
func (s *LyraService) upsert(c *gin.Context) {
	userID, err := supplyUserID(c)
	if err != nil {
		supplyFail(c, err)
		return
	}
	var request biz.LyraModel
	if err := c.ShouldBindJSON(&request); err != nil {
		supplyFail(c, apierr.New(apierr.ValidationFailed, "invalid Lyra model request"))
		return
	}
	model, err := s.uc.Upsert(c.Request.Context(), userID, request)
	if err != nil {
		supplyFail(c, err)
		return
	}
	supplySuccess(c, model)
}
func (s *LyraService) status(c *gin.Context) {
	userID, err := supplyUserID(c)
	if err != nil {
		supplyFail(c, err)
		return
	}
	var request struct {
		Slug    string `json:"slug"`
		Enabled *bool  `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || strings.TrimSpace(request.Slug) == "" || request.Enabled == nil {
		supplyFail(c, apierr.New(apierr.ValidationFailed, "slug and enabled are required"))
		return
	}
	model, err := s.uc.SetStatus(c.Request.Context(), userID, request.Slug, *request.Enabled)
	if err != nil {
		supplyFail(c, err)
		return
	}
	supplySuccess(c, model)
}
