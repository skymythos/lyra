//go:build integration

package data

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestAPIKeyOwnershipSchemaAndUniquenessPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("PLATFORM_TEST_POSTGRES_DSN is required")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("apikey_ownership_%d", time.Now().UnixNano())
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error })
	db, err := gorm.Open(postgres.Open(withSearchPath(t, dsn, schema)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(sql)).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(sql)).Error; err != nil {
		t.Fatalf("schema is not reentrant: %v", err)
	}
	for _, q := range []string{
		`INSERT INTO users (id,email,email_normalized,password_hash,name) VALUES (1,'a@example.test','a@example.test','x','A'),(2,'b@example.test','b@example.test','x','B')`,
		`INSERT INTO workspaces (id,type,label,owner_user_id) VALUES (10,'personal','one',1),(20,'personal','two',2)`,
		`INSERT INTO workspace_members (id,workspace_id,user_id,email,role,status) VALUES (101,10,1,'a@example.test','owner','active'),(201,20,2,'b@example.test','owner','active')`,
	} {
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	insert := func(id int64) error {
		return db.Exec(`INSERT INTO api_keys (id,workspace_id,member_id,owner_user_id,owner_kind,name,billing_type,secret_hash,secret_prefix,status) VALUES (?,10,101,1,'member','default','credit_balance',?,'sk','active')`, id, fmt.Sprintf("hash-%d", id)).Error
	}
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, id := range []int64{1, 2} {
		wg.Add(1)
		go func(id int64) { defer wg.Done(); errs <- insert(id) }(id)
	}
	wg.Wait()
	close(errs)
	ok := 0
	for err := range errs {
		if err == nil {
			ok++
		}
	}
	if ok != 1 {
		t.Fatalf("same member successes=%d, want 1", ok)
	}
	if err := db.Exec(`INSERT INTO api_keys (id,workspace_id,member_id,owner_user_id,owner_kind,name,billing_type,secret_hash,secret_prefix,status) VALUES (3,20,201,2,'member','default','credit_balance','hash-3','sk','active')`).Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{4, 5} {
		if err := db.Exec(`INSERT INTO api_keys (id,workspace_id,member_id,owner_user_id,owner_kind,name,billing_type,secret_hash,secret_prefix,status) VALUES (?,10,NULL,NULL,'workspace','service','credit_balance',?,'sk','active')`, id, fmt.Sprintf("hash-%d", id)).Error; err != nil {
			t.Fatal(err)
		}
	}
	var n int64
	if err := db.Raw(`SELECT count(*) FROM api_keys WHERE owner_kind='workspace' AND member_id IS NULL AND owner_user_id IS NULL`).Scan(&n).Error; err != nil || n != 2 {
		t.Fatalf("service keys=%d err=%v", n, err)
	}
	if err := db.Exec(`INSERT INTO workspace_members (id,workspace_id,user_id,email,role,status) VALUES (102,10,1,'legacy@example.test','member','active')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO api_keys (id,workspace_id,member_id,owner_user_id,owner_kind,name,billing_type,secret_hash,secret_prefix,status) VALUES (6,10,102,1,'member','legacy','credit_balance','hash-6','sk','disabled')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		_, created, _, err := ensureMemberDefaultAPIKey(tx, 10, 102, 1, time.Now().UTC())
		if err != nil {
			return err
		}
		if created {
			t.Fatal("existing non-default member key created a default key")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var disabled string
	if err := db.Raw(`SELECT status FROM api_keys WHERE id=6`).Scan(&disabled).Error; err != nil || disabled != "disabled" {
		t.Fatalf("legacy key status=%q err=%v", disabled, err)
	}
}
