package data

import (
	"context"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"testing"
	"time"
)

// Redis owns the one-use authorization transaction, so a new process can finish a valid callback.
func TestIntegrationOIDCTransactionSurvivesRepositoryRestartAndExpires(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	first := &integrationRepo{data: &Data{rdb: client}}
	if err := first.PutOIDCState(context.Background(), "state", []byte("opaque-transaction")); err != nil {
		t.Fatal(err)
	}
	second := &integrationRepo{data: &Data{rdb: client}}
	value, err := second.TakeOIDCState(context.Background(), "state")
	if err != nil || string(value) != "opaque-transaction" {
		t.Fatalf("restart lost authorization transaction: %v", err)
	}
	if _, err = first.TakeOIDCState(context.Background(), "state"); err == nil {
		t.Fatal("authorization transaction replay accepted")
	}
	if err = first.PutOIDCState(context.Background(), "expired", []byte("transaction")); err != nil {
		t.Fatal(err)
	}
	server.FastForward(6 * time.Minute)
	if _, err = second.TakeOIDCState(context.Background(), "expired"); err == nil {
		t.Fatal("expired transaction accepted")
	}
}
