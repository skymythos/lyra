use super::*;
use serde_json::Value;
use std::{
    io::{self, Write},
    sync::{Arc, Mutex},
};

#[derive(Clone, Default)]
struct Capture(Arc<Mutex<Vec<u8>>>);
impl Write for Capture {
    fn write(&mut self, bytes: &[u8]) -> io::Result<usize> {
        self.0.lock().unwrap().extend_from_slice(bytes);
        Ok(bytes.len())
    }
    fn flush(&mut self) -> io::Result<()> {
        Ok(())
    }
}

fn captured_record(invocation: &Invocation, error: Option<&EngineError>) -> (Value, String) {
    let capture = Capture::default();
    let writer = capture.clone();
    let subscriber = tracing_subscriber::fmt()
        .json()
        .flatten_event(true)
        .without_time()
        .with_max_level(tracing::Level::INFO)
        .with_writer(move || writer.clone())
        .finish();
    tracing::subscriber::with_default(subscriber, || {
        AttemptLog::new(invocation).finish(error);
    });
    let text = String::from_utf8(capture.0.lock().unwrap().clone()).unwrap();
    let records: Vec<Value> = text
        .lines()
        .map(|line| serde_json::from_str(line).unwrap())
        .collect();
    assert_eq!(records.len(), 1);
    (records.into_iter().next().unwrap(), text)
}

fn invocation() -> Invocation {
    Invocation {
        parent_request_id: "request-fixture".into(),
        execution_id: "execution-fixture".into(),
        attempt_id: "attempt-fixture".into(),
        model: "model-fixture".into(),
        protocol: "openai_chat_completions".into(),
        input: "prompt-secret-do-not-log".into(),
        delegation: "credential-secret-do-not-log".into(),
        ..Default::default()
    }
}

#[test]
fn completion_logs_keep_scalar_identity_and_exclude_transient_secrets() {
    let invocation = invocation();
    let error = EngineError::Invocation("response-secret-do-not-log".into());
    for error in [None, Some(&error)] {
        let (record, text) = captured_record(&invocation, error);
        for (key, expected) in [
            ("msg", "lyra model invocation finished"),
            ("service", "lyra-engine"),
            ("request_id", "request-fixture"),
            ("root_request_id", "request-fixture"),
            ("execution_id", "execution-fixture"),
            ("attempt_id", "attempt-fixture"),
            ("call_id", "attempt-fixture"),
            ("model", "model-fixture"),
            ("role", invocation.role.as_str()),
            ("protocol", "openai_chat_completions"),
        ] {
            assert_eq!(record[key], expected, "{key}");
        }
        assert_eq!(record["correlation_trusted"], true);
        assert_eq!(record["correlation_limited"], false);
        assert!(record["duration_ms"].is_u64());
        assert_eq!(
            record["level"],
            if error.is_some() { "ERROR" } else { "INFO" }
        );
        assert_eq!(
            record["outcome"],
            if error.is_some() {
                "failed"
            } else {
                "completed"
            }
        );
        for secret in [
            "prompt-secret-do-not-log",
            "credential-secret-do-not-log",
            "response-secret-do-not-log",
        ] {
            assert!(!text.contains(secret));
        }
    }
}

#[test]
fn completion_logs_preserve_cancel_timeout_and_invocation_error_kinds() {
    for (error, kind) in [
        (EngineError::Cancelled, "request_cancelled"),
        (EngineError::DeadlineExceeded, "request_timeout"),
        (
            EngineError::Invocation("private reason".into()),
            "gateway_invocation_failed",
        ),
    ] {
        let (record, _) = captured_record(&invocation(), Some(&error));
        assert_eq!(record["level"], "ERROR");
        assert_eq!(record["outcome"], "failed");
        assert_eq!(record["error_kind"], kind);
    }
    let (record, _) = captured_record(&invocation(), None);
    assert_eq!(record["error_kind"], "");
}

#[test]
fn completion_logs_reject_unsafe_scalar_values_without_truncating() {
    let mut invocation = invocation();
    invocation.parent_request_id = "a".repeat(ID_BYTES);
    invocation.execution_id = "b".repeat(ID_BYTES);
    invocation.attempt_id = "c".repeat(ID_BYTES);
    invocation.model = "d".repeat(LABEL_BYTES);
    let (record, _) = captured_record(&invocation, None);
    assert_eq!(record["request_id"], invocation.parent_request_id);
    assert_eq!(record["execution_id"], invocation.execution_id);
    assert_eq!(record["attempt_id"], invocation.attempt_id);
    assert_eq!(record["model"], invocation.model);
    assert_eq!(record["correlation_limited"], false);

    invocation.parent_request_id.push('a');
    invocation.execution_id = " leading-space".into();
    invocation.attempt_id = "control\ncharacter".into();
    invocation.model = "界".repeat(LABEL_BYTES / "界".len() + 1);
    let (record, _) = captured_record(&invocation, None);
    for key in [
        "request_id",
        "root_request_id",
        "execution_id",
        "attempt_id",
        "call_id",
        "model",
    ] {
        assert_eq!(record[key], "", "{key}");
    }
    assert_eq!(record["correlation_trusted"], false);
    assert_eq!(record["correlation_limited"], true);
}
