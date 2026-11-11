package biz

import (
	"context"
	"errors"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// ManagedMemberInput identifies an account by issuer and stable subject, never by email.
type ManagedMemberInput struct {
	ExternalID   string `json:"external_id"`
	Issuer       string `json:"issuer"`
	Subject      string `json:"subject"`
	Email        string `json:"email"`
	Name         string `json:"name"`
	Role         string `json:"role"`
	AccessStatus string `json:"access_status"`
}

type ManagedMember struct {
	ID           string `json:"id"`
	ExternalID   string `json:"external_id"`
	Issuer       string `json:"issuer"`
	Subject      string `json:"subject"`
	Email        string `json:"email"`
	Name         string `json:"name"`
	Role         string `json:"role"`
	AccessStatus string `json:"access_status"`
	UserID       int64  `json:"-"`
}

type ManagedCredential struct {
	KeyID      string `json:"key_id"`
	APIKey     string `json:"api_key"`
	Generation int64  `json:"generation"`
}

var ErrIntegrationUnavailable = errors.New("integration propagation is unavailable")

// IntegrationRepo persists identity binding and credentials before acknowledging propagation.
// Repeating an ensure after a lost response returns the same credential, without rotation.
type IntegrationRepo interface {
	EnsureMember(context.Context, string, ManagedMemberInput) (*ManagedMember, error)
	GetMember(context.Context, string, string) (*ManagedMember, error)
	EnsureCredential(context.Context, string, string) (*ManagedCredential, error)
	EnsurePlatformCredential(context.Context, string) (*ManagedCredential, error)
	PutOIDCState(context.Context, string, []byte) error
	TakeOIDCState(context.Context, string) ([]byte, error)
}

type IntegrationUsecase struct {
	repo   IntegrationRepo
	config conf.Integration
}

func NewIntegrationUsecase(repo IntegrationRepo, config conf.Integration) *IntegrationUsecase {
	return &IntegrationUsecase{repo: repo, config: config}
}

func (uc *IntegrationUsecase) EnsureMember(ctx context.Context, in ManagedMemberInput) (*ManagedMember, error) {
	if err := validateManagedMember(uc.config.Issuer, in); err != nil {
		return nil, err
	}
	in.Email = NormalizeEmail(in.Email)
	in.Name = strings.TrimSpace(in.Name)
	return uc.repo.EnsureMember(ctx, uc.config.InstallationID, in)
}

func validateManagedMember(issuer string, in ManagedMemberInput) error {
	if in.Issuer != issuer || in.Subject == "" || in.Subject != in.ExternalID || len(in.Subject) > 255 {
		return apierr.New(apierr.ValidationFailed, "issuer and stable external subject do not match this installation")
	}
	if !emailRe.MatchString(NormalizeEmail(in.Email)) || len(in.Email) > 255 || strings.TrimSpace(in.Name) == "" || len(in.Name) > 64 {
		return apierr.New(apierr.ValidationFailed, "valid email and name are required")
	}
	if in.Role != RoleAdmin && in.Role != RoleMember {
		return apierr.New(apierr.ValidationFailed, "role must be admin or member")
	}
	if in.AccessStatus != AccessActive && in.AccessStatus != AccessSuspended {
		return apierr.New(apierr.ValidationFailed, "access_status must be active or suspended")
	}
	return nil
}

func (uc *IntegrationUsecase) GetMember(ctx context.Context, externalID string) (*ManagedMember, error) {
	return uc.repo.GetMember(ctx, uc.config.InstallationID, externalID)
}
func (uc *IntegrationUsecase) EnsureCredential(ctx context.Context, externalID string) (*ManagedCredential, error) {
	return uc.repo.EnsureCredential(ctx, uc.config.InstallationID, externalID)
}
func (uc *IntegrationUsecase) EnsurePlatformCredential(ctx context.Context) (*ManagedCredential, error) {
	return uc.repo.EnsurePlatformCredential(ctx, uc.config.InstallationID)
}

// LoginExternal issues ordinary native sessions only after loading the current account.
// A previously asserted but now suspended account cannot receive a new session.
func (uc *AuthUsecase) LoginExternal(ctx context.Context, userID int64, metadata DeviceMetadata) (*TokenPair, error) {
	user, err := uc.repo.GetUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user == nil || user.AccessStatus != AccessActive || user.RemovedAt != nil || user.Status != "active" {
		return nil, apierr.New(apierr.AccountSuspended, "account access is suspended")
	}
	if err = uc.AssertLoginAllowed(user.Email); err != nil {
		return nil, err
	}
	return uc.issueTokenPair(ctx, user, false, metadata)
}
