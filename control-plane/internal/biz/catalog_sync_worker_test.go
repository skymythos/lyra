package biz

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type flakyCatalogSyncer struct {
	calls atomic.Int32
}

func (s *flakyCatalogSyncer) Refresh(context.Context) error {
	if s.calls.Add(1) == 1 {
		return errors.New("temporary upstream failure")
	}
	return nil
}

type catalogHydratorStub struct {
	calls atomic.Int32
}

type catalogOperationalNotificationStub struct {
	kind, sourceRef string
	messages        []OperationalNotificationMessage
	calls           atomic.Int32
	err             error
}

func (s *catalogOperationalNotificationStub) EmitBatchIfChanged(_ context.Context, kind, sourceRef string, messages []OperationalNotificationMessage) error {
	s.kind, s.sourceRef = kind, sourceRef
	s.messages = append([]OperationalNotificationMessage(nil), messages...)
	s.calls.Add(1)
	return s.err
}

type diagnosticCatalogSyncer struct {
	diagnostics CatalogSyncDiagnostics
	err         error
}

func (s *diagnosticCatalogSyncer) Refresh(context.Context) error { return s.err }
func (s *diagnosticCatalogSyncer) CatalogSyncDiagnostics() CatalogSyncDiagnostics {
	return s.diagnostics
}

func TestCatalogSyncWorkerPublishesInvalidRowsEvenWhenNoValidRowsRemain(t *testing.T) {
	syncer := &diagnosticCatalogSyncer{
		diagnostics: CatalogSyncDiagnostics{InvalidRows: []CatalogInvalidRow{{Model: "row[0]", Reason: "missing id"}}},
		err:         errors.New("resource center returned no valid models"),
	}
	notify := &catalogOperationalNotificationStub{}
	w := NewCatalogSyncWorker(syncer, nil, notify, log.NewStdLogger(io.Discard))
	if ok := w.runOnce(false); ok {
		t.Fatal("runOnce() = true, want catalog retry when every row is invalid")
	}
	if notify.calls.Load() != 1 {
		t.Fatalf("notification calls = %d, want one durable incident", notify.calls.Load())
	}
}

func TestCatalogSyncWorkerMailboxFailureDoesNotHideValidCatalog(t *testing.T) {
	syncer := &diagnosticCatalogSyncer{diagnostics: CatalogSyncDiagnostics{InvalidRows: []CatalogInvalidRow{
		{Model: "bad-model", Reason: "missing family"},
	}}}
	notify := &catalogOperationalNotificationStub{err: errors.New("database unavailable")}
	w := NewCatalogSyncWorker(syncer, nil, notify, log.NewStdLogger(io.Discard))
	if ok := w.runOnce(false); !ok {
		t.Fatal("runOnce() = false, mailbox failure must not reject valid catalog rows")
	}
}

func (s *catalogHydratorStub) HydrateAll(context.Context) (int, error) {
	s.calls.Add(1)
	return 1, nil
}

func TestCatalogSyncWorkerRetriesSoonAfterFailure(t *testing.T) {
	syncer := &flakyCatalogSyncer{}
	w := NewCatalogSyncWorker(syncer, nil, nil, log.NewStdLogger(io.Discard))
	w.retryInterval = 10 * time.Millisecond
	w.interval = time.Hour
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start error = %v", err)
	}
	defer func() { _ = w.Stop(context.Background()) }()

	deadline := time.Now().Add(time.Second)
	for syncer.calls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := syncer.calls.Load(); got < 2 {
		t.Fatalf("Refresh calls = %d, want retry after startup failure", got)
	}
}

func TestCatalogSyncWorkerRehydratesSnapshotsAfterPeriodicRefresh(t *testing.T) {
	syncer := &flakyCatalogSyncer{}
	syncer.calls.Store(1) // make the startup refresh succeed
	cache := &catalogHydratorStub{}
	w := NewCatalogSyncWorker(syncer, cache, nil, log.NewStdLogger(io.Discard))
	w.interval = 10 * time.Millisecond
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start error = %v", err)
	}
	defer func() { _ = w.Stop(context.Background()) }()

	deadline := time.Now().Add(time.Second)
	for cache.calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := cache.calls.Load(); got == 0 {
		t.Fatal("HydrateAll was not called after periodic catalog refresh")
	}
}

func TestCatalogSyncWorkerPublishesInvalidRowsToOperationalMailbox(t *testing.T) {
	syncer := &diagnosticCatalogSyncer{diagnostics: CatalogSyncDiagnostics{InvalidRows: []CatalogInvalidRow{
		{Model: "wangchao-test-model", Reason: "missing family"},
		{Model: "row[2]", Reason: "missing id"},
		{Model: "<at user_id=all>`bad`", Reason: "[link](https://evil.example) **alert** <at user_id=all>"},
	}}}
	notify := &catalogOperationalNotificationStub{}
	w := NewCatalogSyncWorker(syncer, nil, notify, log.NewStdLogger(io.Discard))

	if ok := w.runOnce(false); !ok {
		t.Fatal("runOnce() = false, want successful catalog refresh")
	}
	if notify.calls.Load() != 1 || notify.kind != NotifyKindModelCatalogInvalidRows {
		t.Fatalf("notification = %+v, want one model catalog event", notify)
	}
	if !strings.HasPrefix(notify.sourceRef, "model_catalog_invalid_rows:") ||
		len(notify.messages) != 1 || !strings.Contains(notify.messages[0].BodyMarkdown, "wangchao-test-model") ||
		!strings.Contains(notify.messages[0].BodyMarkdown, "missing family") ||
		!strings.Contains(notify.messages[0].BodyMarkdown, "row[2]") || strings.Contains(notify.messages[0].BodyMarkdown, "<at") ||
		strings.Contains(notify.messages[0].BodyMarkdown, "[link]") || strings.Contains(notify.messages[0].BodyMarkdown, "**alert**") {
		t.Fatalf("notification payload = %+v", notify)
	}
}

func TestCatalogSyncWorkerChunksEveryInvalidRowIntoBoundedMessages(t *testing.T) {
	rows := make([]CatalogInvalidRow, 21)
	for index := range rows {
		rows[index] = CatalogInvalidRow{Model: fmt.Sprintf("bad-model-%02d", index), Reason: strings.Repeat("坏", 300)}
	}
	notify := &catalogOperationalNotificationStub{}
	w := NewCatalogSyncWorker(&diagnosticCatalogSyncer{diagnostics: CatalogSyncDiagnostics{InvalidRows: rows}}, nil, notify, log.NewStdLogger(io.Discard))
	if ok := w.runOnce(false); !ok {
		t.Fatal("runOnce() = false")
	}
	if len(notify.messages) != 3 {
		t.Fatalf("message parts = %d, want 3", len(notify.messages))
	}
	combined := strings.Builder{}
	for _, message := range notify.messages {
		if len(message.BodyMarkdown) > 4096 {
			t.Fatalf("message body bytes = %d, want <= 4096", len(message.BodyMarkdown))
		}
		combined.WriteString(message.BodyMarkdown)
	}
	for index := range rows {
		if !strings.Contains(combined.String(), rows[index].Model) {
			t.Fatalf("missing diagnostic for %s", rows[index].Model)
		}
	}
}

func TestCatalogNotificationTruncationPreservesUTF8WithinByteLimit(t *testing.T) {
	got := truncateCatalogNotificationBytes(strings.Repeat("坏", 1<<20), 240)
	if !utf8.ValidString(got) || len(got) > 240 || !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated bytes=%d valid=%v suffix=%v", len(got), utf8.ValidString(got), strings.HasSuffix(got, "…"))
	}
}
