use serde_json::{Value, json};

use super::super::super::convert_request;
use super::super::{AdapterKind, StreamAdapter};

fn adapter() -> StreamAdapter {
    let request = json!({"model":"public","messages":[{"role":"user","content":"Look this up"}],
        "thinking":{"type":"adaptive"},"output_config":{"effort":"low"},
        "max_tokens":512,"stream":true,"tools":[{"name":"lookup","input_schema":{"type":"object","properties":{}}}]});
    let context = convert_request(
        AdapterKind::MessagesToResponses,
        &serde_json::to_vec(&request).unwrap(),
    )
    .unwrap()
    .response_context;
    let mut adapter = StreamAdapter::new(AdapterKind::MessagesToResponses, context).unwrap();
    adapter.set_public_model("public");
    adapter
}

fn named(kind: &str, value: Value) -> String {
    format!("event: {kind}\ndata: {value}\n\n")
}

fn start() -> String {
    format!(
        "{}{}",
        named(
            "response.created",
            json!({"type":"response.created","sequence_number":0,"response":{"id":"resp_a","model":"upstream","status":"in_progress"}})
        ),
        named(
            "response.in_progress",
            json!({"type":"response.in_progress","sequence_number":1,"response":{"id":"resp_a","model":"upstream","status":"in_progress"}})
        )
    )
}

fn response(output: Value) -> Value {
    json!({"object":"response","id":"resp_a","model":"upstream","status":"completed","output":output,
        "usage":{"input_tokens":12,"output_tokens":7,"total_tokens":19,
            "input_tokens_details":{"cached_tokens":4,"cache_write_tokens":2},"output_tokens_details":{"reasoning_tokens":3}}})
}

fn completed(value: Value) -> String {
    named(
        "response.completed",
        json!({"type":"response.completed","sequence_number":10,"response":value}),
    )
}

fn tool() -> Value {
    json!({"type":"function_call","id":"fc_item","status":"completed","call_id":"call_1","name":"lookup","arguments":"{}"})
}

#[test]
fn messages_to_responses_stream_buffers_and_emits_tool_only_at_terminal() {
    let mut adapter = adapter();
    let prefix = format!(
        "{}{}{}{}{}{}{}",
        start(),
        named(
            "response.output_item.added",
            json!({"type":"response.output_item.added","sequence_number":2,"output_index":0,"item":{"id":"rs","type":"reasoning","summary":[],"encrypted_content":"opaque-test-only"}})
        ),
        named(
            "response.output_item.done",
            json!({"type":"response.output_item.done","sequence_number":3,"output_index":0,"item":{"id":"rs","type":"reasoning","summary":[],"encrypted_content":"opaque-test-only"}})
        ),
        named(
            "response.output_item.added",
            json!({"type":"response.output_item.added","sequence_number":4,"output_index":1,"item":{"id":"fc_item","type":"function_call","call_id":"call_1","name":"lookup","arguments":""}})
        ),
        named(
            "response.function_call_arguments.delta",
            json!({"type":"response.function_call_arguments.delta","sequence_number":5,"output_index":1,"item_id":"fc_item","delta":"{}"})
        ),
        named(
            "response.function_call_arguments.done",
            json!({"type":"response.function_call_arguments.done","sequence_number":6,"output_index":1,"item_id":"fc_item","arguments":"{}"})
        ),
        named(
            "response.output_item.done",
            json!({"type":"response.output_item.done","sequence_number":7,"output_index":1,"item":tool()})
        )
    );
    let first = adapter.push(prefix.as_bytes()).unwrap();
    assert!(first.events.is_empty());
    assert!(!first.terminal);
    let terminal = completed(response(
        json!([{"type":"reasoning","id":"rs","summary":[],"encrypted_content":"opaque-test-only"},tool()]),
    ));
    let result = adapter.push(terminal.as_bytes()).unwrap();
    adapter.finish().unwrap();
    assert!(result.terminal && result.usage_verified);
    assert_eq!(
        result.native_usage["input_tokens_details"]["cached_tokens"],
        4
    );
    assert_eq!(result.response_model.as_deref(), Some("upstream"));
    let emitted = std::str::from_utf8(&result.events).unwrap();
    assert!(emitted.contains("event: message_start"));
    assert!(emitted.contains("event: message_stop"));
    assert!(emitted.contains("\"type\":\"tool_use\""));
    assert!(emitted.contains("\"model\":\"public\""));
    assert!(!emitted.contains("upstream"));
    assert!(!emitted.contains("reasoning"));
    assert!(!emitted.contains("opaque-test-only"));
    let mut unfinished = tool();
    unfinished["status"] = json!("in_progress");
    let bad = named(
        "response.output_item.done",
        json!({"type":"response.output_item.done","output_index":0,"item":unfinished}),
    );
    assert!(self::adapter().push(bad.as_bytes()).is_err());
    let wire = format!("{prefix}{terminal}");
    for split in [1, wire.len() / 2, wire.len() - 1] {
        let mut split_adapter = self::adapter();
        let before = split_adapter.push(&wire.as_bytes()[..split]).unwrap();
        let after = split_adapter.push(&wire.as_bytes()[split..]).unwrap();
        split_adapter.finish().unwrap();
        let output = [before.events.as_ref(), after.events.as_ref()].concat();
        assert_eq!(output, result.events.as_ref(), "split {split}");
    }
}

#[test]
fn messages_to_responses_stream_emits_text_and_rejects_changed_tool() {
    let mut text_adapter = adapter();
    let mut prefix = start();
    prefix.push_str(&named("response.output_item.added", json!({"type":"response.output_item.added","sequence_number":2,"output_index":0,"item":{"id":"msg_a","type":"message","role":"assistant","content":[]}})));
    prefix.push_str(&named("response.content_part.added", json!({"type":"response.content_part.added","sequence_number":3,"output_index":0,"content_index":0,"item_id":"msg_a","part":{"type":"output_text","text":""}})));
    prefix.push_str(&named("response.output_text.delta", json!({"type":"response.output_text.delta","sequence_number":4,"output_index":0,"content_index":0,"item_id":"msg_a","delta":"Hello"})));
    prefix.push_str(&named("response.output_text.done", json!({"type":"response.output_text.done","sequence_number":5,"output_index":0,"content_index":0,"item_id":"msg_a","text":"Hello"})));
    prefix.push_str(&named("response.content_part.done", json!({"type":"response.content_part.done","sequence_number":6,"output_index":0,"content_index":0,"item_id":"msg_a","part":{"type":"output_text","text":"Hello","annotations":[]}})));
    prefix.push_str(&named("response.output_item.done", json!({"type":"response.output_item.done","sequence_number":7,"output_index":0,"item":{"id":"msg_a","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Hello","annotations":[]}]}})));
    assert!(
        text_adapter
            .push(prefix.as_bytes())
            .unwrap()
            .events
            .is_empty()
    );
    let final_response = response(
        json!([{"id":"msg_a","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Hello","annotations":[]}]}]),
    );
    let chunk = text_adapter
        .push(completed(final_response).as_bytes())
        .unwrap();
    text_adapter.finish().unwrap();
    assert!(
        std::str::from_utf8(&chunk.events)
            .unwrap()
            .contains("Hello")
    );

    let mut changed = adapter();
    let wire = format!(
        "{}{}",
        start(),
        named(
            "response.output_item.done",
            json!({"type":"response.output_item.done","sequence_number":2,"output_index":0,"item":tool()})
        )
    );
    assert!(changed.push(wire.as_bytes()).unwrap().events.is_empty());
    let mut mutated = tool();
    mutated["arguments"] = json!("{\"unexpected\":1}");
    let error = changed
        .push(completed(response(json!([mutated]))).as_bytes())
        .unwrap_err();
    assert_eq!(error.reason, "completed tool call changed");
    assert!(!error.usage_verified);
}

#[test]
fn messages_to_responses_stream_fails_closed_on_invalid_terminal_and_tail() {
    for kind in ["response.failed", "response.incomplete"] {
        let mut adapter = adapter();
        adapter.push(start().as_bytes()).unwrap();
        let frame = named(
            kind,
            json!({"type":kind,"response":{"id":"resp_a","usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}}),
        );
        let failure = adapter.push(frame.as_bytes()).unwrap_err();
        assert!(!failure.usage_verified);
        assert_eq!(failure.observed_usage_raw.unwrap()["input_tokens"], 3);
    }
    let mut missing = adapter();
    missing.push(start().as_bytes()).unwrap();
    assert!(missing.finish().is_err());

    for invalid in [
        "response.refusal.delta",
        "response.reasoning_summary_text.delta",
        "response.reasoning_text.delta",
    ] {
        let mut adapter = adapter();
        let failure = adapter
            .push(named(invalid, json!({"type":invalid,"delta":"PRIVATE"})).as_bytes())
            .unwrap_err();
        assert_eq!(failure.reason, "unsupported Responses SSE event");
    }
    let mut duplicate = adapter();
    assert!(duplicate.push(b"event: response.created\ndata: {\"type\":\"response.created\",\"type\":\"response.completed\"}\n\n").is_err());
    let mut mismatch = adapter();
    assert!(
        mismatch
            .push(b"event: response.created\ndata: {\"type\":\"response.completed\"}\n\n")
            .is_err()
    );

    let mut bad_usage = adapter();
    let mut bad_response = response(json!([tool()]));
    bad_response["usage"]
        .as_object_mut()
        .unwrap()
        .remove("output_tokens");
    let failure = bad_usage
        .push(completed(bad_response).as_bytes())
        .unwrap_err();
    assert!(!failure.usage_verified);

    let mut changed_id = adapter();
    changed_id.push(start().as_bytes()).unwrap();
    let mut altered = response(json!([tool()]));
    altered["id"] = json!("other");
    assert!(changed_id.push(completed(altered).as_bytes()).is_err());

    let mut tail = adapter();
    tail.push(completed(response(json!([tool()]))).as_bytes())
        .unwrap();
    assert!(tail.push(b"data: {}\n\n").is_err());
    let mut oversized = adapter();
    assert!(oversized.push(&vec![b'x'; (1 << 20) + 1]).is_err());
}
