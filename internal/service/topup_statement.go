package service

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

var topupStatementExportSlots = make(chan struct{}, 2)

type TopupStatementService struct{ uc *biz.TopupStatementUsecase }

func NewTopupStatementService(uc *biz.TopupStatementUsecase) *TopupStatementService {
	return &TopupStatementService{uc: uc}
}

type topupStatementExportRequest struct {
	WorkspaceID      string   `json:"workspace_id"`
	BillingRecordIDs []string `json:"billing_record_ids"`
	From             string   `json:"from"`
	To               string   `json:"to"`
	Format           string   `json:"format"`
}

func decodeTopupStatementExportRequest(req topupStatementExportRequest) (biz.TopupStatementRequest, error) {
	workspaceID, err := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if err != nil {
		return biz.TopupStatementRequest{}, apierr.New(apierr.ValidationFailed, "invalid workspace_id")
	}
	result := biz.TopupStatementRequest{WorkspaceID: workspaceID, Format: strings.TrimSpace(req.Format)}
	for _, value := range req.BillingRecordIDs {
		id, err := idcodec.Decode(idcodec.PrefixBillingRec, value)
		if err != nil {
			return biz.TopupStatementRequest{}, apierr.New(apierr.ValidationFailed, "invalid billing_record_id")
		}
		result.BillingRecordIDs = append(result.BillingRecordIDs, id)
	}
	if strings.TrimSpace(req.From) != "" {
		from, err := time.Parse(time.RFC3339, req.From)
		if err != nil {
			return biz.TopupStatementRequest{}, apierr.New(apierr.ValidationFailed, "from must be RFC3339")
		}
		result.From = &from
	}
	if strings.TrimSpace(req.To) != "" {
		to, err := time.Parse(time.RFC3339, req.To)
		if err != nil {
			return biz.TopupStatementRequest{}, apierr.New(apierr.ValidationFailed, "to must be RFC3339")
		}
		result.To = &to
	}
	return result, nil
}

func (s *TopupStatementService) Export(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var raw topupStatementExportRequest
	if err := bindJSON(ctx, &raw); err != nil {
		return fail(ctx, err)
	}
	req, err := decodeTopupStatementExportRequest(raw)
	if err != nil {
		return fail(ctx, err)
	}
	select {
	case topupStatementExportSlots <- struct{}{}:
		defer func() { <-topupStatementExportSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	content, fileName, err := s.uc.Export(ctx, userID, req)
	if err != nil {
		return fail(ctx, err)
	}
	w := ctx.Response()
	if strings.EqualFold(req.Format, "csv") {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", fileName))
	w.Header().Set("Content-Length", strconv.Itoa(len(content)))
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	_, err = w.Write(content)
	return err
}
