package biz

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
)

// PrivacyExport is the biz view of a privacy_exports row (§11).
type PrivacyExport struct {
	ID                int64
	WorkspaceID       int64
	UserID            int64
	Type              string
	Status            string
	FilePath          string
	SHA256            string
	SizeBytes         int64
	DownloadExpiresAt *time.Time
	RequestedAt       time.Time
	ReadyAt           *time.Time
}

// PrivacyRepo persists privacy exports (§11).
type PrivacyRepo interface {
	List(ctx context.Context, workspaceID, userID int64, since time.Time) ([]*PrivacyExport, error)
	Get(ctx context.Context, exportID, userID int64) (*PrivacyExport, error)
	Create(ctx context.Context, e *PrivacyExport) error
	MarkReady(ctx context.Context, id int64, filePath, sha string, size int64) error
	CountByTypeSince(ctx context.Context, workspaceID int64, typ string, since time.Time) (int64, error)
	// StaleGenerating returns exports stuck in 'generating' since before
	// `olderThan` — used by the export_worker reaper to fail requests that
	// crashed mid-generation.
	StaleGenerating(ctx context.Context, olderThan time.Time) ([]*PrivacyExport, error)
	// MarkFailed flips an export to failed with a short error reason.
	MarkFailed(ctx context.Context, id int64, reason string) error
}

// ExportPayloadRepo collects the raw data snapshots that go into an export
// (kept as a separate port so a worker can eventually replace the inline path).
type ExportPayloadRepo interface {
	AccountProfile(ctx context.Context, userID int64) (any, error)
	CallLogs(ctx context.Context, workspaceID int64, memberID *int64, limit int) (any, error)
	BillingRecords(ctx context.Context, workspaceID int64) (any, error)
}

// downloadURLTTL is the download-link validity (§11.3).
const downloadURLTTL = 15 * time.Minute

// exportDailyCap is the per-type 24h creation cap (§11.2).
const exportDailyCap = 3

// PrivacyUsecase serves the export surface (§11).
type PrivacyUsecase struct {
	repo    PrivacyRepo
	payload ExportPayloadRepo
	ws      *WorkspaceUsecase
	dir     string
	secret  string
	log     *log.Helper
}

// NewPrivacyUsecase constructs the usecase.
func NewPrivacyUsecase(repo PrivacyRepo, payload ExportPayloadRepo, ws *WorkspaceUsecase, dir, secret string, logger log.Logger) *PrivacyUsecase {
	if dir == "" {
		dir = "./var/privacy-exports"
	}
	if secret == "" {
		secret = "privacy-export-hmac-key-change-me"
	}
	return &PrivacyUsecase{repo: repo, payload: payload, ws: ws, dir: dir, secret: secret, log: log.NewHelper(logger)}
}

// List returns the 30-day window of exports (§11.1).
func (uc *PrivacyUsecase) List(ctx context.Context, userID, workspaceID int64) ([]*PrivacyExport, error) {
	if _, err := uc.ws.AssertMember(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	return uc.repo.List(ctx, workspaceID, userID, time.Now().AddDate(0, 0, -30))
}

// Create writes an export request and produces the payload inline (§11.2).
func (uc *PrivacyUsecase) Create(ctx context.Context, userID, workspaceID int64, typ string) (*PrivacyExport, error) {
	access, err := uc.ws.ResolveAccess(ctx, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	switch typ {
	case "account_profile", "call_logs", "billing_records":
	default:
		return nil, apierr.New(apierr.ExportTypeUnsupported, "unsupported export type")
	}
	if access.Role == RoleMember && typ == "billing_records" {
		return nil, apierr.New(apierr.PermissionDenied, "members cannot export workspace billing records")
	}
	count, err := uc.repo.CountByTypeSince(ctx, workspaceID, typ, time.Now().Add(-24*time.Hour))
	if err != nil {
		return nil, err
	}
	if count >= exportDailyCap {
		return nil, apierr.New(apierr.ExportLimitReached, "24h export limit reached")
	}

	exp := &PrivacyExport{
		ID:          newID(),
		WorkspaceID: workspaceID,
		UserID:      userID,
		Type:        typ,
		Status:      "generating",
		RequestedAt: time.Now(),
	}
	if err := uc.repo.Create(ctx, exp); err != nil {
		return nil, err
	}

	// Generate the payload inline. This keeps the API contract stable when a
	// background worker is introduced later; the caller sees status=ready.
	if err := os.MkdirAll(uc.dir, 0o755); err != nil {
		return nil, apierr.New(apierr.InternalError, "prepare export dir").WithCause(err)
	}
	var payload any
	switch typ {
	case "account_profile":
		payload, err = uc.payload.AccountProfile(ctx, userID)
	case "call_logs":
		payload, err = uc.payload.CallLogs(ctx, workspaceID, memberScope(access), 1000)
	case "billing_records":
		payload, err = uc.payload.BillingRecords(ctx, workspaceID)
	}
	if err != nil {
		return nil, err
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, apierr.New(apierr.InternalError, "marshal export").WithCause(err)
	}
	filename := filepath.Join(uc.dir, exportFilename(exp))
	if err := os.WriteFile(filename, raw, 0o600); err != nil {
		return nil, apierr.New(apierr.InternalError, "write export").WithCause(err)
	}
	sha := crypto.HashSHA256(string(raw))
	if err := uc.repo.MarkReady(ctx, exp.ID, filename, sha, int64(len(raw))); err != nil {
		return nil, err
	}
	return uc.repo.Get(ctx, exp.ID, userID)
}

// DownloadURL returns a signed one-shot URL for the export (§11.3).
type DownloadURL struct {
	URL       string
	ExpiresAt time.Time
	SHA256    string
}

// DownloadURL builds a signed link (§11.3). The service composes the final URL
// (host + path) around the returned tail parameters.
func (uc *PrivacyUsecase) DownloadURL(ctx context.Context, userID, workspaceID, exportID int64) (*DownloadURL, error) {
	if _, err := uc.ws.AssertMember(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	exp, err := uc.repo.Get(ctx, exportID, userID)
	if err != nil {
		return nil, err
	}
	if exp == nil || exp.WorkspaceID != workspaceID {
		return nil, apierr.New(apierr.ResourceNotFound, "export not found")
	}
	if exp.Status != "ready" {
		return nil, apierr.New(apierr.Conflict, "export not ready").
			WithDetails(map[string]any{"status": exp.Status})
	}
	expires := time.Now().Add(downloadURLTTL)
	sig := uc.sign(userID, exportID, expires.Unix())
	return &DownloadURL{
		URL: "/api/v1/privacy/export/download?export_id=" +
			itoa(exportID) + "&exp=" + itoa(expires.Unix()) +
			"&uid=" + itoa(userID) + "&u=" + sig,
		ExpiresAt: expires,
		SHA256:    exp.SHA256,
	}, nil
}

// VerifyDownload validates the signed URL parameters and returns the export
// row if the signature is valid and unexpired.
func (uc *PrivacyUsecase) VerifyDownload(ctx context.Context, userID, exportID, exp int64, sig string) (*PrivacyExport, error) {
	if time.Now().Unix() >= exp {
		return nil, apierr.New(apierr.InviteTokenInvalid, "download link expired")
	}
	want := uc.sign(userID, exportID, exp)
	if !hmacEqual(want, sig) {
		return nil, apierr.New(apierr.InviteTokenInvalid, "download signature invalid")
	}
	row, err := uc.repo.Get(ctx, exportID, userID)
	if err != nil {
		return nil, err
	}
	if row == nil || row.Status != "ready" {
		return nil, apierr.New(apierr.ResourceNotFound, "export unavailable")
	}
	return row, nil
}

func (uc *PrivacyUsecase) sign(userID, exportID, exp int64) string {
	msg := itoa(userID) + ":" + itoa(exportID) + ":" + itoa(exp)
	return crypto.HashSHA256WithSalt(msg, uc.secret)
}

func exportFilename(e *PrivacyExport) string {
	return "exp_" + itoa(e.ID) + "_" + e.Type + ".json"
}

func itoa(v int64) string {
	// avoid strconv import; simple base10.
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	buf := [20]byte{}
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func hmacEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := 0; i < len(a); i++ {
		v |= a[i] ^ b[i]
	}
	return v == 0
}
