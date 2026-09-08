package biz

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
)

// Enterprise application / invite-code parameters.
const (
	inviteCodeBytes = 8 // → 16 hex chars
	inviteCodeTTL   = 7 * 24 * time.Hour
)

// EnterpriseApplication is the biz view of an enterprise-account application
// plus its bound (1:1) single-use invite code.
type EnterpriseApplication struct {
	ID           int64
	Email        string
	CompanyName  string
	ContactName  string
	ContactPhone string
	Note         string
	Status       string // pending | approved | rejected | activated
	Reviewer     string
	ReviewNote   string
	ReviewedAt   *time.Time
	ActivatedAt  *time.Time
	CreatedAt    time.Time
}

type EnterpriseActivationInput struct {
	Email               string
	InviteCodeHash      string
	CompanyName         string
	NewUser             *NewUserInput
	PrepareSession      func(user *User) (*TokenPair, *SessionRecord, error)
	PrepareMFAChallenge func(user *User) (string, MFAChallenge, error)
}

type EnterpriseActivationResult struct {
	Application              *EnterpriseApplication
	User                     *User
	EnterpriseWorkspace      *Workspace
	PersonalWorkspaceCreated bool
	TokenPair                *TokenPair
	MFAChallengeToken        string
}

// EnterpriseRepo persists enterprise applications + their bound invite codes.
type EnterpriseRepo interface {
	CreateApplication(ctx context.Context, app *EnterpriseApplication) error
	GetOpenByEmailAndCompany(ctx context.Context, email, company string) (*EnterpriseApplication, error)
	GetByID(ctx context.Context, id int64) (*EnterpriseApplication, error)
	ListByStatus(ctx context.Context, status string, limit int) ([]*EnterpriseApplication, error)
	// Approve sets status=approved and stores the invite code hash + expiry.
	Approve(ctx context.Context, id int64, codeHash string, expiresAt time.Time, reviewer string) error
	// RequeueApprovalNotification atomically rotates approval credentials and
	// enqueues a fresh approval email. The operation ID is the idempotency key.
	RequeueApprovalNotification(ctx context.Context, id int64, operationID, requestedBy, codeHash string, expiresAt time.Time, mail MailIntent) (outboxID int64, persistedExpiry time.Time, err error)
	Reject(ctx context.Context, id int64, reviewer, reason string, mail MailIntent) error
	// ActivateAndProvision consumes an approved invite and creates every required
	// account/workspace row in one transaction. The application becomes activated
	// only after provisioning succeeds.
	ActivateAndProvision(ctx context.Context, in EnterpriseActivationInput) (*EnterpriseActivationResult, bool, error)
}

// EnterpriseMailer sends the invite-code email issued on approval.
type EnterpriseMailer interface {
	SendEnterpriseInvite(ctx context.Context, email, code, company string) error
}

const (
	MailKindEnterpriseApproved = "enterprise.approved"
	MailKindEnterpriseRejected = "enterprise.rejected"
)

var ErrEnterpriseReviewConflict = errors.New("enterprise application review state conflict")
var ErrEnterpriseApplicationConflict = errors.New("enterprise application already exists")
var enterpriseNotificationOperationIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89aAbB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`)

// EnterpriseUsecase implements the apply → approve → activate lifecycle.
type EnterpriseUsecase struct {
	apps        EnterpriseRepo
	users       AuthRepo
	workspaces  WorkspaceRepo
	codes       EmailCodeRepo
	mailer      EnterpriseMailer
	authUC      *AuthUsecase
	provisioner *StripeCustomerProvisioner
	notify      NotificationEmitter
	log         *log.Helper
}

// NewEnterpriseUsecase constructs the enterprise usecase. notify may be nil.
func NewEnterpriseUsecase(
	apps EnterpriseRepo,
	users AuthRepo,
	workspaces WorkspaceRepo,
	codes EmailCodeRepo,
	mailer EnterpriseMailer,
	authUC *AuthUsecase,
	provisioner *StripeCustomerProvisioner,
	notify NotificationEmitter,
	logger log.Logger,
) *EnterpriseUsecase {
	return &EnterpriseUsecase{
		apps:        apps,
		users:       users,
		workspaces:  workspaces,
		codes:       codes,
		mailer:      mailer,
		authUC:      authUC,
		provisioner: provisioner,
		notify:      notify,
		log:         log.NewHelper(logger),
	}
}

// ApplyInput is the enterprise application request.
type ApplyInput struct {
	Email        string
	CompanyName  string
	ContactName  string
	ContactPhone string
	Note         string
}

// Apply records a pending enterprise application. Only an unfinished
// application for the same email and company is coalesced; a user may own or
// join multiple enterprise workspaces.
func (uc *EnterpriseUsecase) Apply(ctx context.Context, in ApplyInput) (*EnterpriseApplication, error) {
	email := NormalizeEmail(in.Email)
	if !emailRe.MatchString(email) {
		return nil, apierr.New(apierr.ValidationFailed, "invalid email")
	}
	company := strings.TrimSpace(in.CompanyName)
	if company == "" || len(company) > 200 {
		return nil, apierr.New(apierr.ValidationFailed, "company_name must be 1-200 characters")
	}
	if existing, err := uc.apps.GetOpenByEmailAndCompany(ctx, email, company); err != nil {
		return nil, err
	} else if existing != nil {
		return existing, nil
	}
	app := &EnterpriseApplication{
		ID:           newID(),
		Email:        email,
		CompanyName:  company,
		ContactName:  strings.TrimSpace(in.ContactName),
		ContactPhone: strings.TrimSpace(in.ContactPhone),
		Note:         strings.TrimSpace(in.Note),
		Status:       "pending",
	}
	if err := uc.apps.CreateApplication(ctx, app); err != nil {
		if errors.Is(err, ErrEnterpriseApplicationConflict) {
			existing, lookupErr := uc.apps.GetOpenByEmailAndCompany(ctx, email, company)
			if lookupErr != nil {
				return nil, lookupErr
			}
			if existing != nil {
				return existing, nil
			}
		}
		return nil, err
	}
	// Best-effort: notify operators of the new application via subscribed bot
	// channels. Consumed by tclaw-admin's dispatcher, which drains event_outbox
	// and posts to wecom/feishu. A notify failure must never block the apply.
	if uc.notify != nil {
		title := fmt.Sprintf("新企业注册申请：%s", app.CompanyName)
		body := fmt.Sprintf(
			"- 公司：%s\n- 邮箱：%s\n- 联系人：%s\n- 电话：%s\n- 备注：%s",
			app.CompanyName, app.Email, orDash(app.ContactName), orDash(app.ContactPhone), orDash(app.Note),
		)
		if err := uc.notify.Emit(ctx, NotifyKindEnterpriseSubmit, strconv.FormatInt(app.ID, 10), title, body); err != nil {
			uc.log.Warnw("msg", "emit enterprise.submit failed", "application_id", app.ID, "err", err)
		}
	}
	return app, nil
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

// ListApplications returns applications filtered by status (empty = all).
func (uc *EnterpriseUsecase) ListApplications(ctx context.Context, status string, limit int) ([]*EnterpriseApplication, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return uc.apps.ListByStatus(ctx, strings.TrimSpace(status), limit)
}

// SendActivationCode sends a code isolated to the enterprise activation scene.
func (uc *EnterpriseUsecase) SendActivationCode(ctx context.Context, email, timezone string) error {
	return uc.authUC.SendEnterpriseCode(ctx, email, timezone)
}

// Approve generates a single-use invite code bound to the application email,
// stores its hash, emails it, and returns the plaintext code (admin-visible).
func (uc *EnterpriseUsecase) Approve(ctx context.Context, id int64, reviewer string) (string, error) {
	app, err := uc.apps.GetByID(ctx, id)
	if err != nil {
		return "", err
	}
	if app == nil {
		return "", apierr.New(apierr.ResourceNotFound, "application not found")
	}
	if app.Status == "activated" {
		return "", apierr.New(apierr.Conflict, "application already activated")
	}
	raw, err := crypto.GenerateRandomToken(inviteCodeBytes)
	if err != nil {
		return "", apierr.New(apierr.InternalError, "generate invite code").WithCause(err)
	}
	code := strings.ToUpper(raw)
	if err := uc.apps.Approve(ctx, id, crypto.HashSHA256(code), time.Now().Add(inviteCodeTTL), reviewer); err != nil {
		return "", err
	}
	if uc.mailer != nil {
		if err := uc.mailer.SendEnterpriseInvite(ctx, app.Email, code, app.CompanyName); err != nil {
			return "", err
		}
	} else {
		uc.log.Infow("msg", "enterprise invite issued (no mailer configured)", "email", app.Email, "code", code)
	}
	return code, nil
}

type EnterpriseReviewNotificationResult struct {
	ApplicationID int64
	Decision      string
	OutboxID      int64
	ExpiresAt     time.Time
}

// ResendReviewNotification queues a fresh decision email for a reviewed
// application. Approved applications receive a newly minted invite code so a
// resend never depends on recovering plaintext from a scrubbed outbox row.
func (uc *EnterpriseUsecase) ResendReviewNotification(ctx context.Context, id int64, reviewer, operationID string) (*EnterpriseReviewNotificationResult, error) {
	app, err := uc.apps.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if app == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "application not found")
	}
	if app.Status != "approved" || app.ActivatedAt != nil {
		return nil, apierr.New(apierr.Conflict, "only approved applications can resend approval email")
	}
	operationID = strings.TrimSpace(operationID)
	if !enterpriseNotificationOperationIDPattern.MatchString(operationID) {
		return nil, apierr.New(apierr.ValidationFailed, "operation_id must be a UUID")
	}
	raw, err := crypto.GenerateRandomToken(inviteCodeBytes)
	if err != nil {
		return nil, apierr.New(apierr.InternalError, "generate invite code").WithCause(err)
	}
	code := strings.ToUpper(raw)
	expiresAt := time.Now().Add(inviteCodeTTL)
	mail := MailIntent{
		Kind:      MailKindEnterpriseApproved,
		To:        app.Email,
		SourceRef: fmt.Sprintf("enterprise_application:%d:approval_resend:%s", id, operationID),
		ExpiresAt: expiresAt,
		Vars:      map[string]string{"invite_code": code, "company_name": app.CompanyName},
	}
	outboxID, persistedExpiry, err := uc.apps.RequeueApprovalNotification(ctx, id, operationID, reviewer, crypto.HashSHA256(code), expiresAt, mail)
	if err != nil {
		if errors.Is(err, ErrEnterpriseReviewConflict) {
			return nil, apierr.New(apierr.Conflict, "enterprise application can no longer resend approval email")
		}
		return nil, err
	}
	return &EnterpriseReviewNotificationResult{
		ApplicationID: id,
		Decision:      "approved",
		OutboxID:      outboxID,
		ExpiresAt:     persistedExpiry,
	}, nil
}

// Reject marks an application rejected.
func (uc *EnterpriseUsecase) Reject(ctx context.Context, id int64, reviewer, reason string) error {
	app, err := uc.apps.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if app == nil {
		return apierr.New(apierr.ResourceNotFound, "application not found")
	}
	reason = strings.TrimSpace(reason)
	err = uc.apps.Reject(ctx, id, reviewer, reason, MailIntent{
		Kind:      MailKindEnterpriseRejected,
		To:        app.Email,
		SourceRef: fmt.Sprintf("enterprise_application:%d", id),
		ExpiresAt: time.Now().Add(7 * 24 * time.Hour),
		Vars:      map[string]string{"company_name": app.CompanyName, "reason": reason},
	})
	if errors.Is(err, ErrEnterpriseReviewConflict) {
		return apierr.New(apierr.Conflict, "enterprise application was already reviewed or activated")
	}
	return err
}

// ActivateInput is the enterprise activation request (invite code + email code).
type ActivateInput struct {
	InviteCode  string
	Email       string
	Code        string // email verification code
	Password    string // required only when the email is new
	Name        string
	CompanyName string // enterprise workspace name (required)
	Locale      string
	Device      DeviceMetadata
}

// Activate consumes the invite code + email verification code, provisions an
// enterprise workspace (creating the user + personal workspace when the email is
// new, or attaching to the existing user otherwise), and issues a token pair.
func (uc *EnterpriseUsecase) Activate(ctx context.Context, in ActivateInput) (*AuthenticationResult, error) {
	email := NormalizeEmail(in.Email)
	if !emailRe.MatchString(email) {
		return nil, apierr.New(apierr.ValidationFailed, "invalid email")
	}
	if err := uc.authUC.AssertLoginAllowed(email); err != nil {
		return nil, err
	}
	invite := strings.ToUpper(strings.TrimSpace(in.InviteCode))
	if invite == "" {
		return nil, apierr.New(apierr.EnterpriseInviteInvalid, "invite code required")
	}
	if strings.TrimSpace(in.Code) == "" {
		return nil, apierr.New(apierr.VerificationCodeInvalid, "verification code required")
	}
	company := strings.TrimSpace(in.CompanyName)
	if company == "" || len(company) > 200 {
		return nil, apierr.New(apierr.ValidationFailed, "company_name must be 1-200 characters")
	}

	// 1) Resolve deterministic new-user inputs before consuming the one-time
	// credential. Persistence rechecks the user inside the activation transaction
	// to fence concurrent registrations.
	user, err := uc.users.GetUserByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	var newUser *NewUserInput
	if user == nil {
		if perr := validatePassword(in.Password); perr != nil {
			return nil, perr
		}
		name := strings.TrimSpace(in.Name)
		if name == "" {
			name = company
		}
		hash, herr := crypto.HashPassword(in.Password)
		if herr != nil {
			return nil, apierr.New(apierr.InternalError, "hash password").WithCause(herr)
		}
		locale, localeConfirmedAt, lerr := resolveNewUserLocale(in.Locale)
		if lerr != nil {
			return nil, lerr
		}
		newUser = &NewUserInput{
			Email:             email,
			Name:              name,
			PasswordHash:      hash,
			Locale:            locale,
			LocaleConfirmedAt: localeConfirmedAt,
			Timezone:          "Asia/Shanghai",
			Registration:      RegistrationSource{Channel: RegistrationChannelPassword},
		}
	}

	// 2) Email verification proves mailbox control. Run it only after all
	// deterministic request validation so a correct code is not wasted by a
	// locally detectable password error.
	okCode, err := uc.codes.Verify(ctx, enterpriseCodeScene, email, strings.TrimSpace(in.Code))
	if err != nil {
		return nil, err
	}
	if !okCode {
		return nil, apierr.New(apierr.VerificationCodeInvalid, "verification code invalid or expired")
	}

	// 3) Consume the invite and provision the complete account graph atomically.
	activation, ok, err := uc.apps.ActivateAndProvision(ctx, EnterpriseActivationInput{
		Email:          email,
		InviteCodeHash: crypto.HashSHA256(invite),
		CompanyName:    company,
		NewUser:        newUser,
		PrepareSession: func(user *User) (*TokenPair, *SessionRecord, error) {
			return uc.authUC.prepareIssuedTokenPair(user, true, in.Device)
		},
		PrepareMFAChallenge: func(user *User) (string, MFAChallenge, error) {
			return uc.authUC.prepareMFAChallenge(user.ID, true, in.Device)
		},
	})
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apierr.New(apierr.EnterpriseInviteInvalid, "invite code invalid, used, or expired")
	}
	user = activation.User

	// Best-effort external provisioning starts only after the database transaction
	// committed; it cannot leave an activated application without local resources.
	if activation.PersonalWorkspaceCreated {
		_ = uc.provisioner.Ensure(ctx, user.DefaultWorkspaceID, user.Email, "个人空间", "personal")
	}
	// Best-effort Stripe customer for the enterprise workspace. Company name
	// is more descriptive on the Stripe dashboard than the owner's personal
	// name in this scope.
	_ = uc.provisioner.Ensure(ctx, activation.EnterpriseWorkspace.ID, email, company, "enterprise")

	// 4) The login session committed with the account graph.
	if activation.MFAChallengeToken != "" {
		return mfaRequiredResult(activation.MFAChallengeToken), nil
	}
	return authenticatedResult(activation.TokenPair), nil
}
