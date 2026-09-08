use std::time::Duration;

use super::{Decision, Dimension, Layer, Scope};

pub(crate) struct RejectionLogContext<'a> {
    pub request_kind: &'static str,
    pub request_id: &'a str,
    pub workspace_id: &'a str,
    pub api_key_id: &'a str,
    pub request_path: &'a str,
    pub model: &'a str,
    pub estimated_input_tokens: i64,
    pub requested_output_tokens: i64,
}

#[derive(Debug, Eq, PartialEq)]
struct RejectionDiagnostic {
    requested: i64,
    configured_threshold: i64,
    current_value: i64,
    threshold: i64,
    available: i64,
    reserved: i64,
    value_source: &'static str,
    coordinator_snapshot_available: bool,
    coordinator_current_value: i64,
    coordinator_threshold: i64,
    coordinator_available: i64,
    coordinator_reserved: i64,
    coordinator_observed_available: bool,
    coordinator_observed_value: i64,
    coordinator_snapshot_at_ms: i64,
    local_snapshot_available: bool,
    local_current_value: i64,
    local_threshold: i64,
    local_available: i64,
    local_overdraft_available: i64,
}

pub(crate) fn log_rejection(
    context: RejectionLogContext<'_>,
    decision: &Decision,
    layers: &[Layer],
    admission_tokens: i64,
    duration: Duration,
) {
    let diagnostic = rejection_diagnostic(decision, layers, admission_tokens);
    tracing::warn!(
        target: "gateway.quota.rejection",
        request_kind = context.request_kind,
        request_id = context.request_id,
        workspace_id = context.workspace_id,
        api_key_id = context.api_key_id,
        request_path = context.request_path,
        model = context.model,
        estimated_tokens = context.estimated_input_tokens,
        requested_output_tokens = context.requested_output_tokens,
        quota_generation = matching_layer(decision, layers).map_or(0, |layer| layer.generation),
        quota_admission_duration_ms = duration.as_secs_f64() * 1_000.0,
        quota_reason = reason_label(decision),
        quota_scope = decision.scope.map_or("", scope_label),
        quota_dimension = decision.dimension.map_or("", dimension_label),
        retry_after_seconds = decision.retry_after_seconds.max(1),
        quota_requested = diagnostic.requested,
        quota_current_value = diagnostic.current_value,
        quota_threshold = diagnostic.threshold,
        quota_available = diagnostic.available,
        quota_reserved = diagnostic.reserved,
        quota_value_source = diagnostic.value_source,
        quota_configured_threshold = diagnostic.configured_threshold,
        quota_coordinator_snapshot_available = diagnostic.coordinator_snapshot_available,
        quota_coordinator_current_value = diagnostic.coordinator_current_value,
        quota_coordinator_threshold = diagnostic.coordinator_threshold,
        quota_coordinator_available = diagnostic.coordinator_available,
        quota_coordinator_reserved = diagnostic.coordinator_reserved,
        quota_coordinator_observed_available = diagnostic.coordinator_observed_available,
        quota_coordinator_observed_value = diagnostic.coordinator_observed_value,
        quota_coordinator_snapshot_at_ms = diagnostic.coordinator_snapshot_at_ms,
        quota_local_snapshot_available = diagnostic.local_snapshot_available,
        quota_local_current_value = diagnostic.local_current_value,
        quota_local_threshold = diagnostic.local_threshold,
        quota_local_available = diagnostic.local_available,
        quota_local_overdraft_available = diagnostic.local_overdraft_available,
        quota_usage = ?decision.usage,
        quota_local_usage = ?decision.local_usage,
        "local quota rejected request"
    );
}

fn rejection_diagnostic(
    decision: &Decision,
    layers: &[Layer],
    admission_tokens: i64,
) -> RejectionDiagnostic {
    let configured_threshold =
        matching_layer(decision, layers).map_or(0, |layer| match decision.dimension {
            Some(Dimension::Rpm) => layer.rpm_limit,
            Some(Dimension::Tpm) => layer.tpm_limit,
            Some(Dimension::Concurrency) => layer.concurrency_limit,
            None => 0,
        });
    let requested = match decision.dimension {
        Some(Dimension::Rpm | Dimension::Concurrency) => 1,
        Some(Dimension::Tpm) => admission_tokens.max(0),
        None => 0,
    };
    let coordinator = decision.usage.as_ref();
    let local = decision.local_usage.as_ref();
    let (current_value, threshold, available, reserved, value_source) =
        if let Some(usage) = coordinator {
            (
                usage.current_usage,
                usage.total_limit,
                usage.available,
                usage.reserved,
                "quota_coordinator",
            )
        } else if let Some(usage) = local {
            (
                usage.current_value,
                usage.threshold,
                usage.available,
                0,
                "gateway_local",
            )
        } else {
            (0, configured_threshold, 0, 0, "unavailable")
        };
    RejectionDiagnostic {
        requested,
        configured_threshold,
        current_value,
        threshold,
        available,
        reserved,
        value_source,
        coordinator_snapshot_available: coordinator.is_some(),
        coordinator_current_value: coordinator.map_or(0, |usage| usage.current_usage),
        coordinator_threshold: coordinator.map_or(0, |usage| usage.total_limit),
        coordinator_available: coordinator.map_or(0, |usage| usage.available),
        coordinator_reserved: coordinator.map_or(0, |usage| usage.reserved),
        coordinator_observed_available: coordinator
            .is_some_and(|usage| usage.observed_usage.is_some()),
        coordinator_observed_value: coordinator
            .and_then(|usage| usage.observed_usage)
            .unwrap_or(0),
        coordinator_snapshot_at_ms: coordinator.map_or(0, |usage| usage.snapshot_at_ms),
        local_snapshot_available: local.is_some(),
        local_current_value: local.map_or(0, |usage| usage.current_value),
        local_threshold: local.map_or(0, |usage| usage.threshold),
        local_available: local.map_or(0, |usage| usage.available),
        local_overdraft_available: local.map_or(0, |usage| usage.overdraft_available),
    }
}

fn matching_layer<'a>(decision: &Decision, layers: &'a [Layer]) -> Option<&'a Layer> {
    decision
        .scope
        .and_then(|scope| layers.iter().find(|layer| layer.scope == scope))
}

fn reason_label(decision: &Decision) -> &'static str {
    use super::EmergencyReason;
    match decision.reason {
        None => "",
        Some(EmergencyReason::InsufficientCapacity) => "insufficient_capacity",
        Some(EmergencyReason::GenerationMismatch) => "generation_mismatch",
        Some(EmergencyReason::GrantExpired) => "grant_expired",
        Some(EmergencyReason::InvalidLayer) => "invalid_layer",
    }
}

fn scope_label(scope: Scope) -> &'static str {
    match scope {
        Scope::ApiKey => "apikey",
        Scope::Workspace => "workspace",
    }
}

fn dimension_label(dimension: Dimension) -> &'static str {
    match dimension {
        Dimension::Rpm => "rpm",
        Dimension::Tpm => "tpm",
        Dimension::Concurrency => "concurrency",
    }
}

#[cfg(test)]
mod tests {
    use std::{
        io::{self, Write},
        sync::{Arc, Mutex},
    };

    use tracing_subscriber::fmt::MakeWriter;

    use super::*;
    use crate::quota::{DecisionMode, EmergencyReason, LocalUsageSnapshot, ResourceUsageSnapshot};

    #[derive(Clone, Default)]
    struct Capture(Arc<Mutex<Vec<u8>>>);

    struct CaptureWriter(Arc<Mutex<Vec<u8>>>);

    impl<'writer> MakeWriter<'writer> for Capture {
        type Writer = CaptureWriter;

        fn make_writer(&'writer self) -> Self::Writer {
            CaptureWriter(Arc::clone(&self.0))
        }
    }

    impl Write for CaptureWriter {
        fn write(&mut self, bytes: &[u8]) -> io::Result<usize> {
            self.0
                .lock()
                .expect("capture lock")
                .extend_from_slice(bytes);
            Ok(bytes.len())
        }

        fn flush(&mut self) -> io::Result<()> {
            Ok(())
        }
    }

    fn rejected_tpm_decision(usage: Option<ResourceUsageSnapshot>) -> Decision {
        Decision {
            mode: DecisionMode::Rejected,
            reason: Some(EmergencyReason::InsufficientCapacity),
            scope: Some(Scope::Workspace),
            dimension: Some(Dimension::Tpm),
            retry_after_seconds: 40,
            usage,
            local_usage: Some(LocalUsageSnapshot {
                current_value: 100,
                threshold: 100,
                available: 0,
                overdraft_available: 0,
            }),
        }
    }

    #[test]
    fn coordinator_values_are_primary_but_local_grant_remains_visible() {
        let decision = rejected_tpm_decision(Some(ResourceUsageSnapshot {
            total_limit: 200_000,
            current_usage: 89_136,
            observed_usage: Some(157_800),
            available: 110_864,
            reserved: 44_979,
            snapshot_at_ms: 1_786_908_000_000,
        }));
        let layers = [Layer {
            scope: Scope::Workspace,
            identity: "workspace-1".into(),
            authority_identity: "apikey:1".into(),
            generation: 40,
            rpm_limit: 0,
            tpm_limit: 200_000,
            concurrency_limit: 0,
        }];

        let diagnostic = rejection_diagnostic(&decision, &layers, 131_594);

        assert_eq!(diagnostic.current_value, 89_136);
        assert_eq!(diagnostic.threshold, 200_000);
        assert_eq!(diagnostic.value_source, "quota_coordinator");
        assert_eq!(diagnostic.local_current_value, 100);
        assert_eq!(diagnostic.local_threshold, 100);
    }

    #[test]
    fn structured_log_always_contains_current_and_threshold() {
        let capture = Capture::default();
        let subscriber = tracing_subscriber::fmt()
            .event_format(crate::logging::GoGatewayJson)
            .with_writer(capture.clone())
            .finish();
        let decision = rejected_tpm_decision(None);
        let layers = [Layer {
            scope: Scope::Workspace,
            identity: "workspace-1".into(),
            authority_identity: "apikey:1".into(),
            generation: 40,
            rpm_limit: 0,
            tpm_limit: 200_000,
            concurrency_limit: 0,
        }];

        tracing::subscriber::with_default(subscriber, || {
            log_rejection(
                RejectionLogContext {
                    request_kind: "public_llm",
                    request_id: "request-1",
                    workspace_id: "workspace-1",
                    api_key_id: "key-1",
                    request_path: "/v1/chat/completions",
                    model: "model-1",
                    estimated_input_tokens: 1_000,
                    requested_output_tokens: 2_000,
                },
                &decision,
                &layers,
                3_000,
                Duration::from_millis(2),
            );
        });

        let bytes = capture.0.lock().expect("capture lock").clone();
        let value: serde_json::Value = serde_json::from_slice(&bytes).expect("valid JSON log");
        let fields = value.as_object().expect("top-level Gateway log fields");
        assert_eq!(fields["logger"], "gateway.quota.rejection");
        assert_eq!(fields["request_kind"], "public_llm");
        assert_eq!(fields["quota_current_value"], 100);
        assert_eq!(fields["quota_threshold"], 100);
        assert_eq!(fields["quota_value_source"], "gateway_local");
        assert_eq!(fields["quota_configured_threshold"], 200_000);
        assert_eq!(fields["quota_requested"], 3_000);
    }
}
