package service

import (
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// PrivacyService exposes the privacy-export handlers (§11).
type PrivacyService struct {
	uc *biz.PrivacyUsecase
}

// NewPrivacyService constructs the service.
func NewPrivacyService(uc *biz.PrivacyUsecase) *PrivacyService {
	return &PrivacyService{uc: uc}
}

type exportView struct {
	ID           string  `json:"id"`
	Type         string  `json:"type"`
	RequestedAt  string  `json:"requested_at"`
	ReadyAt      *string `json:"ready_at"`
	Status       string  `json:"status"`
	DownloadHint string  `json:"download_hint,omitempty"`
	ExpiresAt    *string `json:"expires_at,omitempty"`
	SHA256       string  `json:"sha256,omitempty"`
	SizeBytes    int64   `json:"size_bytes,omitempty"`
}

func toExportView(e *biz.PrivacyExport) exportView {
	v := exportView{
		ID:          idcodec.Encode(idcodec.PrefixExport, e.ID),
		Type:        e.Type,
		RequestedAt: e.RequestedAt.UTC().Format(time.RFC3339),
		Status:      e.Status,
		SHA256:      e.SHA256,
		SizeBytes:   e.SizeBytes,
	}
	if e.Status == "ready" {
		v.DownloadHint = "7 天后过期"
	}
	if e.ReadyAt != nil {
		s := e.ReadyAt.UTC().Format(time.RFC3339)
		v.ReadyAt = &s
	}
	if e.DownloadExpiresAt != nil {
		s := e.DownloadExpiresAt.UTC().Format(time.RFC3339)
		v.ExpiresAt = &s
	}
	return v
}

// List handles GET /api/v1/privacy/export/list (§11.1).
func (s *PrivacyService) List(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	items, err := s.uc.List(ctx, userID, wsID)
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]exportView, 0, len(items))
	for _, e := range items {
		views = append(views, toExportView(e))
	}
	return success(ctx, map[string]any{"items": views})
}

type createExportRequest struct {
	WorkspaceID string `json:"workspace_id"`
	Type        string `json:"type"`
}

// Create handles POST /api/v1/privacy/export/create (§11.2).
func (s *PrivacyService) Create(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req createExportRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	e, err := s.uc.Create(ctx, userID, wsID, req.Type)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toExportView(e))
}

// DownloadURL handles GET /api/v1/privacy/export/download_url (§11.3).
func (s *PrivacyService) DownloadURL(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	enc := ctx.Query().Get("export_id")
	if enc == "" {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "export_id is required"))
	}
	exportID, derr := idcodec.Decode(idcodec.PrefixExport, enc)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid export_id"))
	}
	d, err := s.uc.DownloadURL(ctx, userID, wsID, exportID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{
		"url":        d.URL,
		"expires_at": d.ExpiresAt.UTC().Format(time.RFC3339),
		"sha256":     d.SHA256,
	})
}

// Download streams the file bytes for a signed download link (§11.3). The
// route is public but every parameter is signed via HMAC; unauthenticated
// tampering surfaces as HTTP 403.
func (s *PrivacyService) Download(ctx transporthttp.Context) error {
	q := ctx.Query()
	exportID, err := strconv.ParseInt(q.Get("export_id"), 10, 64)
	if err != nil {
		return ctx.Result(http.StatusBadRequest, map[string]any{"error": "bad export_id"})
	}
	exp, err := strconv.ParseInt(q.Get("exp"), 10, 64)
	if err != nil {
		return ctx.Result(http.StatusBadRequest, map[string]any{"error": "bad exp"})
	}
	// The signed URL embeds the user id implicitly (via the HMAC); we require
	// the caller to also present the user id as query so we can verify the
	// signature. Frontend embeds it in the link produced by DownloadURL.
	userID, err := strconv.ParseInt(q.Get("uid"), 10, 64)
	if err != nil {
		return ctx.Result(http.StatusBadRequest, map[string]any{"error": "bad uid"})
	}
	sig := q.Get("u")
	if sig == "" {
		return ctx.Result(http.StatusForbidden, map[string]any{"error": "missing signature"})
	}
	row, verr := s.uc.VerifyDownload(ctx, userID, exportID, exp, sig)
	if verr != nil {
		return ctx.Result(http.StatusForbidden, map[string]any{"error": apierr.From(verr).Message})
	}
	f, oerr := os.Open(row.FilePath)
	if oerr != nil {
		return ctx.Result(http.StatusNotFound, map[string]any{"error": "file missing"})
	}
	defer f.Close()
	w := ctx.Response()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", "attachment; filename=\"privacy-export.json\"")
	fi, _ := f.Stat()
	if fi != nil {
		w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	}
	http.ServeContent(w, ctx.Request(), "privacy-export.json", time.Now(), f)
	return nil
}
