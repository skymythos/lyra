//go:build integration

package data

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func TestLoginDevicePersistencePostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Fatal("PLATFORM_TEST_POSTGRES_DSN is required")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("login_devices_%d", time.Now().UnixNano())
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error })

	db, err := gorm.Open(postgres.Open(loginDevicesSearchPathDSN(t, dsn, schema)), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`
CREATE TABLE sessions (
  id bigint PRIMARY KEY,
  user_id bigint NOT NULL,
  refresh_token_hash varchar(64) NOT NULL UNIQUE,
  parent_token_hash varchar(64),
  device_info varchar(512),
  expires_at timestamptz NOT NULL,
  revoked_at timestamptz,
  reused_at timestamptz,
  created_at timestamptz NOT NULL
)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`
ALTER TABLE sessions ADD COLUMN device_key_hash varchar(64);
CREATE TABLE user_login_devices (
  id bigint PRIMARY KEY,
  user_id bigint NOT NULL,
  device_key_hash varchar(64) NOT NULL,
  user_agent varchar(512) NOT NULL DEFAULT '',
  client_ip inet,
  first_login_at timestamptz NOT NULL,
  last_login_at timestamptz NOT NULL,
  UNIQUE (user_id, device_key_hash)
)`).Error; err != nil {
		t.Fatal(err)
	}

	repo := &sessionRepo{data: &Data{primary: db}}
	ctx := context.Background()
	base := time.Now().UTC().Add(-time.Hour)
	var newest *biz.SessionRecord
	for i := 0; i < 6; i++ {
		session := &biz.SessionRecord{
			ID: int64(100 + i), UserID: 7, RefreshTokenHash: fmt.Sprintf("refresh-%d", i),
			DeviceInfo: fmt.Sprintf("Browser %d", i), DeviceKeyHash: fmt.Sprintf("device-%d", i),
			ClientIP:  fmt.Sprintf("203.0.113.%d", i+1),
			ExpiresAt: base.Add(24 * time.Hour), CreatedAt: base.Add(time.Duration(i) * time.Minute),
		}
		if err := repo.CreateRoot(ctx, session); err != nil {
			t.Fatal(err)
		}
		newest = session
	}

	devices, err := repo.ListRecentLoginDevices(ctx, 7, biz.RecentLoginDeviceLimit)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 5 || devices[0].DeviceKeyHash != "device-5" || devices[4].DeviceKeyHash != "device-1" {
		t.Fatalf("latest devices = %#v", devices)
	}

	relogin := &biz.SessionRecord{
		ID: 200, UserID: 7, RefreshTokenHash: "refresh-relogin",
		DeviceInfo: "Updated Browser", DeviceKeyHash: newest.DeviceKeyHash, ClientIP: "2001:db8::8",
		ExpiresAt: base.Add(24 * time.Hour), CreatedAt: base.Add(10 * time.Minute),
	}
	if err := repo.CreateRoot(ctx, relogin); err != nil {
		t.Fatal(err)
	}
	devices, err = repo.ListRecentLoginDevices(ctx, 7, biz.RecentLoginDeviceLimit)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 5 || devices[0].UserAgent != "Updated Browser" || devices[0].ClientIP != "2001:db8::8" {
		t.Fatalf("relogin device = %#v", devices)
	}
	lastLoginAt := devices[0].LastLoginAt

	replacement := &biz.SessionRecord{
		ID: 201, UserID: 7, RefreshTokenHash: "refresh-rotated",
		ParentTokenHash: relogin.RefreshTokenHash, DeviceKeyHash: relogin.DeviceKeyHash,
		ExpiresAt: relogin.ExpiresAt, CreatedAt: base.Add(20 * time.Minute),
	}
	rotated, err := repo.Rotate(ctx, relogin.ID, replacement)
	if err != nil || !rotated {
		t.Fatalf("Rotate() = (%v, %v)", rotated, err)
	}
	devices, err = repo.ListRecentLoginDevices(ctx, 7, biz.RecentLoginDeviceLimit)
	if err != nil {
		t.Fatal(err)
	}
	if !devices[0].LastLoginAt.Equal(lastLoginAt) {
		t.Fatalf("refresh changed last_login_at: got %s want %s", devices[0].LastLoginAt, lastLoginAt)
	}
}

func loginDevicesSearchPathDSN(t *testing.T, dsn, schema string) string {
	t.Helper()
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	query.Set("options", "-c search_path="+schema)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}
