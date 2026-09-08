package biz

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// --- in-memory fakes --------------------------------------------------------

type enterpriseTestRepo struct {
	byID       map[int64]*EnterpriseApplication
	auth       *authTestRepo
	workspaces *workspaceTestRepo
	// hashes stores the invite code hash + expiry per app id (set on Approve).
	hash       map[int64]string
	expires    map[int64]time.Time
	rejectMail MailIntent
	reviewMail MailIntent
	reviewOps  map[string]int64
	reviewExp  map[string]time.Time
}

func newEnterpriseTestRepo() *enterpriseTestRepo {
	return &enterpriseTestRepo{
		byID:      map[int64]*EnterpriseApplication{},
		hash:      map[int64]string{},
		expires:   map[int64]time.Time{},
		reviewOps: map[string]int64{},
		reviewExp: map[string]time.Time{},
	}
}

func (r *enterpriseTestRepo) CreateApplication(_ context.Context, app *EnterpriseApplication) error {
	cp := *app
	r.byID[app.ID] = &cp
	return nil
}

func (r *enterpriseTestRepo) GetOpenByEmailAndCompany(_ context.Context, email, company string) (*EnterpriseApplication, error) {
	for _, a := range r.byID {
		if a.Email == email && strings.EqualFold(a.CompanyName, company) && (a.Status == "pending" || a.Status == "approved") {
			cp := *a
			return &cp, nil
		}
	}
	return nil, nil
}

func (r *enterpriseTestRepo) GetByID(_ context.Context, id int64) (*EnterpriseApplication, error) {
	if a, ok := r.byID[id]; ok {
		cp := *a
		return &cp, nil
	}
	return nil, nil
}

func (r *enterpriseTestRepo) ListByStatus(_ context.Context, status string, _ int) ([]*EnterpriseApplication, error) {
	var out []*EnterpriseApplication
	for _, a := range r.byID {
		if status == "" || a.Status == status {
			cp := *a
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (r *enterpriseTestRepo) Approve(_ context.Context, id int64, codeHash string, expiresAt time.Time, reviewer string) error {
	a := r.byID[id]
	a.Status = "approved"
	a.Reviewer = reviewer
	r.hash[id] = codeHash
	r.expires[id] = expiresAt
	return nil
}

func (r *enterpriseTestRepo) RequeueApprovalNotification(_ context.Context, id int64, operationID, requestedBy, codeHash string, expiresAt time.Time, mail MailIntent) (int64, time.Time, error) {
	a := r.byID[id]
	if a == nil || a.Status != "approved" || a.ActivatedAt != nil {
		return 0, time.Time{}, ErrEnterpriseReviewConflict
	}
	if outboxID, ok := r.reviewOps[operationID]; ok {
		return outboxID, r.reviewExp[operationID], nil
	}
	outboxID := int64(len(r.reviewOps) + 100)
	r.reviewOps[operationID] = outboxID
	r.reviewExp[operationID] = expiresAt
	r.hash[id] = codeHash
	r.expires[id] = expiresAt
	r.reviewMail = mail
	return outboxID, expiresAt, nil
}

func (r *enterpriseTestRepo) Reject(_ context.Context, id int64, reviewer, reason string, mail MailIntent) error {
	a := r.byID[id]
	a.Status = "rejected"
	a.Reviewer = reviewer
	a.ReviewNote = reason
	r.rejectMail = mail
	return nil
}

func (r *enterpriseTestRepo) ActivateAndProvision(ctx context.Context, in EnterpriseActivationInput) (*EnterpriseActivationResult, bool, error) {
	for _, a := range r.byID {
		if a.Email != in.Email || a.Status != "approved" || r.hash[a.ID] != in.InviteCodeHash || time.Now().After(r.expires[a.ID]) {
			continue
		}
		user, err := r.auth.GetUserByEmail(ctx, in.Email)
		if err != nil {
			return nil, false, err
		}
		personalCreated := false
		if user == nil {
			if in.NewUser == nil {
				return nil, false, errors.New("new enterprise user inputs are required")
			}
			user, err = r.auth.CreateUserWithWorkspace(ctx, *in.NewUser)
			if err != nil {
				return nil, false, err
			}
			personalCreated = true
		}
		pair, _, err := in.PrepareSession(user)
		if err != nil {
			return nil, false, err
		}
		workspace, err := r.workspaces.Create(
			ctx,
			&Workspace{Type: WorkspaceTypeEnterprise, Label: in.CompanyName, OwnerUserID: user.ID},
			user.ID,
			user.Email,
			user.Name,
		)
		if err != nil {
			return nil, false, err
		}
		a.Status = "activated"
		now := time.Now()
		a.ActivatedAt = &now
		cp := *a
		return &EnterpriseActivationResult{
			Application: &cp, User: user, EnterpriseWorkspace: workspace,
			PersonalWorkspaceCreated: personalCreated,
			TokenPair:                pair,
		}, true, nil
	}
	return nil, false, nil
}

type recordedEnterpriseMailer struct {
	sent []struct{ email, code, company string }
}

type recordedVerificationMailer struct {
	register   int
	enterprise int
}

func (m *recordedVerificationMailer) SendRegisterCode(context.Context, string, string, string, time.Duration) error {
	m.register++
	return nil
}

func (m *recordedVerificationMailer) SendEnterpriseCode(context.Context, string, string, string) error {
	m.enterprise++
	return nil
}

func (m *recordedEnterpriseMailer) SendEnterpriseInvite(_ context.Context, email, code, company string) error {
	m.sent = append(m.sent, struct{ email, code, company string }{email, code, company})
	return nil
}

func newEnterpriseUsecase() (*EnterpriseUsecase, *enterpriseTestRepo, *authTestRepo, *workspaceTestRepo, *recordedEnterpriseMailer) {
	apps := newEnterpriseTestRepo()
	authRepo := newAuthTestRepo()
	wsRepo := newWorkspaceTestRepo()
	apps.auth = authRepo
	apps.workspaces = wsRepo
	codes := &emailCodeTestRepo{}
	mailer := &recordedEnterpriseMailer{}
	authUC := NewAuthUsecase(authRepo, newSessionTestRepo(), nil, nil, codes, &recordedVerificationMailer{}, nil, nil, nil,
		&conf.Auth{JWTSecret: "test-secret", JWTExpireMinutes: 30, RefreshExpireDays: 7},
		log.NewStdLogger(io.Discard))
	uc := NewEnterpriseUsecase(apps, authRepo, wsRepo, codes, mailer, authUC, nil, nil, log.NewStdLogger(io.Discard))
	return uc, apps, authRepo, wsRepo, mailer
}

func TestEnterpriseCodeUsesDedicatedScene(t *testing.T) {
	uc, _, _, _, _ := newEnterpriseUsecase()
	codes := uc.authUC.codes.(*emailCodeTestRepo)
	mailer := uc.authUC.verifyMailer.(*recordedVerificationMailer)
	if err := uc.SendActivationCode(context.Background(), "owner@example.com", "Asia/Shanghai"); err != nil {
		t.Fatal(err)
	}
	if codes.savedScene != "" || mailer.enterprise != 1 || mailer.register != 0 {
		t.Fatalf("send scene=%q mailer=%+v", codes.savedScene, mailer)
	}

	app, _ := uc.Apply(context.Background(), ApplyInput{Email: "owner@example.com", CompanyName: "Corp"})
	invite, _ := uc.Approve(context.Background(), app.ID, "admin")
	_, _ = uc.Activate(context.Background(), ActivateInput{
		InviteCode: invite, Email: "owner@example.com", Code: testRegisterCode,
		Password: "correct1horse", Name: "Owner", CompanyName: "Corp",
	})
	if codes.verifiedScene != enterpriseCodeScene {
		t.Fatalf("verify scene=%q, want %q", codes.verifiedScene, enterpriseCodeScene)
	}
}

func TestEnterpriseActivateAllowlistRejectsBeforeEmailCodeConsumption(t *testing.T) {
	uc, _, _, _, _ := newEnterpriseUsecase()
	uc.authUC.loginAccess = NewLoginAccessPolicy(live.New(&live.Snapshot{
		LoginAllowlist: conf.LoginAllowlist{Emails: []string{"allowed@example.com"}},
	}))
	codes := uc.codes.(*emailCodeTestRepo)

	_, err := uc.Activate(context.Background(), ActivateInput{
		InviteCode: "INVITE", Email: "blocked@example.com", Code: testRegisterCode,
		Password: "correct1horse", Name: "Blocked", CompanyName: "Corp",
	})
	if apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("Activate() error = %v, want PermissionDenied", err)
	}
	if codes.verifiedScene != "" {
		t.Fatal("blocked enterprise activation consumed its email code")
	}
}

// --- tests ------------------------------------------------------------------

func TestEnterpriseApplyCreatesPendingAndCoalescesSameCompany(t *testing.T) {
	uc, _, _, _, _ := newEnterpriseUsecase()
	app, err := uc.Apply(context.Background(), ApplyInput{Email: "Boss@Corp.com", CompanyName: "Corp"})
	if err != nil {
		t.Fatalf("Apply error = %v", err)
	}
	if app.Status != "pending" || app.Email != "boss@corp.com" {
		t.Fatalf("unexpected app: %+v", app)
	}
	again, err := uc.Apply(context.Background(), ApplyInput{Email: "boss@corp.com", CompanyName: "Corp"})
	if err != nil {
		t.Fatalf("second Apply error = %v", err)
	}
	if again.ID != app.ID {
		t.Fatalf("expected coalesced application, got new id")
	}
}

func TestEnterpriseApplyAllowsExistingEmailToCreateAnotherEnterprise(t *testing.T) {
	uc, apps, _, _, _ := newEnterpriseUsecase()
	first, err := uc.Apply(context.Background(), ApplyInput{Email: "owner@example.com", CompanyName: "First Corp"})
	if err != nil {
		t.Fatal(err)
	}
	apps.byID[first.ID].Status = "activated"

	second, err := uc.Apply(context.Background(), ApplyInput{Email: "owner@example.com", CompanyName: "Second Corp"})
	if err != nil {
		t.Fatalf("same email must be allowed to create another enterprise: %v", err)
	}
	if second.ID == first.ID || second.CompanyName != "Second Corp" {
		t.Fatalf("second application = %+v, first = %+v", second, first)
	}
}

func TestEnterpriseApproveAndActivateNewUser(t *testing.T) {
	uc, _, authRepo, wsRepo, mailer := newEnterpriseUsecase()
	app, _ := uc.Apply(context.Background(), ApplyInput{Email: "new@corp.com", CompanyName: "Corp"})
	code, err := uc.Approve(context.Background(), app.ID, "admin")
	if err != nil {
		t.Fatalf("Approve error = %v", err)
	}
	if len(mailer.sent) != 1 || mailer.sent[0].code != code {
		t.Fatalf("invite email not sent: %+v", mailer.sent)
	}

	pair, err := uc.Activate(context.Background(), ActivateInput{
		InviteCode: code, Email: "new@corp.com", Code: testRegisterCode,
		Password: "correct1horse", Name: "Boss", CompanyName: "Corp", Locale: UserLocaleEnglish,
	})
	if err != nil {
		t.Fatalf("Activate error = %v", err)
	}
	if pair.AccessToken == "" {
		t.Fatalf("expected token pair")
	}
	if authRepo.created == nil || authRepo.created.Email != "new@corp.com" {
		t.Fatalf("new user not created: %+v", authRepo.created)
	}
	if authRepo.created.Locale != UserLocaleEnglish || authRepo.created.LocaleConfirmedAt == nil {
		t.Fatalf("new user locale = %q confirmed_at = %v", authRepo.created.Locale, authRepo.created.LocaleConfirmedAt)
	}
	if authRepo.created.Registration.Channel != RegistrationChannelPassword || authRepo.created.Registration.Provider != "" {
		t.Fatalf("registration source = %+v, want password", authRepo.created.Registration)
	}
	if wsRepo.created == nil || wsRepo.created.Type != WorkspaceTypeEnterprise {
		t.Fatalf("enterprise workspace not created: %+v", wsRepo.created)
	}
}

func TestEnterpriseResendReviewNotificationReissuesApprovedInvite(t *testing.T) {
	uc, apps, _, _, _ := newEnterpriseUsecase()
	app, _ := uc.Apply(context.Background(), ApplyInput{Email: "owner@example.com", CompanyName: "Acme"})
	if _, err := uc.Approve(context.Background(), app.ID, "first-reviewer"); err != nil {
		t.Fatal(err)
	}
	previousHash := apps.hash[app.ID]

	result, err := uc.ResendReviewNotification(context.Background(), app.ID, "reviewer", "019f9697-1ab2-7000-8000-000000000001")
	if err != nil {
		t.Fatalf("ResendReviewNotification error = %v", err)
	}
	if result.Decision != "approved" || result.OutboxID == 0 {
		t.Fatalf("result = %+v", result)
	}
	if apps.hash[app.ID] == previousHash {
		t.Fatal("resend must replace the previous invite code")
	}
	if apps.reviewMail.SourceRef != "enterprise_application:"+strconv.FormatInt(app.ID, 10)+":approval_resend:019f9697-1ab2-7000-8000-000000000001" {
		t.Fatalf("source_ref = %q", apps.reviewMail.SourceRef)
	}
	if apps.reviewMail.Kind != MailKindEnterpriseApproved || apps.reviewMail.To != "owner@example.com" {
		t.Fatalf("mail intent = %+v", apps.reviewMail)
	}
	if apps.reviewMail.Vars["company_name"] != "Acme" || apps.reviewMail.Vars["invite_code"] == "" {
		t.Fatalf("mail vars = %+v", apps.reviewMail.Vars)
	}
}

func TestEnterpriseResendReviewNotificationRejectsPendingAndActivated(t *testing.T) {
	for _, status := range []string{"pending", "rejected", "activated"} {
		t.Run(status, func(t *testing.T) {
			uc, apps, _, _, _ := newEnterpriseUsecase()
			app, _ := uc.Apply(context.Background(), ApplyInput{Email: "owner@example.com", CompanyName: "Acme"})
			apps.byID[app.ID].Status = status

			if _, err := uc.ResendReviewNotification(context.Background(), app.ID, "reviewer", "019f9697-1ab2-7000-8000-000000000002"); err == nil {
				t.Fatalf("status %q must reject resend", status)
			}
			if apps.reviewMail.Kind != "" {
				t.Fatalf("status %q queued mail %+v", status, apps.reviewMail)
			}
		})
	}
}

func TestEnterpriseResendReviewNotificationIsIdempotentPerOperation(t *testing.T) {
	uc, apps, _, _, _ := newEnterpriseUsecase()
	app, _ := uc.Apply(context.Background(), ApplyInput{Email: "owner@example.com", CompanyName: "Acme"})
	if _, err := uc.Approve(context.Background(), app.ID, "reviewer"); err != nil {
		t.Fatal(err)
	}
	first, err := uc.ResendReviewNotification(context.Background(), app.ID, "reviewer", "019f9697-1ab2-7000-8000-000000000003")
	if err != nil {
		t.Fatal(err)
	}
	firstHash := apps.hash[app.ID]
	later, err := uc.ResendReviewNotification(context.Background(), app.ID, "reviewer", "019f9697-1ab2-7000-8000-000000000004")
	if err != nil {
		t.Fatal(err)
	}
	laterHash := apps.hash[app.ID]
	if laterHash == firstHash {
		t.Fatal("a distinct operation must rotate the invite code")
	}
	replayed, err := uc.ResendReviewNotification(context.Background(), app.ID, "reviewer", "019f9697-1ab2-7000-8000-000000000003")
	if err != nil {
		t.Fatal(err)
	}
	if replayed.OutboxID != first.OutboxID || !replayed.ExpiresAt.Equal(first.ExpiresAt) {
		t.Fatalf("first=%+v replayed=%+v later=%+v", first, replayed, later)
	}
	if apps.hash[app.ID] != laterHash || len(apps.reviewOps) != 2 {
		t.Fatalf("hash rotated or duplicate operation queued: hash=%q ops=%v", apps.hash[app.ID], apps.reviewOps)
	}
}

func TestEnterpriseRejectSendsApplicantEmail(t *testing.T) {
	uc, apps, _, _, _ := newEnterpriseUsecase()
	app, _ := uc.Apply(context.Background(), ApplyInput{Email: "owner@corp.com", CompanyName: "Acme"})

	if err := uc.Reject(context.Background(), app.ID, "admin@example.com", "Business information could not be verified."); err != nil {
		t.Fatalf("Reject error = %v", err)
	}
	if apps.byID[app.ID].Status != "rejected" {
		t.Fatalf("status = %q, want rejected", apps.byID[app.ID].Status)
	}
	mail := apps.rejectMail
	if mail.Kind != MailKindEnterpriseRejected || mail.To != "owner@corp.com" || mail.SourceRef != "enterprise_application:"+strconv.FormatInt(app.ID, 10) {
		t.Fatalf("rejection mail intent = %+v", mail)
	}
	if mail.Vars["company_name"] != "Acme" || mail.Vars["reason"] != "Business information could not be verified." {
		t.Fatalf("rejection mail vars = %+v", mail.Vars)
	}
}

func TestEnterpriseActivateMissingPasswordDoesNotConsumeInvite(t *testing.T) {
	uc, apps, authRepo, wsRepo, _ := newEnterpriseUsecase()
	app, _ := uc.Apply(context.Background(), ApplyInput{Email: "new@corp.com", CompanyName: "Corp"})
	code, _ := uc.Approve(context.Background(), app.ID, "admin")

	_, err := uc.Activate(context.Background(), ActivateInput{
		InviteCode: code, Email: "new@corp.com", Code: testRegisterCode, CompanyName: "Corp",
	})
	if apierr.From(err).Code != apierr.WeakPassword {
		t.Fatalf("Activate error = %v, want WeakPassword", err)
	}
	if apps.byID[app.ID].Status != "approved" || apps.byID[app.ID].ActivatedAt != nil {
		t.Fatalf("application consumed after validation failure: %+v", apps.byID[app.ID])
	}
	if authRepo.created != nil || wsRepo.created != nil {
		t.Fatalf("resources created after validation failure: user=%+v workspace=%+v", authRepo.created, wsRepo.created)
	}
	if codes := uc.authUC.codes.(*emailCodeTestRepo); codes.verifiedScene != "" {
		t.Fatalf("verification code consumed before deterministic validation: scene=%q", codes.verifiedScene)
	}
}

func TestEnterpriseActivateExistingUserAddsWorkspaceOnly(t *testing.T) {
	uc, _, authRepo, wsRepo, _ := newEnterpriseUsecase()
	authRepo.users["own@corp.com"] = &User{ID: 42, Email: "own@corp.com", Name: "Owner", Status: "active", DefaultWorkspaceID: 7}

	app, _ := uc.Apply(context.Background(), ApplyInput{Email: "own@corp.com", CompanyName: "Corp"})
	code, _ := uc.Approve(context.Background(), app.ID, "admin")

	_, err := uc.Activate(context.Background(), ActivateInput{InviteCode: code, Email: "own@corp.com", Code: testRegisterCode, CompanyName: "Corp"})
	if err != nil {
		t.Fatalf("Activate (existing) error = %v", err)
	}
	if authRepo.created != nil {
		t.Fatalf("existing user must not be re-created")
	}
	if wsRepo.created == nil || wsRepo.created.OwnerUserID != 42 {
		t.Fatalf("enterprise ws not attached to existing user: %+v", wsRepo.created)
	}
}

func TestEnterpriseActivateConsumesTheMatchingApplicationWhenEmailHasSeveral(t *testing.T) {
	uc, apps, authRepo, wsRepo, _ := newEnterpriseUsecase()
	authRepo.users["owner@example.com"] = &User{ID: 42, Email: "owner@example.com", Name: "Owner", Status: "active", DefaultWorkspaceID: 7}

	first, _ := uc.Apply(context.Background(), ApplyInput{Email: "owner@example.com", CompanyName: "First Corp"})
	firstCode, _ := uc.Approve(context.Background(), first.ID, "admin")
	second, _ := uc.Apply(context.Background(), ApplyInput{Email: "owner@example.com", CompanyName: "Second Corp"})
	secondCode, _ := uc.Approve(context.Background(), second.ID, "admin")

	if _, err := uc.Activate(context.Background(), ActivateInput{
		InviteCode: secondCode, Email: "owner@example.com", Code: testRegisterCode, CompanyName: "Second Corp",
	}); err != nil {
		t.Fatalf("activate second enterprise: %v", err)
	}
	if apps.byID[first.ID].Status != "approved" || apps.byID[second.ID].Status != "activated" {
		t.Fatalf("application states first=%q second=%q", apps.byID[first.ID].Status, apps.byID[second.ID].Status)
	}
	if wsRepo.created == nil || wsRepo.created.Label != "Second Corp" || wsRepo.created.OwnerUserID != 42 {
		t.Fatalf("created workspace = %+v", wsRepo.created)
	}
	if firstCode == secondCode {
		t.Fatal("independent applications must have independent invite codes")
	}
}

func TestEnterpriseActivateRejectsWrongAndReusedCode(t *testing.T) {
	uc, _, _, _, _ := newEnterpriseUsecase()
	app, _ := uc.Apply(context.Background(), ApplyInput{Email: "x@corp.com", CompanyName: "Corp"})
	code, _ := uc.Approve(context.Background(), app.ID, "admin")

	// wrong invite code
	_, err := uc.Activate(context.Background(), ActivateInput{InviteCode: "WRONGCODE", Email: "x@corp.com", Code: testRegisterCode, Password: "correct1horse", CompanyName: "Corp"})
	if apierr.From(err).Code != apierr.EnterpriseInviteInvalid {
		t.Fatalf("expected EnterpriseInviteInvalid for wrong code, got %v", err)
	}

	// correct code activates once
	if _, err := uc.Activate(context.Background(), ActivateInput{InviteCode: code, Email: "x@corp.com", Code: testRegisterCode, Password: "correct1horse", Name: "X", CompanyName: "Corp"}); err != nil {
		t.Fatalf("first activate error = %v", err)
	}
	// reused → rejected (single-use)
	_, err = uc.Activate(context.Background(), ActivateInput{InviteCode: code, Email: "x@corp.com", Code: testRegisterCode, Password: "correct1horse", Name: "X", CompanyName: "Corp"})
	if apierr.From(err).Code != apierr.EnterpriseInviteInvalid {
		t.Fatalf("expected EnterpriseInviteInvalid on reuse, got %v", err)
	}
}
