use std::time::Duration;

use hyper::{HeaderMap, StatusCode, header::HeaderValue};

use crate::{
    identity::{ApiKeySnapshot, ApiKeyStatus},
    quota::{Decision, Layer, Scope},
    usage::QuotaDetail,
};

pub(super) fn non_funding_policy_error(
    snapshot: &ApiKeySnapshot,
    model: &str,
    output_budget: i64,
) -> Option<(StatusCode, &'static str, &'static str)> {
    let config = &snapshot.config;
    match config.status {
        ApiKeyStatus::Active | ApiKeyStatus::QuotaExceeded => {}
        ApiKeyStatus::Disabled | ApiKeyStatus::Rotating => {
            return Some((StatusCode::FORBIDDEN, "apikey inactive", "apikey_inactive"));
        }
    }
    if !config.allows_authorized_model(model) {
        return Some((
            StatusCode::BAD_REQUEST,
            "model not available",
            "model_not_available",
        ));
    }
    if !config.allows_model(model) {
        return Some((
            StatusCode::BAD_REQUEST,
            "model not allowed for this api key",
            "model_not_allowed",
        ));
    }
    if config.max_output_tokens > 0 && output_budget > config.max_output_tokens {
        return Some((
            StatusCode::BAD_REQUEST,
            "max_output_tokens exceeds policy limit",
            "max_output_tokens_exceeded",
        ));
    }
    None
}

pub(super) fn funding_error(
    snapshot: &ApiKeySnapshot,
) -> Option<(StatusCode, &'static str, &'static str)> {
    let config = &snapshot.config;
    // Workspace supply admission atomically reserves administrator-allocated
    // USD budgets in Control Plane. Legacy wallet and rolling spend snapshots
    // must not reject a request before its fixed-period budget is checked.
    if config.workspace_supply_enabled {
        return None;
    }
    if config.status == ApiKeyStatus::QuotaExceeded {
        return Some((
            StatusCode::PAYMENT_REQUIRED,
            "API key quota is exhausted; review or increase the API key quota before retrying",
            "quota_exceeded",
        ));
    }
    if !config.balance_positive {
        return Some((
            StatusCode::PAYMENT_REQUIRED,
            "Workspace balance is insufficient; add funds or increase the credit limit before retrying",
            "insufficient_balance",
        ));
    }
    let spend = &snapshot.spend;
    let limits = &config.spend_limits;
    if limits.day_cents > 0 && spend.day_cents >= limits.day_cents {
        return Some((
            StatusCode::PAYMENT_REQUIRED,
            "API key daily spend limit reached; increase the limit or retry after it resets",
            "day_limit_reached",
        ));
    }
    if limits.d7_cents > 0 && spend.d7_cents >= limits.d7_cents {
        return Some((
            StatusCode::PAYMENT_REQUIRED,
            "API key rolling 7-day spend limit reached; increase the limit or retry after usage falls below it",
            "d7_limit_reached",
        ));
    }
    if limits.d30_cents > 0 && spend.d30_cents >= limits.d30_cents {
        return Some((
            StatusCode::PAYMENT_REQUIRED,
            "API key rolling 30-day spend limit reached; increase the limit or retry after usage falls below it",
            "d30_limit_reached",
        ));
    }
    None
}

pub(super) fn quota_layers(snapshot: &ApiKeySnapshot) -> Vec<Layer> {
    let config = &snapshot.config;
    let authority = format!("apikey:{}", snapshot.apikey_id);
    vec![
        Layer {
            scope: Scope::ApiKey,
            identity: authority.clone(),
            authority_identity: authority.clone(),
            generation: config.rate_limit_version,
            rpm_limit: config.limits.apikey_rpm,
            tpm_limit: config.limits.apikey_tpm,
            concurrency_limit: config.limits.apikey_concurrency,
        },
        Layer {
            scope: Scope::Workspace,
            identity: format!("workspace:{}", config.workspace_id),
            authority_identity: authority,
            generation: config.rate_limit_version,
            rpm_limit: config.limits.workspace_rpm,
            tpm_limit: config.limits.workspace_tpm,
            concurrency_limit: config.limits.workspace_concurrency,
        },
    ]
}

pub(super) fn quota_code(decision: &Decision) -> &'static str {
    use crate::quota::Dimension;
    match (decision.scope, decision.dimension) {
        (Some(Scope::ApiKey), Some(Dimension::Rpm)) => "api_key_rpm_exceeded",
        (Some(Scope::ApiKey), Some(Dimension::Tpm)) => "api_key_tpm_exceeded",
        (Some(Scope::ApiKey), Some(Dimension::Concurrency)) => "api_key_concurrency_exceeded",
        (Some(Scope::Workspace), Some(Dimension::Rpm)) => "workspace_rpm_exceeded",
        (Some(Scope::Workspace), Some(Dimension::Tpm)) => "workspace_tpm_exceeded",
        (Some(Scope::Workspace), Some(Dimension::Concurrency)) => "workspace_concurrency_exceeded",
        _ => "workspace_quota_exceeded",
    }
}

pub(super) fn decision_mode(decision: &Decision) -> &'static str {
    use crate::quota::DecisionMode;
    match decision.mode {
        DecisionMode::Allocated => "allocated",
        DecisionMode::Overdraft => "overdraft",
        DecisionMode::InputFallback => "input_fallback",
        DecisionMode::Rejected => "rejected",
    }
}

pub(super) fn decision_reason(decision: &Decision) -> &'static str {
    use crate::quota::EmergencyReason;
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

fn dimension_label(dimension: crate::quota::Dimension) -> &'static str {
    match dimension {
        crate::quota::Dimension::Rpm => "rpm",
        crate::quota::Dimension::Tpm => "tpm",
        crate::quota::Dimension::Concurrency => "concurrency",
    }
}

pub(super) fn quota_detail(
    decision: &Decision,
    layers: &[Layer],
    estimated_input: i64,
    code: &str,
) -> Option<QuotaDetail> {
    let (Some(scope_value), Some(dimension_value)) = (decision.scope, decision.dimension) else {
        return None;
    };
    let scope = scope_label(scope_value);
    let dimension = dimension_label(dimension_value);
    let layer = decision
        .scope
        .and_then(|scope| layers.iter().find(|layer| layer.scope == scope));
    let requested = match decision.dimension {
        Some(crate::quota::Dimension::Rpm | crate::quota::Dimension::Concurrency) => 1,
        Some(crate::quota::Dimension::Tpm) => estimated_input.max(0),
        None => 0,
    };
    let total_limit = layer.map_or(0, |layer| match decision.dimension {
        Some(crate::quota::Dimension::Rpm) => layer.rpm_limit,
        Some(crate::quota::Dimension::Tpm) => layer.tpm_limit,
        Some(crate::quota::Dimension::Concurrency) => layer.concurrency_limit,
        None => 0,
    });
    let usage = decision.usage.as_ref();
    Some(QuotaDetail {
        version: 1,
        code: code.to_owned(),
        reason: decision_reason(decision).to_owned(),
        scope: scope.to_owned(),
        dimension: dimension.to_owned(),
        requested,
        retry_after_seconds: decision.retry_after_seconds.max(1),
        generation: layer.map_or(0, |layer| layer.generation),
        source: usage.map_or_else(String::new, |_| "quota_coordinator".to_owned()),
        snapshot_at_ms: usage.map_or(0, |value| value.snapshot_at_ms),
        total_limit: usage.map_or(total_limit, |value| value.total_limit),
        current_usage: usage.map(|value| value.current_usage),
        observed_usage: usage.and_then(|value| value.observed_usage),
        available: usage.map(|value| value.available),
        reserved: usage.map(|value| value.reserved),
    })
}

pub(super) fn apply_quota_probe(
    headers: &mut HeaderMap,
    decision: &Decision,
    layers: &[Layer],
    quota_duration: Duration,
) {
    if let Ok(value) = HeaderValue::from_str(&format!(
        "gateway-quota;dur={:.3}",
        quota_duration.as_secs_f64() * 1_000.0
    )) {
        headers.append("server-timing", value);
    }
    let pairs = [
        ("x-tidemind-quota-mode", decision_mode(decision).to_owned()),
        (
            "x-tidemind-quota-reason",
            if decision_reason(decision).is_empty() {
                "none".to_owned()
            } else {
                decision_reason(decision).to_owned()
            },
        ),
    ];
    for (name, value) in pairs {
        if let Ok(value) = HeaderValue::from_str(&value) {
            headers.insert(name, value);
        }
    }
    if let Some(scope) = decision.scope {
        headers.insert(
            "x-tidemind-quota-scope",
            HeaderValue::from_static(match scope {
                Scope::ApiKey => "apikey",
                Scope::Workspace => "workspace",
            }),
        );
    }
    if let Some(dimension) = decision.dimension {
        headers.insert(
            "x-tidemind-quota-dimension",
            HeaderValue::from_static(match dimension {
                crate::quota::Dimension::Rpm => "rpm",
                crate::quota::Dimension::Tpm => "tpm",
                crate::quota::Dimension::Concurrency => "concurrency",
            }),
        );
    }
    for layer in layers {
        let prefix = match layer.scope {
            Scope::ApiKey => "x-tidemind-quota-apikey",
            Scope::Workspace => "x-tidemind-quota-workspace",
        };
        for (suffix, limit) in [
            ("rpm-limit", layer.rpm_limit),
            ("tpm-limit", layer.tpm_limit),
            ("concurrency-limit", layer.concurrency_limit),
        ] {
            let name = format!("{prefix}-{suffix}");
            if let (Ok(name), Ok(value)) = (
                hyper::header::HeaderName::from_bytes(name.as_bytes()),
                HeaderValue::from_str(&limit.to_string()),
            ) {
                headers.insert(name, value);
            }
        }
    }
}
