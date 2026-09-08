package service

import (
	"strconv"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// EnterpriseService exposes the enterprise apply → activate public handlers and
// the internal admin approval handlers.
type EnterpriseService struct {
	uc        *biz.EnterpriseUsecase
	turnstile turnstileVerifier
}

// NewEnterpriseService constructs the enterprise service.
func NewEnterpriseService(uc *biz.EnterpriseUsecase, authConf *conf.Auth) *EnterpriseService {
	secret := ""
	if authConf != nil {
		secret = authConf.TurnstileSecret
	}
	return &EnterpriseService{uc: uc, turnstile: newTurnstileVerifier(secret)}
}

type enterpriseAppView struct {
	ID           string `json:"application_id"`
	Email        string `json:"email"`
	CompanyName  string `json:"company_name"`
	ContactName  string `json:"contact_name,omitempty"`
	ContactPhone string `json:"contact_phone,omitempty"`
	Status       string `json:"status"`
	CreatedAt    string `json:"created_at"`
}

func toEnterpriseAppView(a *biz.EnterpriseApplication) enterpriseAppView {
	return enterpriseAppView{
		ID:           strconv.FormatInt(a.ID, 10),
		Email:        a.Email,
		CompanyName:  a.CompanyName,
		ContactName:  a.ContactName,
		ContactPhone: a.ContactPhone,
		Status:       a.Status,
		CreatedAt:    a.CreatedAt.UTC().Format(time.RFC3339),
	}
}

// --- public --------------------------------------------------------------

type enterpriseApplyRequest struct {
	Email        string `json:"email"`
	CompanyName  string `json:"company_name"`
	ContactName  string `json:"contact_name"`
	ContactPhone string `json:"contact_phone"`
	Note         string `json:"note"`
	CFToken      string `json:"cf-turnstile-response"`
}

// Apply handles POST /api/v1/auth/enterprise/apply.
func (s *EnterpriseService) Apply(ctx transporthttp.Context) error {
	var req enterpriseApplyRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	if err := verifyTurnstileRequest(ctx, s.turnstile, req.CFToken); err != nil {
		return fail(ctx, err)
	}
	app, err := s.uc.Apply(ctx, biz.ApplyInput{
		Email:        req.Email,
		CompanyName:  req.CompanyName,
		ContactName:  req.ContactName,
		ContactPhone: req.ContactPhone,
		Note:         req.Note,
	})
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]interface{}{
		"application": toEnterpriseAppView(app),
		"status":      app.Status,
	})
}

type enterpriseActivateRequest struct {
	InviteCode  string `json:"invite_code"`
	Email       string `json:"email"`
	Code        string `json:"code"`
	Password    string `json:"password"`
	Name        string `json:"name"`
	CompanyName string `json:"company_name"`
	Locale      string `json:"locale"`
}

type enterpriseSendCodeRequest struct {
	Email    string `json:"email"`
	Timezone string `json:"timezone"`
}

// SendCode handles POST /api/v1/auth/enterprise/send_code.
func (s *EnterpriseService) SendCode(ctx transporthttp.Context) error {
	var req enterpriseSendCodeRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	if err := s.uc.SendActivationCode(ctx, req.Email, req.Timezone); err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]interface{}{
		"queued": true, "expires_in": biz.EnterpriseCodeExpiresIn, "resend_after": biz.EmailCodeResendAfter,
	})
}

// Activate handles POST /api/v1/auth/enterprise/activate.
func (s *EnterpriseService) Activate(ctx transporthttp.Context) error {
	var req enterpriseActivateRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	metadata := deviceMetadata(ctx)
	result, err := s.uc.Activate(ctx, biz.ActivateInput{
		InviteCode:  req.InviteCode,
		Email:       req.Email,
		Code:        req.Code,
		Password:    req.Password,
		Name:        req.Name,
		CompanyName: req.CompanyName,
		Locale:      req.Locale,
		Device:      metadata,
	})
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, authenticationTransportResponse(ctx, result, true))
}

// --- internal admin ------------------------------------------------------

type enterpriseListRequest struct {
	Status string `json:"status"`
	Limit  int    `json:"limit"`
}

// ListApplications handles POST /inner/api/v1/admin/enterprise/applications/list.
func (s *EnterpriseService) ListApplications(ctx transporthttp.Context) error {
	var req enterpriseListRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	apps, err := s.uc.ListApplications(ctx, req.Status, req.Limit)
	if err != nil {
		return fail(ctx, err)
	}
	items := make([]enterpriseAppView, 0, len(apps))
	for _, a := range apps {
		items = append(items, toEnterpriseAppView(a))
	}
	return success(ctx, map[string]interface{}{"items": items})
}

type enterpriseApproveRequest struct {
	ApplicationID string `json:"application_id"`
	Reviewer      string `json:"reviewer"`
}

// Approve handles POST /inner/api/v1/admin/enterprise/applications/approve.
func (s *EnterpriseService) Approve(ctx transporthttp.Context) error {
	var req enterpriseApproveRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	id, perr := strconv.ParseInt(req.ApplicationID, 10, 64)
	if perr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid application_id"))
	}
	code, err := s.uc.Approve(ctx, id, req.Reviewer)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]interface{}{"application_id": req.ApplicationID, "invite_code": code})
}

type enterpriseRejectRequest struct {
	ApplicationID string `json:"application_id"`
	Reviewer      string `json:"reviewer"`
	Reason        string `json:"reason"`
}

type enterpriseResendApprovalRequest struct {
	ApplicationID string `json:"application_id"`
	Reviewer      string `json:"reviewer"`
	OperationID   string `json:"operation_id"`
}

// ResendApprovalEmail handles a reviewed application notification retry by
// issuing a fresh invite and queueing a new mail event.
func (s *EnterpriseService) ResendApprovalEmail(ctx transporthttp.Context) error {
	var req enterpriseResendApprovalRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	id, perr := strconv.ParseInt(req.ApplicationID, 10, 64)
	if perr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid application_id"))
	}
	result, err := s.uc.ResendReviewNotification(ctx, id, req.Reviewer, req.OperationID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]interface{}{
		"application_id":    req.ApplicationID,
		"decision":          result.Decision,
		"queued":            true,
		"outbox_id":         strconv.FormatInt(result.OutboxID, 10),
		"invite_expires_at": result.ExpiresAt.UTC(),
	})
}

// Reject handles POST /inner/api/v1/admin/enterprise/applications/reject.
func (s *EnterpriseService) Reject(ctx transporthttp.Context) error {
	var req enterpriseRejectRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	id, perr := strconv.ParseInt(req.ApplicationID, 10, 64)
	if perr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid application_id"))
	}
	if err := s.uc.Reject(ctx, id, req.Reviewer, req.Reason); err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]interface{}{"application_id": req.ApplicationID, "status": "rejected"})
}
