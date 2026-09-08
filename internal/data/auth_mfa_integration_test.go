package data

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestMFAChallengeAndSessionAssurancePostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("PLATFORM_TEST_POSTGRES_DSN is required for PostgreSQL integration")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	userID, factorID := idcodec.New(), idcodec.New()
	now := time.Now().UTC()
	user := &User{
		ID: userID, Email: "mfa-integration-" + time.Now().Format("150405.000000") + "@example.com",
		EmailNormalized: "mfa-integration-" + time.Now().Format("150405.000000") + "@example.com",
		PasswordHash:    "hash", Name: "MFA Integration", Status: "active",
		Locale: "zh-CN", Timezone: "Asia/Shanghai", IsProfileComplete: true,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := db.WithContext(ctx).Create(user).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.WithContext(ctx).Where("user_id = ?", userID).Delete(&MFALoginChallenge{})
		db.WithContext(ctx).Where("user_id = ?", userID).Delete(&UserMFARecoveryCode{})
		db.WithContext(ctx).Where("user_id = ?", userID).Delete(&UserMFAFactor{})
		db.WithContext(ctx).Where("user_id = ?", userID).Delete(&Session{})
		db.WithContext(ctx).Where("id = ?", userID).Delete(&User{})
	})

	if err := db.WithContext(ctx).Create(&UserMFAFactor{
		ID: factorID, UserID: userID, FactorType: "totp", Status: "active",
		SecretCiphertext: "mfa:v1:test", CreatedAt: now, UpdatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	recovery := "abcd-ef01-2345-6789-abcd"
	recoveryHash := crypto.HashSHA256(recovery)
	if err := db.WithContext(ctx).Create(&UserMFARecoveryCode{
		ID: idcodec.New(), FactorID: factorID, UserID: userID,
		CodeHash: recoveryHash, CreatedAt: now,
	}).Error; err != nil {
		t.Fatal(err)
	}

	data := &Data{primary: db}
	sessions := &sessionRepo{data: data}
	if err := sessions.CreateRoot(ctx, &biz.SessionRecord{
		ID: idcodec.New(), UserID: userID, RefreshTokenHash: crypto.HashSHA256("unassured"),
		ExpiresAt: now.Add(time.Hour), CreatedAt: now,
	}); err == nil {
		t.Fatal("database accepted a non-MFA session for an active MFA user")
	}

	mfa := NewMFARepo(data, log.DefaultLogger)
	firstHash := crypto.HashSHA256("mfa_first")
	if err := mfa.CreateLoginChallenge(ctx, biz.MFAChallenge{
		TokenHash: firstHash, UserID: userID, ExpiresAt: now.Add(time.Minute), CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	secondHash := crypto.HashSHA256("mfa_second")
	if err := mfa.CreateLoginChallenge(ctx, biz.MFAChallenge{
		TokenHash: secondHash, UserID: userID, ExpiresAt: now.Add(time.Minute), CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	type completion struct {
		ok  bool
		err error
	}
	results := make(chan completion, 2)
	var wg sync.WaitGroup
	for i, challengeHash := range []string{firstHash, secondHash} {
		wg.Add(1)
		go func(index int, hash string) {
			defer wg.Done()
			ok, completeErr := mfa.CompleteLogin(ctx, hash, nil, recoveryHash, &biz.SessionRecord{
				ID: idcodec.New(), UserID: userID,
				RefreshTokenHash: crypto.HashSHA256("assured-" + string(rune('0'+index))),
				MFAAuthenticated: true, ExpiresAt: now.Add(time.Hour), CreatedAt: now,
			})
			results <- completion{ok: ok, err: completeErr}
		}(i, challengeHash)
	}
	wg.Wait()
	close(results)
	successes := 0
	for result := range results {
		if result.err != nil {
			t.Fatalf("concurrent CompleteLogin() error = %v", result.err)
		}
		if result.ok {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent recovery successes = %d, want 1", successes)
	}

	// Password changes atomically invalidate outstanding challenges and revoke
	// every Session. A challenge prepared before password_changed_at cannot be
	// inserted later, even after the password transaction has committed.
	preChangeChallenge := crypto.HashSHA256("pre-change-challenge")
	preChangeCreatedAt := time.Now().UTC()
	if err := mfa.CreateLoginChallenge(ctx, biz.MFAChallenge{
		TokenHash: preChangeChallenge, UserID: userID,
		ExpiresAt: preChangeCreatedAt.Add(time.Minute), CreatedAt: preChangeCreatedAt,
	}); err != nil {
		t.Fatal(err)
	}
	auth := NewAuthRepo(data, log.DefaultLogger)
	if err := auth.UpdatePasswordHash(ctx, userID, "changed-hash"); err != nil {
		t.Fatal(err)
	}
	var activeChallenges int64
	if err := db.WithContext(ctx).Model(&MFALoginChallenge{}).
		Where("user_id = ? AND consumed_at IS NULL", userID).Count(&activeChallenges).Error; err != nil {
		t.Fatal(err)
	}
	if activeChallenges != 0 {
		t.Fatalf("active challenges after password change = %d, want 0", activeChallenges)
	}
	var activeSessions int64
	if err := db.WithContext(ctx).Model(&Session{}).
		Where("user_id = ? AND revoked_at IS NULL", userID).Count(&activeSessions).Error; err != nil {
		t.Fatal(err)
	}
	if activeSessions != 0 {
		t.Fatalf("active sessions after password change = %d, want 0", activeSessions)
	}
	if err := mfa.CreateLoginChallenge(ctx, biz.MFAChallenge{
		TokenHash: crypto.HashSHA256("stale-first-factor"), UserID: userID,
		ExpiresAt: time.Now().Add(time.Minute), CreatedAt: preChangeCreatedAt,
	}); err == nil {
		t.Fatal("challenge created from a first factor predating password change")
	}

	// Hold the same user lock while revoking a Session and race a refresh
	// rotation. Rotation must wait, observe the revoked parent, and fail its CAS
	// without creating a replacement Session.
	parentID := idcodec.New()
	if err := sessions.CreateRoot(ctx, &biz.SessionRecord{
		ID: parentID, UserID: userID, RefreshTokenHash: crypto.HashSHA256("refresh-parent"),
		MFAAuthenticated: true, ExpiresAt: now.Add(time.Hour), CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	lockTx := db.WithContext(ctx).Begin()
	if lockTx.Error != nil {
		t.Fatal(lockTx.Error)
	}
	if err := lockAuthUserTx(lockTx, userID); err != nil {
		_ = lockTx.Rollback()
		t.Fatal(err)
	}
	rotateResult := make(chan completion, 1)
	go func() {
		rotated, rotateErr := sessions.Rotate(ctx, parentID, &biz.SessionRecord{
			ID: idcodec.New(), UserID: userID, RefreshTokenHash: crypto.HashSHA256("refresh-replacement"),
			MFAAuthenticated: true, ExpiresAt: now.Add(time.Hour), CreatedAt: time.Now().UTC(),
		})
		rotateResult <- completion{ok: rotated, err: rotateErr}
	}()
	select {
	case result := <-rotateResult:
		_ = lockTx.Rollback()
		t.Fatalf("refresh rotation bypassed held user lock: ok=%v err=%v", result.ok, result.err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := revokeAllSessionsTx(lockTx, userID, time.Now().UTC()); err != nil {
		_ = lockTx.Rollback()
		t.Fatal(err)
	}
	if err := lockTx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-rotateResult:
		if result.err != nil {
			t.Fatalf("refresh rotation after revoke returned error: %v", result.err)
		}
		if result.ok {
			t.Fatal("refresh rotation succeeded after concurrent revoke")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("refresh rotation did not resume after user lock release")
	}
}
