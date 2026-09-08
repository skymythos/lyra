package biz

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

// CatalogSyncWorker periodically refreshes the in-memory model catalog from the
// apigo resource center via CatalogSyncer. It fires once at startup (so the
// catalog is warm before serving) and then on the configured interval. A failed
// refresh keeps the previous snapshot and is logged, never fatal.
type CatalogSyncWorker struct {
	syncer        CatalogSyncer
	cache         APIKeyConfigHydrator
	notify        OperationalNotificationEmitter
	log           *log.Helper
	interval      time.Duration
	retryInterval time.Duration
	stop          chan struct{}
	done          chan struct{}
}

// NewCatalogSyncWorker constructs the worker. interval falls back to 15m.
func NewCatalogSyncWorker(syncer CatalogSyncer, cache APIKeyConfigHydrator, notify OperationalNotificationEmitter, logger log.Logger) *CatalogSyncWorker {
	return &CatalogSyncWorker{
		syncer:        syncer,
		cache:         cache,
		notify:        notify,
		log:           log.NewHelper(logger),
		interval:      15 * time.Minute,
		retryInterval: 5 * time.Second,
		stop:          make(chan struct{}),
		done:          make(chan struct{}),
	}
}

// Start warms the in-memory catalog synchronously (so the model list is
// populated before the app starts serving — no empty-list window), then runs
// the periodic refresh loop. Implements server.BackgroundWorker.
func (w *CatalogSyncWorker) Start(ctx context.Context) error {
	synced := w.runOnce(false) // API key hydration has its own ordered startup worker
	go w.loop(!synced)
	return nil
}

// Stop halts the loop.
func (w *CatalogSyncWorker) Stop(ctx context.Context) error {
	close(w.stop)
	select {
	case <-w.done:
	case <-ctx.Done():
	}
	return nil
}

func (w *CatalogSyncWorker) loop(retrySoon bool) {
	defer close(w.done)
	delay := w.refreshInterval()
	if retrySoon {
		delay = w.retryInterval
	}
	t := time.NewTimer(delay)
	defer t.Stop()
	for {
		select {
		case <-w.stop:
			return
		case <-t.C:
			if w.runOnce(true) {
				t.Reset(w.refreshInterval())
			} else {
				t.Reset(w.retryInterval)
			}
		}
	}
}

func (w *CatalogSyncWorker) refreshInterval() time.Duration {
	if source, ok := w.syncer.(CatalogRefreshIntervalSource); ok {
		if interval := source.RefreshInterval(); interval > 0 {
			return interval
		}
	}
	return w.interval
}

func (w *CatalogSyncWorker) runOnce(hydrate bool) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	refreshErr := w.syncer.Refresh(ctx)
	w.publishInvalidRows(ctx)
	if refreshErr != nil {
		w.log.Warnw("msg", "catalog_sync_failed", "err", refreshErr)
		return false
	}
	if hydrate && w.cache != nil {
		if _, err := w.cache.HydrateAll(ctx); err != nil {
			w.log.Warnw("msg", "catalog_apikey_snapshots_refresh_failed", "err", err)
			return false
		}
	}
	return true
}

func (w *CatalogSyncWorker) publishInvalidRows(ctx context.Context) {
	if w.notify == nil {
		return
	}
	source, ok := w.syncer.(CatalogSyncDiagnosticsSource)
	if !ok {
		return
	}
	rows := source.CatalogSyncDiagnostics().InvalidRows
	if len(rows) == 0 {
		return
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Model == rows[j].Model {
			return rows[i].Reason < rows[j].Reason
		}
		return rows[i].Model < rows[j].Model
	})
	fingerprintInput := strings.Builder{}
	for _, row := range rows {
		fingerprintInput.WriteString(row.Model)
		fingerprintInput.WriteByte(0)
		fingerprintInput.WriteString(row.Reason)
		fingerprintInput.WriteByte('\n')
	}
	sum := sha256.Sum256([]byte(fingerprintInput.String()))
	sourceRef := fmt.Sprintf("model_catalog_invalid_rows:%s:%s",
		time.Now().UTC().Format("2006-01-02"), hex.EncodeToString(sum[:8]))

	const maxRowsPerMessage = 8
	partCount := (len(rows) + maxRowsPerMessage - 1) / maxRowsPerMessage
	messages := make([]OperationalNotificationMessage, 0, partCount)
	for start := 0; start < len(rows); start += maxRowsPerMessage {
		end := min(start+maxRowsPerMessage, len(rows))
		part := len(messages) + 1
		lines := make([]string, 0, end-start+2)
		lines = append(lines, fmt.Sprintf("Resource Center 模型目录同步跳过 **%d** 条无效数据（第 %d/%d 部分）。", len(rows), part, partCount))
		for _, row := range rows[start:end] {
			lines = append(lines, fmt.Sprintf("- `%s`：%s", safeCatalogNotificationCode(row.Model, 128), safeCatalogNotificationText(row.Reason, 240)))
		}
		lines = append(lines, "请检查 Resource Center 返回字段；无效行未进入公开目录、路由或计费快照。")
		title := "模型目录发现无效上游数据"
		if partCount > 1 {
			title = fmt.Sprintf("%s（%d/%d）", title, part, partCount)
		}
		messages = append(messages, OperationalNotificationMessage{Title: title, BodyMarkdown: strings.Join(lines, "\n")})
	}
	if err := w.notify.EmitBatchIfChanged(ctx, NotifyKindModelCatalogInvalidRows, sourceRef, messages); err != nil {
		w.log.Warnw("msg", "catalog_invalid_rows_notification_failed", "count", len(rows), "err", err)
	}
}

func safeCatalogNotificationText(value string, limit int) string {
	value = strings.NewReplacer(
		"\\", "／", "`", "'", "*", "＊", "_", "＿", "[", "［", "]", "］",
		"(", "（", ")", "）", "#", "＃", "!", "！", "|", "｜", "~", "～",
		"<", "＜", ">", "＞", "\r", " ", "\n", " ",
	).Replace(strings.TrimSpace(value))
	return truncateCatalogNotificationBytes(value, limit)
}

func safeCatalogNotificationCode(value string, limit int) string {
	value = strings.NewReplacer(
		"\\", "／", "`", "'", "<", "＜", ">", "＞", "\r", " ", "\n", " ",
	).Replace(strings.TrimSpace(value))
	return truncateCatalogNotificationBytes(value, limit)
}

func truncateCatalogNotificationBytes(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	const suffix = "…"
	if limit <= len(suffix) {
		return strings.Repeat(".", max(limit, 0))
	}
	budget := limit - len(suffix)
	used := 0
	for _, r := range value {
		size := utf8.RuneLen(r)
		if size < 0 || used+size > budget {
			break
		}
		used += size
	}
	return value[:used] + suffix
}
