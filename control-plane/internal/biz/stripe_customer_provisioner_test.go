package biz

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

// --- fakes -----------------------------------------------------------------

type fakeCustomerGateway struct {
	returnID  string
	returnErr error
	calls     []CreateCustomerInput
	updateErr error
	updates   []customerNameUpdate
}

func (f *fakeCustomerGateway) CreateCustomer(_ context.Context, in CreateCustomerInput) (string, error) {
	f.calls = append(f.calls, in)
	return f.returnID, f.returnErr
}

type customerNameUpdate struct {
	CustomerID    string
	WorkspaceID   int64
	WorkspaceName string
	Kind          string
}

func (f *fakeCustomerGateway) UpdateCustomerProfile(_ context.Context, customerID string, workspaceID int64, workspaceName, kind string) error {
	f.updates = append(f.updates, customerNameUpdate{customerID, workspaceID, workspaceName, kind})
	return f.updateErr
}

// fakeBillingRepo implements the two methods StripeCustomerProvisioner needs.
// All other BillingRepo methods panic on use — tests must not exercise them.
type fakeBillingRepo struct {
	existing             *PaymentMethod
	byWorkspace          map[int64]*PaymentMethod
	wallet               *Wallet
	currentMonthSpend    int64
	currentMonthSpendErr error
	topupSession         *TopupSession
	postTopupCalls       []string
	appliedRefund        *TopupRefund
	upserts              []upsertCall
	getErr               error
	upsertErr            error
	existingConsumed     bool
	invoice              *Invoice
	nameSyncs            []customerNameSync
	nameSyncUpdated      *bool
	nameSyncErr          error
	reservedRefund       *TopupRefundRequest
	reserveExisting      bool
}

func (f *fakeBillingRepo) ReserveTopupRefund(_ context.Context, request *TopupRefundRequest) (*TopupRefundRequest, error) {
	copy := *request
	copy.Status = "reserved"
	copy.Existing = f.reserveExisting
	copy.WalletBalanceBeforeUSD = "10"
	copy.WalletBalanceAfterUSD = "5.75"
	f.reservedRefund = &copy
	return &copy, nil
}

func (f *fakeBillingRepo) FailTopupRefund(_ context.Context, requestID, _ string) (*TopupRefundRequest, error) {
	if f.reservedRefund == nil || f.reservedRefund.RequestID != requestID {
		return nil, errors.New("refund request not found")
	}
	copy := *f.reservedRefund
	copy.Status = "failed"
	return &copy, nil
}

func (f *fakeBillingRepo) ApplyTopupRefund(_ context.Context, paymentID, _ int64, refund *TopupRefund) (bool, error) {
	if f.topupSession == nil || f.topupSession.ID != paymentID {
		return false, errors.New("payment not found")
	}
	copy := *refund
	f.appliedRefund = &copy
	return true, nil
}

type upsertCall struct {
	WorkspaceID      int64
	StripeCustomerID string
}

type customerNameSync struct {
	WorkspaceID   int64
	CustomerID    string
	WorkspaceName string
	Version       int16
}

func (f *fakeBillingRepo) GetPaymentMethod(_ context.Context, workspaceID int64) (*PaymentMethod, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	if f.byWorkspace != nil {
		return f.byWorkspace[workspaceID], nil
	}
	// Legacy single-row mode: only returned for the workspace it was seeded
	// on. Tests that need multi-workspace independence should set byWorkspace.
	if f.existing != nil && f.existing.WorkspaceID == workspaceID {
		return f.existing, nil
	}
	return nil, nil
}

func (f *fakeBillingRepo) UpsertPaymentMethod(_ context.Context, workspaceID int64, customerID string) error {
	if f.upsertErr != nil {
		return f.upsertErr
	}
	f.upserts = append(f.upserts, upsertCall{workspaceID, customerID})
	if f.byWorkspace == nil {
		f.byWorkspace = map[int64]*PaymentMethod{}
	}
	f.byWorkspace[workspaceID] = &PaymentMethod{WorkspaceID: workspaceID, StripeCustomerID: customerID}
	return nil
}

func (f *fakeBillingRepo) ReplacePaymentMethodCustomer(_ context.Context, workspaceID int64, expectedCustomerID, replacementCustomerID string) (bool, error) {
	if f.existing != nil && f.existing.WorkspaceID == workspaceID && f.existing.StripeCustomerID == expectedCustomerID {
		f.existing.StripeCustomerID = replacementCustomerID
		return true, nil
	}
	if current := f.byWorkspace[workspaceID]; current != nil && current.StripeCustomerID == expectedCustomerID {
		current.StripeCustomerID = replacementCustomerID
		return true, nil
	}
	return false, nil
}

func (f *fakeBillingRepo) MarkStripeCustomerProfileSynced(_ context.Context, workspaceID int64, customerID, workspaceName string, version int16) (bool, error) {
	f.nameSyncs = append(f.nameSyncs, customerNameSync{workspaceID, customerID, workspaceName, version})
	if f.nameSyncErr != nil {
		return false, f.nameSyncErr
	}
	if f.nameSyncUpdated != nil {
		return *f.nameSyncUpdated, nil
	}
	return true, nil
}

// Unused methods.
func (f *fakeBillingRepo) GetWallet(context.Context, int64) (*Wallet, error) {
	if f.wallet != nil {
		copy := *f.wallet
		return &copy, nil
	}
	panic("not called in provisioner tests")
}
func (f *fakeBillingRepo) GetSubscription(context.Context, int64) (*Subscription, error) {
	panic("not called")
}
func (f *fakeBillingRepo) ListRecords(context.Context, int64, string, *time.Time, *time.Time, int, int) ([]*BillingRecord, int64, error) {
	panic("not called")
}
func (f *fakeBillingRepo) AvgDailySpendUsdCents(context.Context, int64, int) (int64, error) {
	panic("not called")
}
func (f *fakeBillingRepo) CurrentMonthSpendUsdCents(context.Context, int64, time.Time) (int64, error) {
	return f.currentMonthSpend, f.currentMonthSpendErr
}
func (f *fakeBillingRepo) CreateTopupSession(_ context.Context, session *TopupSession) error {
	copy := *session
	f.topupSession = &copy
	return nil
}
func (f *fakeBillingRepo) AttachTopupSession(_ context.Context, paymentID int64, stripeSessionID string, expiresAt time.Time) error {
	if f.topupSession == nil || f.topupSession.ID != paymentID {
		return errors.New("payment not found")
	}
	f.topupSession.StripeSessionID = stripeSessionID
	f.topupSession.ExpiresAt = &expiresAt
	f.topupSession.Status = "pending"
	return nil
}
func (f *fakeBillingRepo) GetTopupSession(_ context.Context, paymentID int64) (*TopupSession, error) {
	if f.topupSession == nil || f.topupSession.ID != paymentID {
		return nil, nil
	}
	copy := *f.topupSession
	return &copy, nil
}
func (f *fakeBillingRepo) GetTopupSessionByStripeID(context.Context, string) (*TopupSession, error) {
	if f.topupSession != nil {
		copy := *f.topupSession
		return &copy, nil
	}
	panic("not called")
}
func (f *fakeBillingRepo) CountPendingTopups(context.Context, int64, time.Time) (int64, error) {
	return 0, nil
}
func (f *fakeBillingRepo) MarkTopupStatus(_ context.Context, paymentID int64, fromStatuses []string, status string) (bool, error) {
	if f.topupSession == nil || f.topupSession.ID != paymentID {
		return false, nil
	}
	allowed := false
	for _, from := range fromStatuses {
		allowed = allowed || f.topupSession.Status == from
	}
	if !allowed {
		return false, nil
	}
	f.topupSession.Status = status
	return true, nil
}
func (f *fakeBillingRepo) PostTopup(_ context.Context, paymentID int64, _ int64) (bool, error) {
	if f.topupSession == nil || f.topupSession.ID != paymentID || f.topupSession.Status == "posted" {
		return false, nil
	}
	f.postTopupCalls = append(f.postTopupCalls, f.topupSession.StripeSessionID)
	f.topupSession.Status = "posted"
	now := time.Now()
	f.topupSession.PostedAt = &now
	if f.wallet != nil {
		f.wallet.BalanceUsdCents += f.topupSession.AmountUsdCents
	}
	return true, nil
}
func (f *fakeBillingRepo) AttachTopupInvoice(_ context.Context, paymentID int64, invoiceID string) error {
	if f.topupSession == nil || f.topupSession.ID != paymentID {
		return errors.New("payment not found")
	}
	f.topupSession.InvoiceID = invoiceID
	return nil
}
func (f *fakeBillingRepo) UpsertTopupInvoice(_ context.Context, paymentID int64, invoice *Invoice) error {
	if f.topupSession == nil || f.topupSession.ID != paymentID {
		return errors.New("payment not found")
	}
	copy := *invoice
	f.invoice = &copy
	f.topupSession.InvoiceID = invoice.StripeInvoiceID
	return nil
}
func (f *fakeBillingRepo) UpdateWalletContact(context.Context, int64, map[string]any) (*Wallet, error) {
	panic("not called")
}
func (f *fakeBillingRepo) GetInvoice(context.Context, int64, string) (*Invoice, error) {
	if f.invoice == nil {
		return nil, nil
	}
	copy := *f.invoice
	return &copy, nil
}

// --- tests -----------------------------------------------------------------

func TestProvisionerNilShortCircuits(t *testing.T) {
	var p *StripeCustomerProvisioner
	if err := p.Ensure(context.Background(), 42, "a@b.com", "Alice", "personal"); err != nil {
		t.Fatalf("nil provisioner should return nil, got %v", err)
	}
}

func TestProvisionerSkipsGatewayWhenCustomerExists(t *testing.T) {
	gw := &fakeCustomerGateway{returnID: "cus_new_wont_be_used"}
	repo := &fakeBillingRepo{existing: &PaymentMethod{WorkspaceID: 42, StripeCustomerID: "cus_prior"}}
	p := NewStripeCustomerProvisioner(gw, repo, log.NewStdLogger(io.Discard))

	if err := p.Ensure(context.Background(), 42, "a@b.com", "Alice", "personal"); err != nil {
		t.Fatalf("Ensure err = %v", err)
	}
	if len(gw.calls) != 0 {
		t.Fatalf("gateway must not be called when customer already exists; calls=%d", len(gw.calls))
	}
	if len(repo.upserts) != 0 {
		t.Fatalf("upsert must not be called; got %d", len(repo.upserts))
	}
}

func TestProvisionerEnsureResultAndLogDistinguishExistingBindingNoop(t *testing.T) {
	var logs bytes.Buffer
	gw := &fakeCustomerGateway{returnID: "cus_new_wont_be_used"}
	repo := &fakeBillingRepo{existing: &PaymentMethod{WorkspaceID: 42, StripeCustomerID: "cus_prior"}}
	p := NewStripeCustomerProvisioner(gw, repo, log.NewStdLogger(&logs))

	result, err := p.ensureWithResult(context.Background(), 42, "private@example.test", "Private Name", "personal")
	if err != nil {
		t.Fatal(err)
	}
	if result.result != "noop" || result.reason != "binding_exists" || result.customerID != "cus_prior" {
		t.Fatalf("result = %+v", result)
	}
	got := logs.String()
	for _, want := range []string{"msg=stripe_customer_operation", "operation=ensure", "result=noop", "reason=binding_exists", "workspace_id=42", "customer_id=cus_prior"} {
		if !bytes.Contains([]byte(got), []byte(want)) {
			t.Fatalf("log missing %q: %s", want, got)
		}
	}
	for _, secret := range []string{"private@example.test", "Private Name"} {
		if bytes.Contains([]byte(got), []byte(secret)) {
			t.Fatalf("log leaked %q: %s", secret, got)
		}
	}
}

func TestProvisionerCreatesCustomerAndUpsertsFirstTime(t *testing.T) {
	gw := &fakeCustomerGateway{returnID: "cus_fresh"}
	repo := &fakeBillingRepo{}
	p := NewStripeCustomerProvisioner(gw, repo, log.NewStdLogger(io.Discard))

	if err := p.Ensure(context.Background(), 77, "b@c.com", "Bob", "enterprise"); err != nil {
		t.Fatalf("Ensure err = %v", err)
	}
	if len(gw.calls) != 1 {
		t.Fatalf("expected exactly 1 gateway call, got %d", len(gw.calls))
	}
	if gw.calls[0].WorkspaceID != 77 || gw.calls[0].Email != "b@c.com" || gw.calls[0].Kind != "enterprise" {
		t.Fatalf("gateway input mismatch: %+v", gw.calls[0])
	}
	if gw.calls[0].IdempotencyKey != "platform-customer-ws_25" {
		t.Fatalf("idempotency key = %q", gw.calls[0].IdempotencyKey)
	}
	if len(repo.upserts) != 1 || repo.upserts[0].StripeCustomerID != "cus_fresh" {
		t.Fatalf("upsert mismatch: %+v", repo.upserts)
	}
	if len(repo.nameSyncs) != 1 || repo.nameSyncs[0].WorkspaceName != "Bob" || repo.nameSyncs[0].Version != StripeCustomerProfileVersion {
		t.Fatalf("name sync mismatch: %+v", repo.nameSyncs)
	}
}

func TestProvisionerEnsureResultAndLogReportProducedOnlyAfterPersistence(t *testing.T) {
	var logs bytes.Buffer
	gw := &fakeCustomerGateway{returnID: "cus_fresh"}
	repo := &fakeBillingRepo{}
	p := NewStripeCustomerProvisioner(gw, repo, log.NewStdLogger(&logs))

	result, err := p.ensureWithResult(context.Background(), 77, "private@example.test", "Private Name", "enterprise")
	if err != nil {
		t.Fatal(err)
	}
	if result.result != "produced" || result.reason != "customer_created" || result.customerID != "cus_fresh" {
		t.Fatalf("result = %+v", result)
	}
	got := logs.String()
	for _, want := range []string{"operation=ensure", "result=produced", "reason=customer_created", "customer_id=cus_fresh", "profile_version=2"} {
		if !bytes.Contains([]byte(got), []byte(want)) {
			t.Fatalf("log missing %q: %s", want, got)
		}
	}
	for _, secret := range []string{"private@example.test", "Private Name"} {
		if bytes.Contains([]byte(got), []byte(secret)) {
			t.Fatalf("log leaked %q: %s", secret, got)
		}
	}
}

func TestStripeCustomerDisplayNameUsesWorkspaceLabelAndEncodedID(t *testing.T) {
	got := StripeCustomerDisplayName(1_000_000_000, "  Acme  ", "enterprise")
	if got != "Acme (ws_gjdgxs)" {
		t.Fatalf("display name = %q", got)
	}
}

func TestStripeCustomerDisplayNameUsesEnglishPersonalWorkspaceLabel(t *testing.T) {
	got := StripeCustomerDisplayName(1_000_000_000, "个人空间", "personal")
	if got != "Personal Workspace (ws_gjdgxs)" {
		t.Fatalf("display name = %q", got)
	}
}

func TestProvisionerSyncProfileUpdatesBoundCustomerAndPersistsState(t *testing.T) {
	gw := &fakeCustomerGateway{}
	repo := &fakeBillingRepo{existing: &PaymentMethod{WorkspaceID: 42, StripeCustomerID: "cus_42"}}
	p := NewStripeCustomerProvisioner(gw, repo, log.NewStdLogger(io.Discard))

	if err := p.SyncProfile(context.Background(), 42, " Acme ", "enterprise"); err != nil {
		t.Fatalf("SyncProfile err = %v", err)
	}

	if len(gw.updates) != 1 || gw.updates[0].CustomerID != "cus_42" || gw.updates[0].WorkspaceName != "Acme" || gw.updates[0].Kind != "enterprise" {
		t.Fatalf("updates = %+v", gw.updates)
	}
	if len(repo.nameSyncs) != 1 || repo.nameSyncs[0].WorkspaceName != "Acme" {
		t.Fatalf("name syncs = %+v", repo.nameSyncs)
	}
}

func TestProvisionerSyncProfileLeavesStateDirtyWhenStripeFails(t *testing.T) {
	gw := &fakeCustomerGateway{updateErr: errors.New("stripe unavailable")}
	repo := &fakeBillingRepo{existing: &PaymentMethod{WorkspaceID: 42, StripeCustomerID: "cus_42"}}
	p := NewStripeCustomerProvisioner(gw, repo, log.NewStdLogger(io.Discard))

	if err := p.SyncProfile(context.Background(), 42, "Acme", "enterprise"); !errors.Is(err, gw.updateErr) {
		t.Fatalf("SyncProfile err = %v, want %v", err, gw.updateErr)
	}

	if len(repo.nameSyncs) != 0 {
		t.Fatalf("failed Stripe update must remain retryable, syncs = %+v", repo.nameSyncs)
	}
}

func TestProvisionerSyncProfileResultAndLogDistinguishMissingBindingNoop(t *testing.T) {
	var logs bytes.Buffer
	p := NewStripeCustomerProvisioner(&fakeCustomerGateway{}, &fakeBillingRepo{}, log.NewStdLogger(&logs))

	result, err := p.syncProfileWithResult(context.Background(), 42, "Private Name", "enterprise")
	if err != nil {
		t.Fatal(err)
	}
	if result.result != "noop" || result.reason != "binding_missing" {
		t.Fatalf("result = %+v", result)
	}
	got := logs.String()
	for _, want := range []string{"operation=profile_sync", "result=noop", "reason=binding_missing", "workspace_id=42"} {
		if !bytes.Contains([]byte(got), []byte(want)) {
			t.Fatalf("log missing %q: %s", want, got)
		}
	}
	if bytes.Contains([]byte(got), []byte("Private Name")) {
		t.Fatalf("log leaked workspace name: %s", got)
	}
}

func TestProvisionerFailureLogHasStableOperationResultAndReason(t *testing.T) {
	var logs bytes.Buffer
	gw := &fakeCustomerGateway{returnErr: errors.New("stripe 500 with private payload")}
	p := NewStripeCustomerProvisioner(gw, &fakeBillingRepo{}, log.NewStdLogger(&logs))

	result, err := p.ensureWithResult(context.Background(), 5, "private@example.test", "Private Name", "personal")
	if err == nil {
		t.Fatal("expected error")
	}
	if result.result != "failed" || result.reason != "stripe_create_failed" {
		t.Fatalf("result = %+v", result)
	}
	got := logs.String()
	for _, want := range []string{"operation=ensure", "result=failed", "reason=stripe_create_failed", "workspace_id=5", "err="} {
		if !bytes.Contains([]byte(got), []byte(want)) {
			t.Fatalf("log missing %q: %s", want, got)
		}
	}
	for _, secret := range []string{"private@example.test", "Private Name"} {
		if bytes.Contains([]byte(got), []byte(secret)) {
			t.Fatalf("log leaked %q: %s", secret, got)
		}
	}
}

func TestProvisionerGatewayFailureIsObservable(t *testing.T) {
	gw := &fakeCustomerGateway{returnErr: errors.New("stripe 500")}
	repo := &fakeBillingRepo{}
	p := NewStripeCustomerProvisioner(gw, repo, log.NewStdLogger(io.Discard))

	if err := p.Ensure(context.Background(), 5, "c@d.com", "Carol", "personal"); !errors.Is(err, gw.returnErr) {
		t.Fatalf("Ensure err = %v, want %v", err, gw.returnErr)
	}
	if len(repo.upserts) != 0 {
		t.Fatalf("no upsert should happen when gateway fails; got %d", len(repo.upserts))
	}
}

func TestProvisionerEmptyCustomerIDIsNoOp(t *testing.T) {
	gw := &fakeCustomerGateway{returnID: "   "} // whitespace-only
	repo := &fakeBillingRepo{}
	p := NewStripeCustomerProvisioner(gw, repo, log.NewStdLogger(io.Discard))

	_ = p.Ensure(context.Background(), 5, "c@d.com", "Carol", "personal")
	if len(repo.upserts) != 0 {
		t.Fatalf("empty gateway response must not upsert; got %+v", repo.upserts)
	}
}

func TestProvisionerZeroWorkspaceIDIsNoOp(t *testing.T) {
	gw := &fakeCustomerGateway{returnID: "cus_x"}
	repo := &fakeBillingRepo{}
	p := NewStripeCustomerProvisioner(gw, repo, log.NewStdLogger(io.Discard))

	_ = p.Ensure(context.Background(), 0, "c@d.com", "Carol", "personal")
	if len(gw.calls) != 0 {
		t.Fatalf("workspace_id=0 must skip gateway; got %d calls", len(gw.calls))
	}
}
