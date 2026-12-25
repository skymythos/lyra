package data

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/redis/go-redis/v9"
)

const (
	contentRequestID = "11111111-1111-4111-8111-111111111111"
	contentParentID  = "22222222-2222-4222-8222-222222222222"
	contentExecution = "execution-1"
)

func contentFixture(keyID int64, output string) string {
	return fmt.Sprintf(`{"api_key_id":%d,"execution_id":"%s","parent_request_id":"%s","request_id":"%s","model":"model-a","role":"synthesizer","request":{"messages":[{"role":"user","content":"hello"}],"large":9007199254740993},"output":%q,"redacted":false,"original_request":{"amount":9007199254740999},"candidates":[{"request_id":"panel-1","model":"model-b","output":"candidate"}]}`, keyID, contentExecution, contentParentID, contentRequestID, output)
}

func contentKey(keyID int64) string {
	return fmt.Sprintf("lyra:content:v1:%d:%s:%s", keyID, contentExecution, contentRequestID)
}

func newContentTestRepo(t *testing.T) (*logsRepo, sqlmock.Sqlmock, *miniredis.Miniredis) {
	t.Helper()
	repo, mock := newMockLogsRepo(t)
	r := repo.(*logsRepo)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), ContextTimeoutEnabled: true, MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	r.data.lyraContentRedis = client
	r.data.lyraContentCaptureTTLSeconds = 60
	return r, mock, server
}

func expectContentDetail(mock sqlmock.Sqlmock, scope biz.UserScope, keyID *int64, rowKey int64, execution, parent any) {
	args := []driver.Value{contentRequestID}
	query := `SELECT .* FROM usage_records AS ur.*ur.request_id = \$1`
	if !scope.AllUsers {
		query += `.*ur.user_id = \$2`
		args = append(args, scope.ActorUserID)
	}
	if keyID != nil {
		query += `.*ur.api_key_id = \$[0-9]+`
		args = append(args, *keyID)
	}
	args = append(args, 1)
	mock.ExpectQuery(query).WithArgs(args...).WillReturnRows(sqlmock.NewRows([]string{
		"request_id", "ts", "user_id", "api_key_id", "model", "lyra_execution_id", "lyra_parent_request_id",
		"billing_breakdown", "cost_usd", "ok", "upstream_request_id",
	}).AddRow(contentRequestID, time.Now(), int64(7), rowKey, "model-a", execution, parent,
		`{"currency":"USD","items":[]}`, "0.00012", true, "upstream-1"))
}

func setContent(t *testing.T, server *miniredis.Miniredis, key, body string, ttl time.Duration) {
	t.Helper()
	if err := server.Set(key, body); err != nil {
		t.Fatal(err)
	}
	if ttl > 0 {
		server.SetTTL(key, ttl)
	}
}

func TestLyraContentDetailUsesAuthorizedDatabaseKey(t *testing.T) {
	repo, mock, server := newContentTestRepo(t)
	setContent(t, server, contentKey(13), contentFixture(13, "first"), 30*time.Second)
	setContent(t, server, contentKey(14), contentFixture(14, "second"), 40*time.Second)
	before := time.Now()
	for _, tc := range []struct {
		scope biz.UserScope
		keyID int64
		want  string
	}{
		{biz.UserScope{ActorUserID: 7, Role: biz.RoleMember}, 13, "first"},
		{biz.UserScope{ActorUserID: 7, Role: biz.RoleMember}, 14, "second"},
		{biz.UserScope{ActorUserID: 99, Role: biz.RoleAdmin, AllUsers: true}, 13, "first"},
	} {
		expectContentDetail(mock, tc.scope, &tc.keyID, tc.keyID, contentExecution, contentParentID)
		detail, err := repo.Detail(context.Background(), tc.scope, contentRequestID, &tc.keyID)
		if err != nil || detail == nil || detail.LyraContent == nil {
			t.Fatalf("key=%d detail=%+v error=%v", tc.keyID, detail, err)
		}
		content := detail.LyraContent
		if content.Output != tc.want || content.Redacted || !strings.Contains(content.RequestJSON, `9007199254740993`) ||
			content.OriginalRequestJSON == nil || !strings.Contains(*content.OriginalRequestJSON, `9007199254740999`) ||
			content.Candidates == nil || len(*content.Candidates) != 1 || (*content.Candidates)[0].Output != "candidate" {
			t.Fatalf("key=%d content=%+v", tc.keyID, content)
		}
		expiresAt, err := time.Parse(time.RFC3339Nano, content.ExpiresAt)
		if err != nil || expiresAt.Before(before.Add(29*time.Second)) || expiresAt.After(time.Now().Add(40*time.Second)) {
			t.Fatalf("invalid expiry %q: %v", content.ExpiresAt, err)
		}
		if detail.Billing == nil || detail.CostUSD != "0.00012" || detail.UpstreamRequestID != "upstream-1" {
			t.Fatalf("other detail fields changed: %+v", detail)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLyraContentSkipsRedisWithoutAuthorizedChild(t *testing.T) {
	for _, tc := range []struct {
		name       string
		scope      biz.UserScope
		missing    bool
		disabled   bool
		invalidTTL bool
		execution  any
		parent     any
	}{
		{"other user", biz.UserScope{ActorUserID: 8, Role: biz.RoleMember}, true, false, false, contentExecution, contentParentID},
		{"wrong key", biz.UserScope{ActorUserID: 7, Role: biz.RoleMember}, true, false, false, contentExecution, contentParentID},
		{"disabled", biz.UserScope{ActorUserID: 7, Role: biz.RoleMember}, false, true, false, contentExecution, contentParentID},
		{"invalid ttl", biz.UserScope{ActorUserID: 7, Role: biz.RoleMember}, false, false, true, contentExecution, contentParentID},
		{"ordinary call", biz.UserScope{ActorUserID: 7, Role: biz.RoleMember}, false, false, false, nil, nil},
		{"parent call", biz.UserScope{ActorUserID: 7, Role: biz.RoleMember}, false, false, false, contentExecution, contentRequestID},
		{"missing parent", biz.UserScope{ActorUserID: 7, Role: biz.RoleMember}, false, false, false, contentExecution, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, mock, server := newContentTestRepo(t)
			setContent(t, server, contentKey(13), contentFixture(13, "secret"), 30*time.Second)
			keyID := int64(13)
			if tc.name == "wrong key" {
				keyID = 14
			}
			if tc.disabled {
				repo.data.lyraContentCaptureTTLSeconds = 0
			}
			if tc.invalidTTL {
				repo.data.lyraContentCaptureTTLSeconds = lyraContentMaxTTL + 1
			}
			if tc.missing {
				mock.ExpectQuery(`SELECT .* FROM usage_records AS ur.*ur.request_id = \$1.*ur.user_id = \$2.*ur.api_key_id = \$3`).
					WithArgs(contentRequestID, tc.scope.ActorUserID, keyID, 1).
					WillReturnRows(sqlmock.NewRows([]string{"request_id"}))
			} else {
				expectContentDetail(mock, tc.scope, &keyID, 13, tc.execution, tc.parent)
			}
			before := server.CommandCount()
			detail, err := repo.Detail(context.Background(), tc.scope, contentRequestID, &keyID)
			if err != nil || (detail != nil && detail.LyraContent != nil) || (tc.missing && detail != nil) || (!tc.missing && detail == nil) {
				t.Fatalf("detail=%+v error=%v", detail, err)
			}
			if server.CommandCount() != before {
				t.Fatal("redis was accessed for an unauthorized, disabled, or non-child record")
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLyraContentRejectsInvalidSnapshotsAndTTL(t *testing.T) {
	valid := contentFixture(13, "answer")
	cases := []struct {
		name string
		body string
		ttl  time.Duration
	}{
		{"missing", "", 30 * time.Second},
		{"empty", "", 30 * time.Second},
		{"bad json", `{`, 30 * time.Second},
		{"oversize", strings.Repeat("x", lyraContentMaxBytes+1), 30 * time.Second},
		{"wrong key", contentFixture(14, "answer"), 30 * time.Second},
		{"wrong execution", strings.Replace(valid, `"execution_id":"execution-1"`, `"execution_id":"other"`, 1), 30 * time.Second},
		{"wrong parent", strings.Replace(valid, contentParentID, "other", 1), 30 * time.Second},
		{"wrong request", strings.Replace(valid, contentRequestID, "other", 1), 30 * time.Second},
		{"wrong model", strings.Replace(valid, `"model":"model-a"`, `"model":"other"`, 1), 30 * time.Second},
		{"wrong role", strings.Replace(valid, `"role":"synthesizer"`, `"role":"other"`, 1), 30 * time.Second},
		{"unknown envelope field", strings.Replace(valid, `"api_key_id":13`, `"extra":1,"api_key_id":13`, 1), 30 * time.Second},
		{"duplicate envelope field", strings.Replace(valid, `"api_key_id":13`, `"api_key_id":13,"api_key_id":13`, 1), 30 * time.Second},
		{"incorrect field case", strings.Replace(valid, `"api_key_id":13`, `"API_KEY_ID":13`, 1), 30 * time.Second},
		{"missing redacted", strings.Replace(valid, `,"redacted":false`, "", 1), 30 * time.Second},
		{"null output", strings.Replace(valid, `"output":"answer"`, `"output":null`, 1), 30 * time.Second},
		{"empty request", strings.Replace(valid, `"request":{"messages":[{"role":"user","content":"hello"}],"large":9007199254740993}`, `"request":{}`, 1), 30 * time.Second},
		{"null request", strings.Replace(valid, `"request":{"messages":[{"role":"user","content":"hello"}],"large":9007199254740993}`, `"request":null`, 1), 30 * time.Second},
		{"array request", strings.Replace(valid, `"request":{"messages":[{"role":"user","content":"hello"}],"large":9007199254740993}`, `"request":[]`, 1), 30 * time.Second},
		{"empty original request", strings.Replace(valid, `"original_request":{"amount":9007199254740999}`, `"original_request":{}`, 1), 30 * time.Second},
		{"null candidates", strings.Replace(valid, `"candidates":[{"request_id":"panel-1","model":"model-b","output":"candidate"}]`, `"candidates":null`, 1), 30 * time.Second},
		{"bad candidate", strings.Replace(valid, `"request_id":"panel-1"`, `"request_id":""`, 1), 30 * time.Second},
		{"candidate unknown field", strings.Replace(valid, `"request_id":"panel-1"`, `"request_id":"panel-1","extra":true`, 1), 30 * time.Second},
		{"candidate duplicate field", strings.Replace(valid, `"request_id":"panel-1"`, `"request_id":"panel-1","request_id":"panel-1"`, 1), 30 * time.Second},
		{"no expiry", valid, 0},
		{"ttl too long", valid, 61 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo, mock, server := newContentTestRepo(t)
			if tc.name != "missing" {
				setContent(t, server, contentKey(13), tc.body, tc.ttl)
			}
			scope := biz.UserScope{ActorUserID: 7, Role: biz.RoleMember}
			keyID := int64(13)
			expectContentDetail(mock, scope, &keyID, 13, contentExecution, contentParentID)
			detail, err := repo.Detail(context.Background(), scope, contentRequestID, &keyID)
			if err != nil || detail == nil || detail.LyraContent != nil {
				t.Fatalf("detail=%+v error=%v", detail, err)
			}
			if detail.Billing == nil || detail.CostUSD != "0.00012" || detail.UpstreamRequestID != "upstream-1" {
				t.Fatalf("other fields changed: %+v", detail)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLyraContentSnapshotSizeBoundary(t *testing.T) {
	repo, _, server := newContentTestRepo(t)
	base := contentFixture(13, "")
	row := &logRow{APIKeyID: 13, LyraExecutionID: stringPointer(contentExecution), LyraParentRequestID: stringPointer(contentParentID), RequestID: contentRequestID, Model: "model-a"}
	for _, extra := range []int{0, 1} {
		output := strings.Repeat("x", lyraContentMaxBytes-len(base)+extra)
		body := strings.Replace(base, `"output":""`, `"output":"`+output+`"`, 1)
		if len(body) != lyraContentMaxBytes+extra || !json.Valid([]byte(body)) {
			t.Fatalf("bad size fixture: %d", len(body))
		}
		setContent(t, server, contentKey(13), body, 30*time.Second)
		got := repo.lyraContent(context.Background(), row)
		if (got != nil) != (extra == 0) || (got != nil && len(got.Output) != len(output)) {
			t.Fatalf("size %d: returned content=%v", len(body), got != nil)
		}
	}
}

func TestLyraContentAllowsEmptyOutputAndOmitsOptionalFields(t *testing.T) {
	repo, _, server := newContentTestRepo(t)
	body := fmt.Sprintf(`{"api_key_id":13,"execution_id":"%s","parent_request_id":"%s","request_id":"%s","model":"model-a","role":"panel","request":{"x":1},"output":"","redacted":true}`, contentExecution, contentParentID, contentRequestID)
	setContent(t, server, contentKey(13), body, 30*time.Second)
	row := &logRow{APIKeyID: 13, LyraExecutionID: stringPointer(contentExecution), LyraParentRequestID: stringPointer(contentParentID), RequestID: contentRequestID, Model: "model-a"}
	got := repo.lyraContent(context.Background(), row)
	if got == nil || got.Output != "" || !got.Redacted || got.OriginalRequest != nil || got.OriginalRequestJSON != nil || got.Candidates != nil {
		t.Fatalf("unexpected content: %+v", got)
	}
	bodyJSON, err := json.Marshal(got)
	if err != nil || strings.Contains(string(bodyJSON), "original_request") || strings.Contains(string(bodyJSON), "candidates") {
		t.Fatalf("unexpected JSON %s: %v", bodyJSON, err)
	}
}

func TestLyraContentExpiredAndRedisFailureLeaveDetailIntact(t *testing.T) {
	for _, tc := range []string{"expired", "failure"} {
		t.Run(tc, func(t *testing.T) {
			repo, mock, server := newContentTestRepo(t)
			setContent(t, server, contentKey(13), contentFixture(13, "answer"), time.Second)
			if tc == "expired" {
				server.FastForward(2 * time.Second)
			} else {
				server.SetError("ERR unavailable")
			}
			scope := biz.UserScope{ActorUserID: 7, Role: biz.RoleMember}
			keyID := int64(13)
			expectContentDetail(mock, scope, &keyID, 13, contentExecution, contentParentID)
			detail, err := repo.Detail(context.Background(), scope, contentRequestID, &keyID)
			if err != nil || detail == nil || detail.LyraContent != nil || detail.Billing == nil || detail.CostUSD != "0.00012" {
				t.Fatalf("detail=%+v error=%v", detail, err)
			}
		})
	}
}

func TestLyraContentRedisReadHasDeadline(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan struct{})
	defer close(done)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		<-done
	}()
	client := newLyraContentRedis(&conf.Redis{Addr: listener.Addr().String()})
	defer client.Close()
	repo := &logsRepo{data: &Data{lyraContentCaptureTTLSeconds: 60, lyraContentRedis: client}}
	row := &logRow{APIKeyID: 13, LyraExecutionID: stringPointer(contentExecution), LyraParentRequestID: stringPointer(contentParentID), RequestID: contentRequestID, Model: "model-a"}
	started := time.Now()
	got := repo.lyraContent(context.Background(), row)
	if got != nil || time.Since(started) > 750*time.Millisecond {
		t.Fatalf("content=%+v elapsed=%v", got, time.Since(started))
	}
}

func stringPointer(value string) *string { return &value }
