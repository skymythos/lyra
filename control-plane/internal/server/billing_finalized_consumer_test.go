package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/observability"
	"github.com/apigo-labs/gateway-control-plane/internal/zaplog"
	amqp "github.com/rabbitmq/amqp091-go"
)

type billingFinalizedHandlerFunc func(context.Context, []byte) (biz.BillingFinalizedHandleResult, error)

func (f billingFinalizedHandlerFunc) HandleBillingFinalized(ctx context.Context, body []byte) (biz.BillingFinalizedHandleResult, error) {
	return f(ctx, body)
}

func successfulBillingHandler() billingFinalizedHandlerFunc {
	return func(context.Context, []byte) (biz.BillingFinalizedHandleResult, error) {
		return biz.BillingFinalizedHandleResult{Outcome: biz.BillingFinalizedOutcomeSettled}, nil
	}
}

type missingLocalBillingUsageRepo struct{}

func (missingLocalBillingUsageRepo) LoadBillingContext(context.Context, biz.BillingFinalizedEvent) (*biz.BillingUsageContext, error) {
	return nil, biz.ErrBillingFinalizedRequestNotFound
}
func (missingLocalBillingUsageRepo) CommitBillingFinalization(context.Context, *biz.BillingFinalizationInput) (bool, error) {
	return false, errors.New("unexpected CommitBillingFinalization call")
}
func (missingLocalBillingUsageRepo) CommitBillingUnavailable(context.Context, *biz.BillingUnavailableInput) (bool, error) {
	return false, errors.New("unexpected CommitBillingUnavailable call")
}
func (missingLocalBillingUsageRepo) MarkBillingFinalizationFailed(context.Context, biz.BillingFinalizedEvent, string) error {
	return nil
}

type fakeAMQPConnection struct {
	channel *fakeAMQPChannel
	closed  chan struct{}
	once    sync.Once
}

func newFakeAMQPConnection(channel *fakeAMQPChannel) *fakeAMQPConnection {
	return &fakeAMQPConnection{channel: channel, closed: make(chan struct{})}
}

func (c *fakeAMQPConnection) Channel() (amqpChannel, error) { return c.channel, nil }
func (c *fakeAMQPConnection) Close() error {
	c.once.Do(func() {
		close(c.closed)
		c.channel.closeDeliveries()
	})
	return nil
}

type fakeAMQPChannel struct {
	mu           sync.Mutex
	prefetch     int
	consumeQueue string
	autoAck      bool
	deliveries   chan amqp.Delivery
	closeOnce    sync.Once
}

func newFakeAMQPChannel() *fakeAMQPChannel {
	return &fakeAMQPChannel{deliveries: make(chan amqp.Delivery, 8)}
}

func (c *fakeAMQPChannel) Qos(prefetchCount, _ int, _ bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prefetch = prefetchCount
	return nil
}

func (c *fakeAMQPChannel) Consume(queue, _ string, autoAck, _, _, _ bool, _ amqp.Table) (<-chan amqp.Delivery, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.consumeQueue = queue
	c.autoAck = autoAck
	return c.deliveries, nil
}

func (c *fakeAMQPChannel) snapshot() (int, string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.prefetch, c.consumeQueue, c.autoAck
}

func (c *fakeAMQPChannel) Close() error {
	c.closeDeliveries()
	return nil
}

func (c *fakeAMQPChannel) closeDeliveries() {
	c.closeOnce.Do(func() { close(c.deliveries) })
}

type acknowledgement struct {
	kind    string
	requeue bool
}

type fakeAcknowledger struct {
	result  chan acknowledgement
	ackErr  error
	nackErr error
}

func (a *fakeAcknowledger) Ack(uint64, bool) error {
	a.result <- acknowledgement{kind: "ack"}
	return a.ackErr
}

func (a *fakeAcknowledger) Nack(_ uint64, _ bool, requeue bool) error {
	a.result <- acknowledgement{kind: "nack", requeue: requeue}
	return a.nackErr
}

func (a *fakeAcknowledger) Reject(uint64, bool) error { return nil }

func testRabbitConfig() *conf.Data {
	return &conf.Data{BillingFinalizedRabbitMQ: &conf.BillingFinalizedRabbitMQ{
		Enabled: true, URL: "amqps://consumer:secret@broker.example:5671/control-plane",
		Queue: billingFinalizedQueueName, Prefetch: 7,
		ReconnectInitialDelay: "1s", ReconnectMaxDelay: "30s",
	}}
}

func TestBillingFinalizedConsumerDisabledDoesNotDialAndStopIsIdempotent(t *testing.T) {
	consumer := newBillingFinalizedConsumer(&conf.Data{}, successfulBillingHandler(), log.NewStdLogger(io.Discard))
	consumer.dial = func(string) (amqpConnection, error) {
		t.Fatal("disabled consumer dialed RabbitMQ")
		return nil, nil
	}
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if err := consumer.Stop(context.Background()); err != nil {
		t.Fatalf("first Stop() error = %v", err)
	}
	if err := consumer.Stop(context.Background()); err != nil {
		t.Fatalf("second Stop() error = %v", err)
	}
}

func TestBillingFinalizedConsumerOnlyConsumesPrecreatedQueue(t *testing.T) {
	channel := newFakeAMQPChannel()
	consumer := newBillingFinalizedConsumer(testRabbitConfig(), successfulBillingHandler(), log.NewStdLogger(io.Discard))
	consumer.metrics = observability.NewPlatformMetrics()
	consumer.dial = func(string) (amqpConnection, error) { return newFakeAMQPConnection(channel), nil }

	if err := consumer.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	prefetch, queue, autoAck := waitForConsumer(t, channel)
	if prefetch != 7 || queue != billingFinalizedQueueName || autoAck {
		t.Fatalf("prefetch=%d queue=%q autoAck=%v", prefetch, queue, autoAck)
	}
	assertMetricLine(t, scrapeMetrics(t, consumer.metrics), `gateway_control_plane_billing_finalized_consumer_connected 1`)
	assertMetricLine(t, scrapeMetrics(t, consumer.metrics), `gateway_control_plane_billing_finalized_connection_attempts_total{result="success"} 1`)
	if err := consumer.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() error=%v", err)
	}
	body := scrapeMetrics(t, consumer.metrics)
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_consumer_connected 0`)
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_disconnects_total 0`)
}

func TestBillingFinalizedConsumerStartDoesNotBlockOnInitialDial(t *testing.T) {
	dialStarted := make(chan struct{})
	releaseDial := make(chan struct{})
	consumer := newBillingFinalizedConsumer(testRabbitConfig(), successfulBillingHandler(), log.NewStdLogger(io.Discard))
	consumer.dial = func(string) (amqpConnection, error) {
		close(dialStarted)
		<-releaseDial
		return nil, errors.New("broker unavailable")
	}

	if err := consumer.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	select {
	case <-dialStarted:
	case <-time.After(time.Second):
		t.Fatal("background dial did not start")
	}

	stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := consumer.Stop(stopCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop() error=%v, want context deadline while dial is blocked", err)
	}
	close(releaseDial)
	if err := consumer.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() after releasing dial error=%v", err)
	}
}

func TestBillingFinalizedConsumerAcknowledgesByHandlerOutcome(t *testing.T) {
	tests := []struct {
		name           string
		err            error
		want           string
		requeue        bool
		outcome        string
		action         string
		result         biz.BillingFinalizedHandleResult
		businessResult string
	}{
		{name: "settled", result: biz.BillingFinalizedHandleResult{Outcome: biz.BillingFinalizedOutcomeSettled}, want: "ack", outcome: "success", action: "ack", businessResult: "settled"},
		{name: "captured", result: biz.BillingFinalizedHandleResult{Outcome: biz.BillingFinalizedOutcomeCaptured}, want: "ack", outcome: "success", action: "ack", businessResult: "captured"},
		{name: "unavailable", result: biz.BillingFinalizedHandleResult{Outcome: biz.BillingFinalizedOutcomeUnavailable}, want: "ack", outcome: "success", action: "ack", businessResult: "unavailable"},
		{name: "duplicate", result: biz.BillingFinalizedHandleResult{Outcome: biz.BillingFinalizedOutcomeDuplicate}, want: "ack", outcome: "success", action: "ack", businessResult: "duplicate"},
		{name: "request not found", err: biz.ErrBillingFinalizedRequestNotFound, want: "nack", requeue: true, outcome: "temporary_failure", action: "nack_requeue", businessResult: "request_not_found"},
		{name: "invalid", err: biz.ErrBillingFinalizedInvalidMessage, want: "nack", outcome: "permanent_failure", action: "nack_drop", businessResult: "invalid_message"},
		{name: "permanent", err: biz.ErrBillingFinalizedPermanent, want: "nack", outcome: "permanent_failure", action: "nack_drop", businessResult: "permanent_failure"},
		{name: "temporary", err: biz.ErrBillingFinalizedTemporary, want: "nack", requeue: true, outcome: "temporary_failure", action: "nack_requeue", businessResult: "temporary_failure"},
		{name: "unknown", err: errors.New("database unavailable"), want: "nack", requeue: true, outcome: "temporary_failure", action: "nack_requeue", businessResult: "temporary_failure"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			channel := newFakeAMQPChannel()
			consumer := newBillingFinalizedConsumer(testRabbitConfig(), billingFinalizedHandlerFunc(func(context.Context, []byte) (biz.BillingFinalizedHandleResult, error) { return tt.result, tt.err }), log.NewStdLogger(io.Discard))
			consumer.metrics = observability.NewPlatformMetrics()
			consumer.dial = func(string) (amqpConnection, error) { return newFakeAMQPConnection(channel), nil }
			if err := consumer.Start(context.Background()); err != nil {
				t.Fatalf("Start() error = %v", err)
			}
			t.Cleanup(func() { _ = consumer.Stop(context.Background()) })
			waitForConsumer(t, channel)

			ack := &fakeAcknowledger{result: make(chan acknowledgement, 1)}
			channel.deliveries <- amqp.Delivery{Acknowledger: ack, DeliveryTag: 42, Body: []byte(`{}`)}
			select {
			case got := <-ack.result:
				if got.kind != tt.want || got.requeue != tt.requeue {
					t.Fatalf("acknowledgement = %+v, want kind=%s requeue=%v", got, tt.want, tt.requeue)
				}
				body := scrapeMetrics(t, consumer.metrics)
				assertMetricLine(t, body, `gateway_control_plane_billing_finalized_messages_total{outcome="`+tt.outcome+`"} 1`)
				assertMetricLine(t, body, `gateway_control_plane_billing_finalized_processing_results_total{result="`+tt.businessResult+`"} 1`)
				assertMetricLine(t, body, `gateway_control_plane_billing_finalized_acknowledgements_total{action="`+tt.action+`",result="success"} 1`)
			case <-time.After(time.Second):
				t.Fatal("timed out waiting for acknowledgement")
			}
		})
	}
}

func TestBillingFinalizedConsumerRecordsAcknowledgementFailure(t *testing.T) {
	metrics := observability.NewPlatformMetrics()
	consumer := newBillingFinalizedConsumer(testRabbitConfig(), successfulBillingHandler(), log.NewStdLogger(io.Discard))
	consumer.metrics = metrics
	ack := &fakeAcknowledger{result: make(chan acknowledgement, 1), ackErr: errors.New("channel closed")}

	consumer.handleDelivery(context.Background(), amqp.Delivery{Acknowledger: ack, DeliveryTag: 45, Body: []byte(`{}`)})
	body := scrapeMetrics(t, metrics)
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_acknowledgements_total{action="ack",result="failure"} 1`)
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_consumer_last_success_timestamp_seconds 0`)
}

func TestBillingFinalizedConsumerLogsStructuredFailureMetadata(t *testing.T) {
	var output bytes.Buffer
	result := biz.BillingFinalizedHandleResult{EventID: "2051123456789012345", RequestID: "resource:req_01H/abc-XYZ"}
	consumer := newBillingFinalizedConsumer(testRabbitConfig(), billingFinalizedHandlerFunc(func(context.Context, []byte) (biz.BillingFinalizedHandleResult, error) {
		return result, biz.ErrBillingFinalizedRequestNotFound
	}), log.NewStdLogger(&output))
	consumer.metrics = observability.NewPlatformMetrics()
	ack := &fakeAcknowledger{result: make(chan acknowledgement, 1)}
	consumer.handleDelivery(context.Background(), amqp.Delivery{
		Acknowledger: ack, DeliveryTag: 46, Redelivered: true,
		Headers: amqp.Table{"x-delivery-count": int64(4)}, Body: []byte(`{}`),
	})
	logged := output.String()
	for _, want := range []string{"event_id", result.EventID, "request_id", result.RequestID, "reason_code", "request_not_found", "redelivered", "true", "delivery_count", "4", "nack_result", "success"} {
		if !strings.Contains(logged, want) {
			t.Fatalf("log missing %q: %s", want, logged)
		}
	}
}

func TestBillingFinalizedConsumerWritesEventIDToProductionJSON(t *testing.T) {
	logDir := t.TempDir()
	logger, _, cleanup, err := zaplog.New(zaplog.Config{
		Dir:       logDir,
		Filename:  "platform.log",
		Level:     "info",
		MaxSizeMB: 10,
	})
	if err != nil {
		t.Fatalf("zaplog.New() error = %v", err)
	}
	defer cleanup()

	result := biz.BillingFinalizedHandleResult{
		EventID:   "2090968834588512257",
		RequestID: "resource:req_01H/abc-XYZ",
		Outcome:   biz.BillingFinalizedOutcomeSettled,
	}
	consumer := newBillingFinalizedConsumer(testRabbitConfig(), billingFinalizedHandlerFunc(func(context.Context, []byte) (biz.BillingFinalizedHandleResult, error) {
		return result, nil
	}), logger)
	consumer.metrics = observability.NewPlatformMetrics()
	ack := &fakeAcknowledger{result: make(chan acknowledgement, 1)}
	consumer.handleDelivery(context.Background(), amqp.Delivery{
		Acknowledger: ack,
		DeliveryTag:  47,
		Body:         []byte(`{"eventId":"2090968834588512257"}`),
	})
	cleanup()

	payload, err := os.ReadFile(filepath.Join(logDir, "platform-info.log"))
	if err != nil {
		t.Fatalf("os.ReadFile() error = %v", err)
	}
	var entry map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(payload), &entry); err != nil {
		t.Fatalf("json.Unmarshal() error = %v; payload=%q", err, payload)
	}
	if entry["msg"] != "billing_finalized_processed" {
		t.Fatalf("msg = %#v", entry["msg"])
	}
	if entry["event_id"] != result.EventID {
		t.Fatalf("event_id = %#v, want %q", entry["event_id"], result.EventID)
	}
}

func TestBillingFinalizedConsumerRequeuesMissingLocalRequest(t *testing.T) {
	channel := newFakeAMQPChannel()
	usecase := biz.NewBillingFinalizedUsecase(missingLocalBillingUsageRepo{}, nil, log.NewStdLogger(io.Discard))
	consumer := newBillingFinalizedConsumer(testRabbitConfig(), usecase, log.NewStdLogger(io.Discard))
	consumer.metrics = observability.NewPlatformMetrics()
	consumer.dial = func(string) (amqpConnection, error) { return newFakeAMQPConnection(channel), nil }
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = consumer.Stop(context.Background()) })
	waitForConsumer(t, channel)

	ack := &fakeAcknowledger{result: make(chan acknowledgement, 1)}
	channel.deliveries <- amqp.Delivery{
		Acknowledger: ack,
		DeliveryTag:  44,
		Body: []byte(`{
			"eventId":"2051123456789012345","eventType":"billing.finalized","schemaVersion":1,
			"publishedAt":"2026-07-22T08:30:15.123Z",
			"billing":{"requestId":"resource:req_01H/abc-XYZ","apiType":"chat","modelCode":"gpt-5",
			"requestTime":"2026-07-22T08:30:12.000Z","billedAt":"2026-07-22T08:30:15.000Z",
			"totalTokens":1,"currency":"USD","items":[{"type":"input_tokens","tokenCount":1,
			"unitPrice":"1","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}],
			"totalAmount":"1.254000000000"}}
		`),
	}
	select {
	case got := <-ack.result:
		if got.kind != "nack" || !got.requeue {
			t.Fatalf("acknowledgement=%+v, want NACK with requeue", got)
		}
		assertMetricLine(t, scrapeMetrics(t, consumer.metrics), `gateway_control_plane_billing_finalized_processing_results_total{result="request_not_found"} 1`)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for missing-request NACK")
	}
}

func TestBillingFinalizedConsumerRetriesInitialConnectionInBackground(t *testing.T) {
	channel := newFakeAMQPChannel()
	var mu sync.Mutex
	dials := 0
	consumer := newBillingFinalizedConsumer(testRabbitConfig(), successfulBillingHandler(), log.NewStdLogger(io.Discard))
	consumer.wait = fastReconnectWait
	consumer.dial = func(string) (amqpConnection, error) {
		mu.Lock()
		defer mu.Unlock()
		dials++
		if dials == 1 {
			return nil, errors.New("broker unavailable")
		}
		return newFakeAMQPConnection(channel), nil
	}
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = consumer.Stop(context.Background()) })

	deadline := time.Now().Add(time.Second)
	for {
		mu.Lock()
		got := dials
		mu.Unlock()
		_, queue, _ := channel.snapshot()
		if got >= 2 && queue == billingFinalizedQueueName {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("dial count=%d queue=%q", got, queue)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestBillingFinalizedConsumerReconnectsAfterDeliveryStreamCloses(t *testing.T) {
	first := newFakeAMQPChannel()
	second := newFakeAMQPChannel()
	connections := []amqpConnection{newFakeAMQPConnection(first), newFakeAMQPConnection(second)}
	var mu sync.Mutex
	dialCount := 0
	consumer := newBillingFinalizedConsumer(testRabbitConfig(), successfulBillingHandler(), log.NewStdLogger(io.Discard))
	consumer.wait = fastReconnectWait
	consumer.dial = func(string) (amqpConnection, error) {
		mu.Lock()
		defer mu.Unlock()
		connection := connections[dialCount]
		dialCount++
		return connection, nil
	}
	if err := consumer.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = consumer.Stop(context.Background()) })

	first.closeDeliveries()
	deadline := time.Now().Add(time.Second)
	for {
		mu.Lock()
		got := dialCount
		mu.Unlock()
		if got == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("dial count=%d, want 2", got)
		}
		time.Sleep(time.Millisecond)
	}

	ack := &fakeAcknowledger{result: make(chan acknowledgement, 1)}
	second.deliveries <- amqp.Delivery{Acknowledger: ack, DeliveryTag: 43, Body: []byte(`{}`)}
	select {
	case got := <-ack.result:
		if got.kind != "ack" {
			t.Fatalf("acknowledgement=%+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for acknowledgement after reconnect")
	}
}

func TestValidateBillingFinalizedRabbitMQRejectsUnsafeOrWrongQueueConfig(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*conf.BillingFinalizedRabbitMQ)
	}{
		{name: "plain amqp", mutate: func(c *conf.BillingFinalizedRabbitMQ) { c.URL = "amqp://consumer:secret@broker.example/control-plane" }},
		{name: "wrong amqps port", mutate: func(c *conf.BillingFinalizedRabbitMQ) {
			c.URL = "amqps://consumer:secret@broker.example:5672/control-plane"
		}},
		{name: "missing credentials", mutate: func(c *conf.BillingFinalizedRabbitMQ) { c.URL = "amqps://broker.example/control-plane" }},
		{name: "empty password", mutate: func(c *conf.BillingFinalizedRabbitMQ) { c.URL = "amqps://consumer:@broker.example/control-plane" }},
		{name: "missing vhost", mutate: func(c *conf.BillingFinalizedRabbitMQ) { c.URL = "amqps://consumer:secret@broker.example/" }},
		{name: "wrong queue", mutate: func(c *conf.BillingFinalizedRabbitMQ) { c.Queue = "tenant.billing.finalized" }},
		{name: "initial below one second", mutate: func(c *conf.BillingFinalizedRabbitMQ) { c.ReconnectInitialDelay = "500ms" }},
		{name: "max above thirty seconds", mutate: func(c *conf.BillingFinalizedRabbitMQ) { c.ReconnectMaxDelay = "31s" }},
		{name: "invalid delays", mutate: func(c *conf.BillingFinalizedRabbitMQ) { c.ReconnectInitialDelay = "31s"; c.ReconnectMaxDelay = "30s" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := *testRabbitConfig().BillingFinalizedRabbitMQ
			tt.mutate(&config)
			_, err := validateBillingFinalizedRabbitMQ(config)
			if err == nil {
				t.Fatal("validation error = nil")
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatalf("validation leaked password: %v", err)
			}
		})
	}
}

func TestReconnectDelayBackoffCapAndJitter(t *testing.T) {
	delay := time.Second
	want := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second, 30 * time.Second}
	for i, expected := range want {
		delay = nextReconnectDelay(delay, 30*time.Second)
		if delay != expected {
			t.Fatalf("step %d delay=%s, want %s", i, delay, expected)
		}
	}
	for range 100 {
		got := jitterReconnectDelay(10 * time.Second)
		if got < 8*time.Second || got > 12*time.Second {
			t.Fatalf("jitter=%s outside ±20%%", got)
		}
	}
	policy := billingReconnectPolicy{initial: time.Second, max: 30 * time.Second}
	if got := reconnectDelayAfterSession(16*time.Second, policy, 29*time.Second); got != 16*time.Second {
		t.Fatalf("unstable session reset delay to %s", got)
	}
	if got := reconnectDelayAfterSession(16*time.Second, policy, 30*time.Second); got != time.Second {
		t.Fatalf("stable session delay=%s, want reset to 1s", got)
	}
	shortMaxPolicy := billingReconnectPolicy{initial: time.Second, max: 5 * time.Second}
	if got := reconnectDelayAfterSession(4*time.Second, shortMaxPolicy, 5*time.Second); got != 4*time.Second {
		t.Fatalf("short max incorrectly changed stable threshold: delay=%s", got)
	}
	if got := boundedReconnectWait(800*time.Millisecond, policy); got != time.Second {
		t.Fatalf("lower bounded wait=%s, want 1s", got)
	}
	if got := boundedReconnectWait(36*time.Second, policy); got != 30*time.Second {
		t.Fatalf("upper bounded wait=%s, want 30s", got)
	}
}

func waitForConsumer(t *testing.T, channel *fakeAMQPChannel) (int, string, bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		prefetch, queue, autoAck := channel.snapshot()
		if queue != "" {
			return prefetch, queue, autoAck
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for consumer")
		}
		time.Sleep(time.Millisecond)
	}
}

func fastReconnectWait(ctx context.Context, _ time.Duration) bool {
	timer := time.NewTimer(time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return true
	case <-timer.C:
		return false
	}
}

func scrapeMetrics(t *testing.T, metrics *observability.PlatformMetrics) string {
	t.Helper()
	res := httptest.NewRecorder()
	metrics.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("metrics status=%d body=%s", res.Code, res.Body.String())
	}
	return res.Body.String()
}
