package data

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type integrationTestCache struct{ fail atomic.Bool }

func (c *integrationTestCache) HydrateBySecretHash(context.Context, string) (int64, bool, error) {
	if c.fail.Load() {
		return 0, false, errors.New("injected Redis failure")
	}
	return 1, true, nil
}

func testPostgresDSN(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../../.local/lyra-test/postgres-dsn")
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	dsn := strings.TrimSpace(string(data))
	if dsn == "" {
		t.Fatal("empty database connection file")
	}
	return dsn
}

func integrationTestRepo(t *testing.T) (*integrationRepo, *integrationTestCache) {
	t.Helper()
	dsn := testPostgresDSN(t)
	if dsn == "" {
		t.Skip("isolated database file .local/lyra-test/postgres-dsn is required")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("platform_integration_%d", time.Now().UnixNano())
	if err = admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error
		if sql, err := admin.DB(); err == nil {
			_ = sql.Close()
		}
	})
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	query.Set("options", "-c search_path="+schema)
	parsed.RawQuery = query.Encode()
	db, err := gorm.Open(postgres.Open(parsed.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sql, err := db.DB(); err == nil {
			_ = sql.Close()
		}
	})
	schemaSQL, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Exec(string(schemaSQL)).Error; err != nil {
		t.Fatal(err)
	}
	cache := &integrationTestCache{}
	return &integrationRepo{data: &Data{primary: db}, cache: cache}, cache
}
func managedInput(subject string) biz.ManagedMemberInput {
	return biz.ManagedMemberInput{ExternalID: subject, Issuer: "https://identity.example.test/oidc", Subject: subject, Email: subject + "@example.test", Name: subject, Role: biz.RoleAdmin, AccessStatus: biz.AccessActive}
}

// A failed propagation must preserve the committed member/default key so a lost response can be retried.
func TestIntegrationEnsureRecoversPropagationAndConcurrentDeliveryPostgres(t *testing.T) {
	repo, cache := integrationTestRepo(t)
	ctx := context.Background()
	input := managedInput("admin")
	member := input
	member.Role = biz.RoleMember
	if _, err := repo.EnsureMember(ctx, "install", member); err == nil {
		t.Fatal("member initialized empty platform")
	}
	cache.fail.Store(true)
	if _, err := repo.EnsureMember(ctx, "install", input); !errors.Is(err, biz.ErrIntegrationUnavailable) {
		t.Fatalf("propagation error: %v", err)
	}
	cache.fail.Store(false)
	first, err := repo.EnsureMember(ctx, "install", input)
	if err != nil {
		t.Fatal(err)
	}
	var user User
	if err = repo.data.primary.Take(&user, first.UserID).Error; err != nil || user.PasswordHash != "" {
		t.Fatalf("managed user: %v, has password=%v", err, user.PasswordHash != "")
	}
	assertConcurrentIntegrationDelivery(t, repo, input.ExternalID)
	other := input
	other.Subject = "another"
	other.ExternalID = "another"
	if _, err = repo.EnsureMember(ctx, "install", other); err == nil {
		t.Fatal("email collision silently adopted a local account")
	}
	if _, err = repo.GetMember(ctx, "another-install", "admin"); err == nil {
		t.Fatal("installation boundary bypass")
	}
	var count int64
	if err = repo.data.primary.Model(&APIKey{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("default keys=%d err=%v", count, err)
	}
}

func assertConcurrentIntegrationDelivery(t *testing.T, repo *integrationRepo, externalID string) {
	t.Helper()
	keys := make(chan *biz.ManagedCredential, 8)
	errs := make(chan error, 8)
	var workers sync.WaitGroup
	for i := 0; i < 8; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			key, err := repo.EnsureCredential(context.Background(), "install", externalID)
			if err != nil {
				errs <- err
				return
			}
			keys <- key
		}()
	}
	workers.Wait()
	close(keys)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	var previous *biz.ManagedCredential
	for key := range keys {
		if previous != nil && *key != *previous {
			t.Fatal("ensure rotated or duplicated the default key")
		}
		previous = key
	}
	if previous == nil {
		t.Fatal("no credentials delivered")
	}
}

func TestIntegrationPlatformKeyUsesSeparateProjectAndRetriesPostgres(t *testing.T) {
	repo, _ := integrationTestRepo(t)
	ctx := context.Background()
	if _, err := repo.EnsurePlatformCredential(ctx, "install"); err == nil {
		t.Fatal("project provisioned without managed admin")
	}
	in := managedInput("admin")
	if _, err := repo.EnsureMember(ctx, "install", in); err != nil {
		t.Fatal(err)
	}
	personal, err := repo.EnsureCredential(ctx, "install", "admin")
	if err != nil {
		t.Fatal(err)
	}
	project, err := repo.EnsurePlatformCredential(ctx, "install")
	if err != nil {
		t.Fatal(err)
	}
	again, err := repo.EnsurePlatformCredential(ctx, "install")
	if err != nil || *project != *again {
		t.Fatalf("project ensure changed credential: %v", err)
	}
	if project.APIKey == personal.APIKey || project.KeyID == personal.KeyID {
		t.Fatal("personal key became a shared platform credential")
	}
	id, _ := strconv.ParseInt(project.KeyID, 10, 64)
	var key APIKey
	if err = repo.data.primary.Take(&key, id).Error; err != nil || key.ScopeType != biz.APIKeyScopeProject {
		t.Fatalf("platform key scope=%s err=%v", key.ScopeType, err)
	}
}

func TestIntegrationSuspensionRevokesSessionAndPreservesManualDisabledKeyPostgres(t *testing.T) {
	repo, cache := integrationTestRepo(t)
	ctx := context.Background()
	in := managedInput("admin")
	member, err := repo.EnsureMember(ctx, "install", in)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	session := Session{ID: 123, UserID: member.UserID, RefreshTokenHash: "test-refresh-hash", ExpiresAt: now.Add(time.Hour), CreatedAt: now}
	if err = repo.data.primary.Create(&session).Error; err != nil {
		t.Fatal(err)
	}
	cache.fail.Store(true)
	in.AccessStatus = biz.AccessSuspended
	if _, err = repo.EnsureMember(ctx, "install", in); !errors.Is(err, biz.ErrIntegrationUnavailable) {
		t.Fatalf("Redis failure hidden: %v", err)
	}
	if err = repo.data.primary.Take(&session, session.ID).Error; err != nil || session.RevokedAt == nil {
		t.Fatalf("session not revoked: %v", err)
	}
	if _, err = repo.EnsureCredential(ctx, "install", "admin"); err == nil {
		t.Fatal("suspended member received credential")
	}
	cache.fail.Store(false)
	if _, err = repo.EnsureMember(ctx, "install", in); err != nil {
		t.Fatal(err)
	}
	in.AccessStatus = biz.AccessActive
	if _, err = repo.EnsureMember(ctx, "install", in); err != nil {
		t.Fatal(err)
	}
	if _, err = repo.EnsureCredential(ctx, "install", "admin"); err != nil {
		t.Fatal(err)
	}
	if err = repo.data.primary.Model(&APIKey{}).Where("scope_type = 'user'").Update("status", biz.APIKeyDisabled).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = repo.EnsureMember(ctx, "install", in); err != nil {
		t.Fatal(err)
	}
	if _, err = repo.EnsureCredential(ctx, "install", "admin"); err == nil {
		t.Fatal("ensure reactivated a manually disabled credential")
	}
}
