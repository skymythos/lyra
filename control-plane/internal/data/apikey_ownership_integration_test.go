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
	if err := db.Exec(`INSERT INTO users (id,email,email_normalized,password_hash,name,role) VALUES (1,'a@example.test','a@example.test','x','A','admin'),(2,'b@example.test','b@example.test','x','B','member')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO platform_settings (id,creator_user_id,label) VALUES (1,1,'Test')`).Error; err != nil {
		t.Fatal(err)
	}
	insert := func(id int64) error {
		return db.Exec(`INSERT INTO api_keys (id,user_id,name,secret_hash,secret_prefix,status) VALUES (?,1,'default',?,'sk','active')`, id, fmt.Sprintf("hash-%d", id)).Error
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
		t.Fatalf("same user successes=%d, want 1", ok)
	}
	if err := db.Exec(`INSERT INTO api_keys (id,user_id,name,secret_hash,secret_prefix,status) VALUES (3,2,'default','hash-3','sk','disabled')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		_, created, _, err := ensureUserDefaultAPIKey(tx, 2, time.Now().UTC())
		if err != nil {
			return err
		}
		if created {
			t.Fatal("existing user key created a second key")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := db.Raw(`SELECT status FROM api_keys WHERE id=3`).Scan(&status).Error; err != nil || status != "disabled" {
		t.Fatalf("disabled key status=%q err=%v", status, err)
	}
	var columns int64
	if err := db.Raw(`SELECT count(*) FROM information_schema.columns WHERE table_schema=current_schema() AND column_name IN ('workspace_id','member_id','owner_user_id')`).Scan(&columns).Error; err != nil || columns != 0 {
		t.Fatalf("obsolete identity columns=%d err=%v", columns, err)
	}
	if err := db.Exec(`INSERT INTO platform_settings (id,creator_user_id,label) VALUES (2,2,'invalid')`).Error; err == nil {
		t.Fatal("allowed a second platform settings row")
	}
}
