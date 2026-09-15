package service

import (
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// ProjectService exposes project management and project-key provisioning.
type ProjectService struct {
	uc *biz.ProjectUsecase
}

// NewProjectService constructs the project service.
func NewProjectService(uc *biz.ProjectUsecase) *ProjectService {
	return &ProjectService{uc: uc}
}

type projectMemberView struct {
	UserID    string `json:"user_id"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	AvatarURL string `json:"avatar_url,omitempty"`
	JoinedAt  string `json:"joined_at"`
}

type projectKeyView struct {
	ID            string `json:"id"`
	RequestPrefix string `json:"request_prefix"`
	Status        string `json:"status"`
}

type projectView struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Status      string              `json:"status"`
	CreatedAt   string              `json:"created_at"`
	UpdatedAt   string              `json:"updated_at"`
	Members     []projectMemberView `json:"members"`
	HasKey      bool                `json:"has_key"`
	Key         *projectKeyView     `json:"key,omitempty"`
}

func toProjectView(p *biz.Project) projectView {
	members := make([]projectMemberView, 0, len(p.Members))
	for _, m := range p.Members {
		members = append(members, projectMemberView{
			UserID:    idcodec.Encode(idcodec.PrefixUser, m.UserID),
			Name:      m.Name,
			Email:     m.Email,
			AvatarURL: m.AvatarURL,
			JoinedAt:  m.JoinedAt.UTC().Format("2006-01-02T15:04:05Z"),
		})
	}
	view := projectView{
		ID:          idcodec.Encode(idcodec.PrefixProject, p.ID),
		Name:        p.Name,
		Description: p.Description,
		Status:      p.Status,
		CreatedAt:   p.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
		UpdatedAt:   p.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z"),
		Members:     members,
		HasKey:      p.HasKey,
	}
	if p.Key != nil {
		view.Key = &projectKeyView{
			ID:            idcodec.Encode(idcodec.PrefixAPIKey, p.Key.ID),
			RequestPrefix: p.Key.RequestPrefix,
			Status:        p.Key.Status,
		}
	}
	return view
}

func decodeProjectID(encoded string) (int64, error) {
	id, err := idcodec.Decode(idcodec.PrefixProject, encoded)
	if err != nil {
		return 0, apierr.New(apierr.ValidationFailed, "invalid project_id")
	}
	return id, nil
}

func decodeMemberID(encoded string) (int64, error) {
	id, err := idcodec.Decode(idcodec.PrefixUser, encoded)
	if err != nil {
		return 0, apierr.New(apierr.ValidationFailed, "invalid user_id")
	}
	return id, nil
}

type createProjectRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Create handles POST /api/v1/project/create. A project always receives its
// API key on creation; the plaintext secret is returned exactly once.
func (s *ProjectService) Create(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req createProjectRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	project, err := s.uc.Create(ctx, userID, req.Name, req.Description)
	if err != nil {
		return fail(ctx, err)
	}
	key, secret, _, kerr := s.uc.ProvisionKey(ctx, userID, project.ID)
	if kerr != nil {
		return fail(ctx, apierr.New(apierr.InternalError,
			"project was created but its API key could not be issued; issue it from project management").WithCause(kerr))
	}
	fresh, err := s.uc.Get(ctx, userID, project.ID)
	if err != nil {
		return fail(ctx, err)
	}
	ctx.Response().Header().Set("Cache-Control", "no-store")
	return success(ctx, map[string]any{
		"project":     toProjectView(fresh),
		"key":         toAPIKeyView(key),
		"full_secret": secret,
	})
}

// List handles GET /api/v1/project/list: all projects for administrators,
// joined projects for members.
func (s *ProjectService) List(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	query := ctx.Query()
	projects, err := s.uc.List(ctx, userID, biz.ProjectListFilter{
		Name:        query.Get("q"),
		Description: query.Get("description"),
		Status:      query.Get("status"),
	})
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]projectView, 0, len(projects))
	for _, p := range projects {
		views = append(views, toProjectView(p))
	}
	return success(ctx, map[string]any{"projects": views})
}

type projectRefRequest struct {
	ProjectID string `json:"project_id"`
}

type updateProjectRequest struct {
	ProjectID   string  `json:"project_id"`
	Name        *string `json:"name"`
	Description *string `json:"description"`
}

// Update handles POST /api/v1/project/update.
func (s *ProjectService) Update(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req updateProjectRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	projectID, derr := decodeProjectID(req.ProjectID)
	if derr != nil {
		return fail(ctx, derr)
	}
	project, err := s.uc.Update(ctx, userID, projectID, req.Name, req.Description)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toProjectView(project))
}

type setProjectStatusRequest struct {
	ProjectID string `json:"project_id"`
	Status    string `json:"status"`
}

// SetStatus handles POST /api/v1/project/set_status. The owned project API
// key is written to the matching status in the same transaction.
func (s *ProjectService) SetStatus(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req setProjectStatusRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	projectID, derr := decodeProjectID(req.ProjectID)
	if derr != nil {
		return fail(ctx, derr)
	}
	project, err := s.uc.SetStatus(ctx, userID, projectID, req.Status)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toProjectView(project))
}

type projectMemberRequest struct {
	ProjectID string `json:"project_id"`
	UserID    string `json:"user_id"`
}

// BindMember handles POST /api/v1/project/member/bind.
func (s *ProjectService) BindMember(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req projectMemberRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	projectID, derr := decodeProjectID(req.ProjectID)
	if derr != nil {
		return fail(ctx, derr)
	}
	memberID, derr := decodeMemberID(req.UserID)
	if derr != nil {
		return fail(ctx, derr)
	}
	if err := s.uc.BindMember(ctx, userID, projectID, memberID); err != nil {
		return fail(ctx, err)
	}
	project, err := s.uc.Get(ctx, userID, projectID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toProjectView(project))
}

// UnbindMember handles POST /api/v1/project/member/unbind.
func (s *ProjectService) UnbindMember(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req projectMemberRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	projectID, derr := decodeProjectID(req.ProjectID)
	if derr != nil {
		return fail(ctx, derr)
	}
	memberID, derr := decodeMemberID(req.UserID)
	if derr != nil {
		return fail(ctx, derr)
	}
	if err := s.uc.UnbindMember(ctx, userID, projectID, memberID); err != nil {
		return fail(ctx, err)
	}
	project, err := s.uc.Get(ctx, userID, projectID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toProjectView(project))
}

// ProvisionKey handles POST /api/v1/project/apikey/create. The plaintext
// secret is returned exactly once, on creation only.
func (s *ProjectService) ProvisionKey(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req projectRefRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	projectID, derr := decodeProjectID(req.ProjectID)
	if derr != nil {
		return fail(ctx, derr)
	}
	key, secret, created, err := s.uc.ProvisionKey(ctx, userID, projectID)
	if err != nil {
		return fail(ctx, err)
	}
	resp := map[string]any{"key": toAPIKeyView(key), "created": created}
	if created {
		ctx.Response().Header().Set("Cache-Control", "no-store")
		resp["full_secret"] = secret
	}
	return success(ctx, resp)
}
