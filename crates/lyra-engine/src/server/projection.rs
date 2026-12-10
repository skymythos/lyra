//! Project internal lifecycle and native usage into existing public/private wire protocols.
use crate::engine::{EngineError, Event, Execution, RunResult};
use serde_json::{Value, json};

pub(super) fn snapshot(execution: &Execution) -> Value {
    let attempts: Vec<_> = execution.attempts.iter().map(|a| {
        let mut value = json!({"id":a.id,"role":a.role,"model":a.model,"status":a.status,"search_requested":a.search_requested,"started_at":a.started_at,"ended_at":a.ended_at});
        if !a.usage.provider.is_empty() { value["provider"] = json!(a.usage.provider); }
        if !a.usage.native.is_null() { value["usage"] = a.usage.native.clone(); }
        if !a.error_code.is_empty() { value["error_code"] = json!(a.error_code); }
        value
    }).collect();
    json!({"id":execution.id,"status":execution.status,"created_at":execution.created_at,"updated_at":execution.updated_at,"attempts":attempts})
}
pub(super) fn result(result: &RunResult) -> Value {
    let mut value = json!({"version":1,"execution":snapshot(&result.execution),"output":result.output,"metadata":result.metadata});
    if !result.reasoning.is_empty() {
        value["reasoning_content"] = json!(result.reasoning);
    }
    if !result.citations.is_empty() {
        value["citations"] = json!(result.citations);
    }
    if let Some(affinity) = &result.affinity {
        value["affinity"] = json!(affinity);
    }
    if !result.native_response.is_null() {
        value["native_response"] = result.native_response.clone();
    }
    if !result.native_stream_response.is_empty() {
        value["native_stream_response"] = json!(result.native_stream_response);
    }
    value
}
pub(super) fn progress(execution: &Execution, event: &Event) -> Value {
    let mut value = json!({"version":1,"execution_id":event.execution_id,"sequence":event.sequence,"type":event.event_type,"status":event.status,"occurred_at":event.occurred_at});
    if let Some(insight) = &event.insight {
        value["insight"] = json!(insight);
    }
    if let Some(a) = execution.attempts.iter().find(|a| a.id == event.attempt_id) {
        let mut attempt = json!({"id":a.id,"role":a.role,"model":a.model,"status":a.status,"started_at":a.started_at,"completed_at":a.ended_at});
        if !a.error_code.is_empty() {
            attempt["error_code"] = json!(a.error_code);
        }
        value["attempt"] = attempt;
    }
    value
}
pub(super) fn error_code(error: &EngineError) -> &'static str {
    match error {
        EngineError::InvalidRequest => "invalid_request",
        EngineError::SearchFailed => "search_failed",
        EngineError::ModelOutputLimitMissing => "model_output_limit_missing",
        EngineError::SessionConflict => "session_conflict",
        EngineError::SessionParentUnavailable => "session_parent_unavailable",
        EngineError::SessionStoreUnavailable => "session_store_unavailable",
        _ => "execution_failed",
    }
}
pub(super) fn error_status(error: &EngineError) -> axum::http::StatusCode {
    use axum::http::StatusCode;
    match error {
        EngineError::InvalidRequest => StatusCode::BAD_REQUEST,
        EngineError::SessionConflict | EngineError::SessionParentUnavailable => {
            StatusCode::CONFLICT
        }
        EngineError::SessionStoreUnavailable => StatusCode::SERVICE_UNAVAILABLE,
        _ => StatusCode::BAD_GATEWAY,
    }
}
pub(super) fn usage(execution: &Execution) -> (Value, bool) {
    let mut prompt = 0_i64;
    let mut completion = 0_i64;
    let mut total = 0_i64;
    for attempt in &execution.attempts {
        let native = &attempt.usage.native;
        if native.is_null() {
            continue;
        }
        if !native.is_object() {
            return (
                json!({"prompt_tokens":prompt,"completion_tokens":completion,"total_tokens":total}),
                false,
            );
        }
        let p = usage_number(
            native,
            &["prompt_tokens", "input_tokens", "promptTokenCount"],
        );
        let c = usage_number(
            native,
            &["completion_tokens", "output_tokens", "candidatesTokenCount"],
        );
        let mut t = usage_number(native, &["total_tokens", "totalTokenCount"]);
        if t == 0 {
            t = p.wrapping_add(c);
        }
        if p < 0 || c < 0 || t < 0 {
            return (
                json!({"prompt_tokens":prompt,"completion_tokens":completion,"total_tokens":total}),
                false,
            );
        }
        prompt = prompt.wrapping_add(p);
        completion = completion.wrapping_add(c);
        total = total.wrapping_add(t);
    }
    (
        json!({"prompt_tokens":prompt,"completion_tokens":completion,"total_tokens":total}),
        true,
    )
}
fn usage_number(value: &Value, names: &[&str]) -> i64 {
    names
        .iter()
        .find_map(|name| value[*name].as_i64().filter(|v| *v != 0))
        .unwrap_or_default()
}
pub(super) fn native_usage(path: &str, usage: &Value) -> Value {
    if path == "/v1/messages" {
        json!({"input_tokens":usage["prompt_tokens"],"output_tokens":usage["completion_tokens"]})
    } else if path == "/v1/responses" {
        json!({"input_tokens":usage["prompt_tokens"],"output_tokens":usage["completion_tokens"],"total_tokens":usage["total_tokens"]})
    } else {
        usage.clone()
    }
}
fn metadata(result: &RunResult, session: &str) -> Value {
    let models: Vec<_> = result
        .execution
        .attempts
        .iter()
        .map(|a| json!({"role":a.role,"model":a.model,"status":a.status}))
        .collect();
    let mut value = json!({"execution_id":result.execution.id,"status":result.execution.status,"attempt_count":models.len(),"participating_models":models,"routing":result.metadata});
    if !session.is_empty() {
        value["session_id"] = json!(session);
    }
    value
}
pub(super) fn public_json(
    path: &str,
    model: &str,
    result: &RunResult,
    usage: &Value,
    session: &str,
) -> Value {
    let mut value = if result.native_response.is_object() {
        result.native_response.clone()
    } else {
        let id = &result.execution.id;
        match path {
            "/v1/responses" => projected_response(result, model),
            "/v1/messages" => {
                json!({"id":id,"type":"message","role":"assistant","model":model,"content":[{"type":"text","text":result.output}],"stop_reason":"end_turn","stop_sequence":null})
            }
            _ => {
                json!({"id":id,"object":"chat.completion","created":result.execution.created_at.timestamp(),"model":model,"choices":[{"index":0,"message":{"role":"assistant","content":result.output,"reasoning_content":result.reasoning},"finish_reason":"stop"}]})
            }
        }
    };
    value["model"] = json!(model);
    value["usage"] = native_usage(path, usage);
    value["lyra"] = metadata(result, session);
    value
}

fn projected_response(result: &RunResult, model: &str) -> Value {
    let id = &result.execution.id;
    let (status, items, details) = if let Some(details) = &result.responses_incomplete_details {
        let mut items = Vec::new();
        if !result.reasoning.is_empty() {
            items.push(json!({"id":format!("{id}_reasoning"),"type":"reasoning","summary":[{"type":"summary_text","text":result.reasoning}]}));
        }
        if !result.output.is_empty() {
            items.push(response_message(id, "incomplete", &result.output));
        }
        ("incomplete", items, Some(details))
    } else {
        (
            "completed",
            vec![response_message(id, "completed", &result.output)],
            None,
        )
    };
    let mut response = json!({"id":id,"object":"response","created_at":result.execution.created_at.timestamp(),"status":status,"model":model,"output":items,"output_text":result.output});
    if let Some(details) = details {
        response["incomplete_details"] = details.clone();
    }
    response
}
fn response_message(id: &str, status: &str, output: &str) -> Value {
    json!({"id":format!("{id}_message"),"type":"message","role":"assistant","status":status,"content":[{"type":"output_text","text":output,"annotations":[]}]})
}
