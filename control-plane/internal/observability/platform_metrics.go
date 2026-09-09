package observability

import (
	"net/http"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const (
	namespace                 = "gateway_control_plane"
	subsystem                 = "billing_finalized"
	backgroundWorkerSubsystem = "background_workers"
)

// PlatformMetrics owns a process-local registry for Prometheus pull scraping.
// It intentionally does not use the global registerer so tests and multiple
// app instances cannot collide.
type PlatformMetrics struct {
	registry *prometheus.Registry

	consumerEnabled     prometheus.Gauge
	consumerConnected   prometheus.Gauge
	connectionAttempts  *prometheus.CounterVec
	disconnects         prometheus.Counter
	messages            *prometheus.CounterVec
	messageDuration     *prometheus.HistogramVec
	processingResults   *prometheus.CounterVec
	acknowledgements    *prometheus.CounterVec
	consumerLastSuccess prometheus.Gauge
	lastSettled         prometheus.Gauge

	workerActiveMembers  prometheus.Gauge
	workerMembershipOpen prometheus.Gauge
	workerRefreshes      *prometheus.CounterVec
	workerChanges        prometheus.Counter
	workerRuns           *prometheus.CounterVec
	workerItems          *prometheus.CounterVec
	workerDuration       *prometheus.HistogramVec
	workerLastSuccess    *prometheus.GaugeVec
}

func NewPlatformMetrics() *PlatformMetrics {
	m := &PlatformMetrics{
		registry: prometheus.NewRegistry(),
		consumerEnabled: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: namespace, Subsystem: subsystem, Name: "consumer_enabled",
			Help: "Whether the APIGO billing.finalized consumer is enabled by configuration.",
		}),
		consumerConnected: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: namespace, Subsystem: subsystem, Name: "consumer_connected",
			Help: "Whether this Platform process currently has an active billing.finalized consumer session.",
		}),
		connectionAttempts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: subsystem, Name: "connection_attempts_total",
			Help: "RabbitMQ consumer connection attempts by result.",
		}, []string{"result"}),
		disconnects: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: subsystem, Name: "disconnects_total",
			Help: "Established RabbitMQ consumer sessions that ended unexpectedly.",
		}),
		messages: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: subsystem, Name: "messages_total",
			Help: "billing.finalized deliveries by domain processing outcome.",
		}, []string{"outcome"}),
		messageDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: namespace, Subsystem: subsystem, Name: "message_processing_duration_seconds",
			Help:    "Duration of billing.finalized domain processing by outcome.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5},
		}, []string{"outcome"}),
		processingResults: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: subsystem, Name: "processing_results_total",
			Help: "billing.finalized business processing results using a closed low-cardinality result set.",
		}, []string{"result"}),
		acknowledgements: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: subsystem, Name: "acknowledgements_total",
			Help: "RabbitMQ acknowledgement operations by action and result.",
		}, []string{"action", "result"}),
		consumerLastSuccess: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: namespace, Subsystem: subsystem, Name: "consumer_last_success_timestamp_seconds",
			Help: "Unix timestamp of the latest billing.finalized delivery successfully processed and acknowledged.",
		}),
		lastSettled: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: namespace, Subsystem: subsystem, Name: "last_settled_timestamp_seconds",
			Help: "Unix timestamp of the latest billing.finalized event that created a new settlement.",
		}),
		workerActiveMembers: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: namespace, Subsystem: backgroundWorkerSubsystem, Name: "active_members",
			Help: "Active Platform process members in this process's latest healthy Redis view.",
		}),
		workerMembershipOpen: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: namespace, Subsystem: backgroundWorkerSubsystem, Name: "membership_fail_open",
			Help: "Whether this process currently executes Workspace workers in fail-open mode.",
		}),
		workerRefreshes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: backgroundWorkerSubsystem, Name: "membership_refresh_total",
			Help: "Redis membership refresh attempts by bounded result.",
		}, []string{"result"}),
		workerChanges: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: backgroundWorkerSubsystem, Name: "membership_changes_total",
			Help: "Membership-view or fail-open ownership transitions observed by this process.",
		}),
		workerRuns: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: backgroundWorkerSubsystem, Name: "runs_total",
			Help: "Workspace-scoped worker runs by bounded worker, trigger and outcome.",
		}, []string{"worker", "trigger", "outcome"}),
		workerItems: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace, Subsystem: backgroundWorkerSubsystem, Name: "items_total",
			Help: "Workspace-scoped worker item totals by bounded worker and result.",
		}, []string{"worker", "result"}),
		workerDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: namespace, Subsystem: backgroundWorkerSubsystem, Name: "run_duration_seconds",
			Help:    "Workspace-scoped worker run duration.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 15, 60},
		}, []string{"worker"}),
		workerLastSuccess: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: namespace, Subsystem: backgroundWorkerSubsystem, Name: "last_success_timestamp_seconds",
			Help: "Unix timestamp of the latest successful or no-work run by Workspace-scoped worker.",
		}, []string{"worker"}),
	}
	m.registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.consumerEnabled,
		m.consumerConnected,
		m.connectionAttempts,
		m.disconnects,
		m.messages,
		m.messageDuration,
		m.processingResults,
		m.acknowledgements,
		m.consumerLastSuccess,
		m.lastSettled,
		m.workerActiveMembers,
		m.workerMembershipOpen,
		m.workerRefreshes,
		m.workerChanges,
		m.workerRuns,
		m.workerItems,
		m.workerDuration,
		m.workerLastSuccess,
	)
	m.initializeClosedLabelSeries()
	return m
}

func (m *PlatformMetrics) initializeClosedLabelSeries() {
	for _, result := range []string{"success", "failure"} {
		m.connectionAttempts.WithLabelValues(result)
	}
	for _, outcome := range []string{"success", "permanent_failure", "temporary_failure"} {
		m.messages.WithLabelValues(outcome)
		m.messageDuration.WithLabelValues(outcome)
	}
	for _, result := range []string{"settled", "captured", "duplicate", "request_not_found", "invalid_message", "permanent_failure", "temporary_failure"} {
		m.processingResults.WithLabelValues(result)
	}
	for _, action := range []string{"ack", "nack_drop", "nack_requeue"} {
		for _, result := range []string{"success", "failure"} {
			m.acknowledgements.WithLabelValues(action, result)
		}
	}
	for _, result := range []string{"success", "failure"} {
		m.workerRefreshes.WithLabelValues(result)
	}
	for _, worker := range []string{"usage_aggregator", "subscription_expiry", "stripe_customer_backfill", "unknown"} {
		m.workerLastSuccess.WithLabelValues(worker)
		m.workerDuration.WithLabelValues(worker)
		for _, result := range []string{"scanned", "owned", "skipped", "processed", "produced", "noop", "failed"} {
			m.workerItems.WithLabelValues(worker, result)
		}
	}
}

func (m *PlatformMetrics) SetWorkerMembership(activeMembers int, failOpen bool) {
	if m == nil {
		return
	}
	if activeMembers < 0 {
		activeMembers = 0
	}
	m.workerActiveMembers.Set(float64(activeMembers))
	m.workerMembershipOpen.Set(boolFloat(failOpen))
}

func (m *PlatformMetrics) ObserveWorkerMembershipRefresh(result string) {
	if m != nil {
		m.workerRefreshes.WithLabelValues(operationResult(result)).Inc()
	}
}

func (m *PlatformMetrics) ObserveWorkerMembershipChange() {
	if m != nil {
		m.workerChanges.Inc()
	}
}

func (m *PlatformMetrics) ObserveWorkspaceWorkerRun(run biz.WorkspaceWorkerRun) {
	if m == nil {
		return
	}
	worker := workspaceWorkerName(run.Worker)
	trigger := workspaceWorkerTrigger(run.Trigger)
	outcome := workspaceWorkerOutcome(run.Outcome)
	m.workerRuns.WithLabelValues(worker, trigger, outcome).Inc()
	for result, value := range map[string]int{
		"scanned": run.Scanned, "owned": run.Owned, "skipped": run.Skipped,
		"processed": run.Processed, "produced": run.Produced, "noop": run.Noop, "failed": run.Failed,
	} {
		if value > 0 {
			m.workerItems.WithLabelValues(worker, result).Add(float64(value))
		}
	}
	m.workerDuration.WithLabelValues(worker).Observe(run.Duration.Seconds())
	if outcome == "success" || outcome == "no_work" {
		m.workerLastSuccess.WithLabelValues(worker).SetToCurrentTime()
	}
}

func (m *PlatformMetrics) Handler() http.Handler {
	if m == nil {
		return http.NotFoundHandler()
	}
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

func (m *PlatformMetrics) SetBillingConsumerEnabled(enabled bool) {
	if m == nil {
		return
	}
	m.consumerEnabled.Set(boolFloat(enabled))
}

func (m *PlatformMetrics) SetBillingConsumerConnected(connected bool) {
	if m == nil {
		return
	}
	m.consumerConnected.Set(boolFloat(connected))
}

func (m *PlatformMetrics) ObserveBillingConnection(result string) {
	if m == nil {
		return
	}
	m.connectionAttempts.WithLabelValues(connectionResult(result)).Inc()
}

func (m *PlatformMetrics) ObserveBillingDisconnect() {
	if m != nil {
		m.disconnects.Inc()
	}
}

func (m *PlatformMetrics) ObserveBillingDelivery(outcome string, duration time.Duration) {
	if m == nil {
		return
	}
	outcome = deliveryOutcome(outcome)
	m.messages.WithLabelValues(outcome).Inc()
	m.messageDuration.WithLabelValues(outcome).Observe(duration.Seconds())
}

func (m *PlatformMetrics) ObserveBillingProcessingResult(result string) {
	if m == nil {
		return
	}
	result = billingProcessingResult(result)
	m.processingResults.WithLabelValues(result).Inc()
	if result == "settled" {
		m.lastSettled.SetToCurrentTime()
	}
}

func (m *PlatformMetrics) ObserveBillingAcknowledgement(action, result string) {
	if m == nil {
		return
	}
	action = acknowledgementAction(action)
	result = operationResult(result)
	m.acknowledgements.WithLabelValues(action, result).Inc()
	if action == "ack" && result == "success" {
		m.consumerLastSuccess.SetToCurrentTime()
	}
}

func boolFloat(value bool) float64 {
	if value {
		return 1
	}
	return 0
}

func connectionResult(value string) string {
	if value == "success" {
		return value
	}
	return "failure"
}

func deliveryOutcome(value string) string {
	switch value {
	case "success", "permanent_failure", "temporary_failure":
		return value
	default:
		return "temporary_failure"
	}
}

func billingProcessingResult(value string) string {
	switch value {
	case "settled", "captured", "unavailable", "duplicate", "request_not_found", "invalid_message", "permanent_failure", "temporary_failure":
		return value
	default:
		return "temporary_failure"
	}
}

func acknowledgementAction(value string) string {
	switch value {
	case "ack", "nack_drop", "nack_requeue":
		return value
	default:
		return "nack_requeue"
	}
}

func operationResult(value string) string {
	if value == "success" {
		return value
	}
	return "failure"
}

func workspaceWorkerName(value string) string {
	switch value {
	case "usage_aggregator", "subscription_expiry", "stripe_customer_backfill":
		return value
	default:
		return "unknown"
	}
}

func workspaceWorkerTrigger(value string) string {
	switch value {
	case "startup", "schedule", "membership_change", "manual":
		return value
	default:
		return "manual"
	}
}

func workspaceWorkerOutcome(value string) string {
	switch value {
	case "success", "no_work", "partial_failure", "failure":
		return value
	default:
		return "failure"
	}
}
