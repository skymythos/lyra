package biz

import (
	"context"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// ProjectMemberView is one membership row joined with the user profile.
type ProjectMemberView struct {
	UserID    int64
	Name      string
	Email     string
	AvatarURL string
	JoinedAt  time.Time
}

// ProjectKeyView is the project-owned API key's display summary.
type ProjectKeyView struct {
	ID            int64
	RequestPrefix string
	Status        string
}

// Project is the console-facing project aggregate. Members and Key are
// loaded alongside the row for list/detail views.
type Project struct {
	ID          int64
	Name        string
	Description string
	Status      string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Members     []ProjectMemberView
	HasKey      bool
	Key         *ProjectKeyView
}

// ProjectRepo persists projects, memberships and project-owned API keys.
type ProjectRepo interface {
	Create(ctx context.Context, name, description string, now time.Time) (*Project, error)
	List(ctx context.Context, userID *int64) ([]*Project, error)
	Get(ctx context.Context, projectID int64) (*Project, error)
	Update(ctx context.Context, projectID int64, name, description *string, now time.Time) (*Project, error)
	SetStatus(ctx context.Context, projectID int64, status string, now time.Time) (*Project, error)
	BindMember(ctx context.Context, projectID, userID int64, now time.Time) error
	UnbindMember(ctx context.Context, projectID, userID int64) error
	IsProjectMember(ctx context.Context, projectID, userID int64) (bool, error)
	ProjectIDsByUser(ctx context.Context, userID int64) ([]int64, error)
	// ProvisionKey creates the project's single API key when none exists and
	// returns the plaintext secret exactly once on creation.
	ProvisionKey(ctx context.Context, projectID int64, now time.Time) (key *APIKey, secret string, created bool, err error)
}

type ProjectUsecase struct {
	repo     ProjectRepo
	identity *IdentityUsecase
}

func NewProjectUsecase(repo ProjectRepo, identity *IdentityUsecase) *ProjectUsecase {
	return &ProjectUsecase{repo: repo, identity: identity}
}

func validateProjectName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return apierr.New(apierr.ValidationFailed, "project name is required")
	}
	if len(name) > 128 {
		return apierr.New(apierr.ValidationFailed, "project name must be at most 128 characters")
	}
	return nil
}

func (uc *ProjectUsecase) Create(ctx context.Context, actorUserID int64, name, description string) (*Project, error) {
	if _, err := uc.identity.RequireAdmin(ctx, actorUserID); err != nil {
		return nil, err
	}
	if err := validateProjectName(name); err != nil {
		return nil, err
	}
	return uc.repo.Create(ctx, strings.TrimSpace(name), strings.TrimSpace(description), time.Now().UTC())
}

// List returns all projects for administrators and the joined projects for
// members.
func (uc *ProjectUsecase) List(ctx context.Context, actorUserID int64) ([]*Project, error) {
	identity, err := uc.identity.Resolve(ctx, actorUserID)
	if err != nil {
		return nil, err
	}
	var userID *int64
	if identity.Role != RoleAdmin {
		userID = &actorUserID
	}
	return uc.repo.List(ctx, userID)
}

func (uc *ProjectUsecase) Get(ctx context.Context, actorUserID, projectID int64) (*Project, error) {
	identity, err := uc.identity.Resolve(ctx, actorUserID)
	if err != nil {
		return nil, err
	}
	project, err := uc.repo.Get(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if project == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "project not found")
	}
	if identity.Role != RoleAdmin {
		member := false
		for _, m := range project.Members {
			if m.UserID == actorUserID {
				member = true
				break
			}
		}
		if !member {
			return nil, apierr.New(apierr.PermissionDenied, "not allowed to view this project")
		}
	}
	return project, nil
}

func (uc *ProjectUsecase) Update(ctx context.Context, actorUserID, projectID int64, name, description *string) (*Project, error) {
	if _, err := uc.identity.RequireAdmin(ctx, actorUserID); err != nil {
		return nil, err
	}
	if name != nil {
		if err := validateProjectName(*name); err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(*name)
		name = &trimmed
	}
	if description != nil {
		trimmed := strings.TrimSpace(*description)
		description = &trimmed
	}
	project, err := uc.repo.Update(ctx, projectID, name, description, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if project == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "project not found")
	}
	return project, nil
}

func (uc *ProjectUsecase) SetStatus(ctx context.Context, actorUserID, projectID int64, status string) (*Project, error) {
	if _, err := uc.identity.RequireAdmin(ctx, actorUserID); err != nil {
		return nil, err
	}
	if status != ProjectActive && status != ProjectDisabled {
		return nil, apierr.New(apierr.ValidationFailed, "status must be active or disabled")
	}
	project, err := uc.repo.SetStatus(ctx, projectID, status, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if project == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "project not found")
	}
	return project, nil
}

func (uc *ProjectUsecase) BindMember(ctx context.Context, actorUserID, projectID, memberUserID int64) error {
	if _, err := uc.identity.RequireAdmin(ctx, actorUserID); err != nil {
		return err
	}
	return uc.repo.BindMember(ctx, projectID, memberUserID, time.Now().UTC())
}

func (uc *ProjectUsecase) UnbindMember(ctx context.Context, actorUserID, projectID, memberUserID int64) error {
	if _, err := uc.identity.RequireAdmin(ctx, actorUserID); err != nil {
		return err
	}
	return uc.repo.UnbindMember(ctx, projectID, memberUserID)
}

// ProvisionKey creates the project's API key when none exists. The plaintext
// secret is returned only on creation; an existing key is returned masked.
func (uc *ProjectUsecase) ProvisionKey(ctx context.Context, actorUserID, projectID int64) (*APIKey, string, bool, error) {
	if _, err := uc.identity.RequireAdmin(ctx, actorUserID); err != nil {
		return nil, "", false, err
	}
	return uc.repo.ProvisionKey(ctx, projectID, time.Now().UTC())
}
