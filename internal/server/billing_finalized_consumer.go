package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/observability"
	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	billingFinalizedConsumerName = "platform-billing-finalized"
	billingFinalizedQueueName    = "billing.finalized"
	billingReconnectStablePeriod = 30 * time.Second
)

// BillingFinalizedHandler is the only domain capability used by the RabbitMQ
// transport. The transport owns delivery semantics; the domain owns parsing,
// validation, and settlement.
type BillingFinalizedHandler interface {
	HandleBillingFinalized(context.Context, []byte) (biz.BillingFinalizedHandleResult, error)
}

type amqpConnection interface {
	Channel() (amqpChannel, error)
	Close() error
}

// amqpChannel intentionally exposes no configure or write operations. APIGO
// owns all exchanges, queues, bindings, policies and dead-letter resources.
type amqpChannel interface {
	Qos(prefetchCount, prefetchSize int, global bool) error
	Consume(queue, consumer string, autoAck, exclusive, noLocal, noWait bool, args amqp.Table) (<-chan amqp.Delivery, error)
	Close() error
}

type amqpConnectionAdapter struct{ connection *amqp.Connection }

func (a *amqpConnectionAdapter) Channel() (amqpChannel, error) {
	channel, err := a.connection.Channel()
	if err != nil {
		return nil, err
	}
	return channel, nil
}

func (a *amqpConnectionAdapter) Close() error { return a.connection.Close() }

type billingFinalizedSession struct {
	connection amqpConnection
	channel    amqpChannel
	deliveries <-chan amqp.Delivery
	closeOnce  sync.Once
}

func (s *billingFinalizedSession) close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		if s.channel != nil {
			_ = s.channel.Close()
		}
		if s.connection != nil {
			_ = s.connection.Close()
		}
	})
}

type billingReconnectPolicy struct {
	initial time.Duration
	max     time.Duration
}

// BillingFinalizedConsumer owns the RabbitMQ connection, manual acknowledgement
// and reconnect policy for APIGO's pre-provisioned billing.finalized queue.
type BillingFinalizedConsumer struct {
	config  conf.BillingFinalizedRabbitMQ
	handler BillingFinalizedHandler
	log     *log.Helper
	metrics *observability.PlatformMetrics
	dial    func(string) (amqpConnection, error)
	jitter  func(time.Duration) time.Duration
	wait    func(context.Context, time.Duration) bool

	mu      sync.Mutex
	cancel  context.CancelFunc
	done    chan struct{}
	current *billingFinalizedSession
}

// NewBillingFinalizedConsumer constructs the production transport adapter.
func NewBillingFinalizedConsumer(data *conf.Data, handler *biz.BillingFinalizedUsecase, metrics *observability.PlatformMetrics, logger log.Logger) *BillingFinalizedConsumer {
	consumer := newBillingFinalizedConsumer(data, handler, logger)
	consumer.metrics = metrics
	metrics.SetBillingConsumerEnabled(consumer.config.Enabled)
	return consumer
}

func newBillingFinalizedConsumer(data *conf.Data, handler BillingFinalizedHandler, logger log.Logger) *BillingFinalizedConsumer {
	var config conf.BillingFinalizedRabbitMQ
	if data != nil && data.BillingFinalizedRabbitMQ != nil {
		config = *data.BillingFinalizedRabbitMQ
	}
	return &BillingFinalizedConsumer{
		config:  config,
		handler: handler,
		log:     log.NewHelper(logger),
		dial: func(rawURL string) (amqpConnection, error) {
			connection, err := amqp.DialConfig(rawURL, amqp.Config{
				TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			})
			if err != nil {
				return nil, err
			}
			return &amqpConnectionAdapter{connection: connection}, nil
		},
		jitter: jitterReconnectDelay,
		wait:   waitForReconnect,
	}
}

// Start validates configuration and starts the connection loop. Network I/O
// stays off the caller goroutine so an unavailable broker cannot block
// unrelated Platform APIs; the consumer keeps retrying until Stop is called.
func (c *BillingFinalizedConsumer) Start(ctx context.Context) error {
	if c == nil || !c.config.Enabled {
		return nil
	}
	if c.handler == nil {
		return fmt.Errorf("billing finalized consumer: handler is nil")
	}
	policy, err := validateBillingFinalizedRabbitMQ(c.config)
	if err != nil {
		return err
	}
	c.config.URL, _ = c.config.ConnectionURL()
	if err := ctx.Err(); err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel != nil {
		return nil
	}
	runCtx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	c.done = make(chan struct{})
	c.current = nil
	go c.run(runCtx, policy, c.done)
	return nil
}

// Stop is safe to call more than once. It closes the active connection to
// unblock Consume, then waits for the reconnect loop to exit.
func (c *BillingFinalizedConsumer) Stop(ctx context.Context) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	cancel := c.cancel
	done := c.done
	current := c.current
	c.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	current.close()
	select {
	case <-done:
		c.mu.Lock()
		if c.done == done {
			c.cancel = nil
			c.done = nil
			c.current = nil
		}
		c.mu.Unlock()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func validateBillingFinalizedRabbitMQ(config conf.BillingFinalizedRabbitMQ) (billingReconnectPolicy, error) {
	var policy billingReconnectPolicy
	if _, err := config.ConnectionURL(); err != nil {
		return policy, err
	}
	policy.initial, _ = time.ParseDuration(config.ReconnectInitialDelay)
	policy.max, _ = time.ParseDuration(config.ReconnectMaxDelay)
	return policy, nil
}

func (c *BillingFinalizedConsumer) connect() (*billingFinalizedSession, error) {
	connection, err := c.dial(c.config.URL)
	if err != nil {
		c.metrics.ObserveBillingConnection("failure")
		return nil, err
	}
	channel, err := connection.Channel()
	if err != nil {
		_ = connection.Close()
		c.metrics.ObserveBillingConnection("failure")
		return nil, err
	}
	session := &billingFinalizedSession{connection: connection, channel: channel}
	fail := func(err error) (*billingFinalizedSession, error) {
		session.close()
		c.metrics.ObserveBillingConnection("failure")
		return nil, err
	}
	if err := channel.Qos(c.config.Prefetch, 0, false); err != nil {
		return fail(fmt.Errorf("set prefetch: %w", err))
	}
	deliveries, err := channel.Consume(c.config.Queue, billingFinalizedConsumerName, false, false, false, false, nil)
	if err != nil {
		return fail(fmt.Errorf("consume queue %q: %w", c.config.Queue, err))
	}
	session.deliveries = deliveries
	c.metrics.ObserveBillingConnection("success")
	return session, nil
}

func (c *BillingFinalizedConsumer) run(ctx context.Context, policy billingReconnectPolicy, done chan struct{}) {
	defer close(done)
	delay := policy.initial
	var session *billingFinalizedSession
	waitBeforeConnect := false
	for {
		if session != nil {
			startedAt := time.Now()
			if c.consumeSession(ctx, session) || ctx.Err() != nil {
				session.close()
				c.clearCurrent(session)
				return
			}
			session.close()
			c.clearCurrent(session)
			delay = reconnectDelayAfterSession(delay, policy, time.Since(startedAt))
			c.log.Warnw("msg", "billing_finalized_consumer_disconnected")
			c.metrics.ObserveBillingDisconnect()
			session = nil
			waitBeforeConnect = true
		}

		if waitBeforeConnect {
			wait := boundedReconnectWait(c.jitter(delay), policy)
			if c.wait(ctx, wait) {
				return
			}
			delay = nextReconnectDelay(delay, policy.max)
		}

		connected, err := c.connect()
		if err != nil {
			c.log.Warnw("msg", "billing_finalized_consumer_reconnect_failed", "err", err)
			waitBeforeConnect = true
			continue
		}
		session = connected
		c.setCurrent(session)
		waitBeforeConnect = false
		c.log.Infow("msg", "billing_finalized_consumer_reconnected")
	}
}

func (c *BillingFinalizedConsumer) setCurrent(session *billingFinalizedSession) {
	c.mu.Lock()
	c.current = session
	c.mu.Unlock()
	c.metrics.SetBillingConsumerConnected(true)
}

func (c *BillingFinalizedConsumer) clearCurrent(session *billingFinalizedSession) {
	c.mu.Lock()
	cleared := false
	if c.current == session {
		c.current = nil
		cleared = true
	}
	c.mu.Unlock()
	if cleared {
		c.metrics.SetBillingConsumerConnected(false)
	}
}

// consumeSession returns true when shutdown was requested and false when the
// broker session ended and should be re-established.
func (c *BillingFinalizedConsumer) consumeSession(ctx context.Context, session *billingFinalizedSession) bool {
	for {
		select {
		case <-ctx.Done():
			return true
		case delivery, ok := <-session.deliveries:
			if !ok {
				return false
			}
			c.handleDelivery(ctx, delivery)
		}
	}
}

func (c *BillingFinalizedConsumer) handleDelivery(ctx context.Context, delivery amqp.Delivery) {
	startedAt := time.Now()
	result, err := c.handler.HandleBillingFinalized(ctx, delivery.Body)
	logFields := billingDeliveryLogFields(delivery, result)
	switch {
	case err == nil:
		c.metrics.ObserveBillingDelivery("success", time.Since(startedAt))
		c.metrics.ObserveBillingProcessingResult(string(result.Outcome))
		ackErr := delivery.Ack(false)
		if ackErr != nil {
			c.log.Errorw(append([]any{"msg", "billing_finalized_ack_failed", "ack_action", "ack", "ack_result", "failure", "err", ackErr}, logFields...)...)
			c.metrics.ObserveBillingAcknowledgement("ack", "failure")
		} else {
			c.metrics.ObserveBillingAcknowledgement("ack", "success")
			c.log.Infow(append([]any{"msg", "billing_finalized_processed", "result", result.Outcome, "ack_result", "success"}, logFields...)...)
		}
	case errors.Is(err, biz.ErrBillingFinalizedPermanent) && !errors.Is(err, biz.ErrBillingFinalizedRequestNotFound):
		c.metrics.ObserveBillingDelivery("permanent_failure", time.Since(startedAt))
		reason := biz.BillingFinalizedFailureReason(err)
		c.metrics.ObserveBillingProcessingResult(reason)
		c.log.Warnw(append([]any{"msg", "billing_finalized_permanent_failure", "reason_code", reason, "err", err}, logFields...)...)
		nackErr := delivery.Nack(false, false)
		if nackErr != nil {
			c.log.Errorw(append([]any{"msg", "billing_finalized_nack_failed", "ack_action", "nack_drop", "nack_result", "failure", "err", nackErr}, logFields...)...)
			c.metrics.ObserveBillingAcknowledgement("nack_drop", "failure")
		} else {
			c.metrics.ObserveBillingAcknowledgement("nack_drop", "success")
			c.log.Warnw(append([]any{"msg", "billing_finalized_rejected", "reason_code", reason, "ack_action", "nack_drop", "nack_result", "success"}, logFields...)...)
		}
	default:
		// A missing local Usage row can be an ordering gap while Gateway backfill
		// catches up. Requeue it together with temporary and unclassified
		// infrastructure failures; malformed and other permanent failures still
		// take the non-requeue dead-letter path above.
		// The quorum queue's broker-side delivery-limit owns retry exhaustion.
		c.metrics.ObserveBillingDelivery("temporary_failure", time.Since(startedAt))
		reason := biz.BillingFinalizedFailureReason(err)
		c.metrics.ObserveBillingProcessingResult(reason)
		c.log.Warnw(append([]any{"msg", "billing_finalized_temporary_failure", "reason_code", reason, "err", err}, logFields...)...)
		nackErr := delivery.Nack(false, true)
		if nackErr != nil {
			c.log.Errorw(append([]any{"msg", "billing_finalized_nack_failed", "ack_action", "nack_requeue", "nack_result", "failure", "err", nackErr}, logFields...)...)
			c.metrics.ObserveBillingAcknowledgement("nack_requeue", "failure")
		} else {
			c.metrics.ObserveBillingAcknowledgement("nack_requeue", "success")
			c.log.Warnw(append([]any{"msg", "billing_finalized_requeued", "reason_code", reason, "ack_action", "nack_requeue", "nack_result", "success"}, logFields...)...)
		}
	}
}

func billingDeliveryLogFields(delivery amqp.Delivery, result biz.BillingFinalizedHandleResult) []any {
	return []any{
		"event_id", result.EventID,
		"request_id", result.RequestID,
		"redelivered", delivery.Redelivered,
		"delivery_count", billingDeliveryCount(delivery.Headers),
	}
}

func billingDeliveryCount(headers amqp.Table) int64 {
	value, ok := headers["x-delivery-count"]
	if !ok {
		return 0
	}
	switch count := value.(type) {
	case int8:
		return int64(count)
	case int16:
		return int64(count)
	case int32:
		return int64(count)
	case int64:
		return count
	case uint8:
		return int64(count)
	case uint16:
		return int64(count)
	case uint32:
		return int64(count)
	case uint64:
		if count <= uint64(^uint64(0)>>1) {
			return int64(count)
		}
	}
	return 0
}

func nextReconnectDelay(current, max time.Duration) time.Duration {
	if current >= max/2 {
		return max
	}
	return current * 2
}

func reconnectDelayAfterSession(current time.Duration, policy billingReconnectPolicy, uptime time.Duration) time.Duration {
	if uptime >= billingReconnectStablePeriod {
		return policy.initial
	}
	return current
}

func boundedReconnectWait(wait time.Duration, policy billingReconnectPolicy) time.Duration {
	if wait < policy.initial {
		return policy.initial
	}
	if wait > policy.max {
		return policy.max
	}
	return wait
}

// waitForReconnect reports whether the context was canceled before the delay
// elapsed.
func waitForReconnect(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return true
	case <-timer.C:
		return false
	}
}

func jitterReconnectDelay(base time.Duration) time.Duration {
	spread := base / 5
	if spread <= 0 {
		return base
	}
	return base - spread + time.Duration(rand.Int64N(int64(2*spread)+1))
}
