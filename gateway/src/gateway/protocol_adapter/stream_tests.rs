use super::*;
use serde_json::json;

fn named(event: &str, body: Value) -> String {
    format!("event: {event}\ndata: {body}\n\n")
}

fn chat(body: Value) -> String {
    format!("data: {body}\n\n")
}

fn new_adapter(kind: AdapterKind) -> StreamAdapter {
    let context = if kind == AdapterKind::MessagesToChat {
        None
    } else {
        convert_request(
            kind,
            &serde_json::to_vec(&json!({"model":"m","input":"Hi","max_output_tokens":16})).unwrap(),
        )
        .unwrap()
        .response_context
    };
    StreamAdapter::new(kind, context).unwrap()
}

fn anthropic_start() -> String {
    named(
        "message_start",
        json!({"type":"message_start","message":{
            "id":"msg-1","type":"message","role":"assistant","model":"m","content":[],
            "stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":4,"output_tokens":0}
        }}),
    )
}

fn anthropic_stop(reason: &str) -> String {
    format!(
        "{}{}",
        named(
            "message_delta",
            json!({"type":"message_delta","delta":{"stop_reason":reason,"stop_sequence":null},"usage":{"output_tokens":3}})
        ),
        named("message_stop", json!({"type":"message_stop"}))
    )
}

fn feed_split(adapter: &mut StreamAdapter, wire: &str, split: usize) -> (String, StreamChunk) {
    let first = adapter.push(&wire.as_bytes()[..split]).unwrap();
    let second = adapter.push(&wire.as_bytes()[split..]).unwrap();
    let mut output = String::from_utf8(first.events.to_vec()).unwrap();
    output.push_str(std::str::from_utf8(&second.events).unwrap());
    (output, second)
}

fn terminal_fixture(kind: AdapterKind) -> String {
    if kind == AdapterKind::ResponsesToMessages {
        format!(
            "{}{}{}{}{}",
            anthropic_start(),
            named(
                "content_block_start",
                json!({"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}})
            ),
            named(
                "content_block_delta",
                json!({"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}})
            ),
            named(
                "content_block_stop",
                json!({"type":"content_block_stop","index":0})
            ),
            anthropic_stop("end_turn")
        )
    } else {
        format!(
            "{}{}data: [DONE]\n\n",
            chat(
                json!({"id":"chat-1","object":"chat.completion.chunk","created":10,"model":"m","choices":[{"index":0,"delta":{"content":"Hello"},"finish_reason":"stop"}]})
            ),
            chat(
                json!({"id":"chat-1","object":"chat.completion.chunk","created":10,"model":"m","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}})
            )
        )
    }
}

#[test]
fn terminal_tail_comments_are_independent_of_transport_splits() {
    for kind in [
        AdapterKind::ResponsesToMessages,
        AdapterKind::ResponsesToChat,
        AdapterKind::MessagesToChat,
    ] {
        let wire = format!(
            "{}\r\n: heartbeat\r\n\r\n: 尾注释\n\n",
            terminal_fixture(kind)
        );
        let mut whole = new_adapter(kind);
        let expected = whole.push(wire.as_bytes()).unwrap();
        whole.finish().unwrap();
        // Anthropic assigns wall-clock creation time, so compare event shapes
        // independently of the time at which each parser instance starts.
        fn events(bytes: &[u8]) -> Vec<Value> {
            String::from_utf8_lossy(bytes)
                .lines()
                .filter_map(|line| {
                    let mut event: Value =
                        serde_json::from_str(line.strip_prefix("data: ")?).unwrap();
                    if let Some(response) = event.get_mut("response") {
                        response.as_object_mut().unwrap().remove("created_at");
                        response.as_object_mut().unwrap().remove("completed_at");
                    }
                    Some(event)
                })
                .collect()
        }
        for split in 0..=wire.len() {
            let mut adapter = new_adapter(kind);
            let (output, final_chunk) = feed_split(&mut adapter, &wire, split);
            adapter.finish().unwrap();
            assert_eq!(
                events(output.as_bytes()),
                events(&expected.events),
                "split {split}"
            );
            assert_eq!(final_chunk.native_usage, expected.native_usage);
            assert!(final_chunk.terminal && final_chunk.usage_verified);
        }
    }
}

#[test]
fn terminal_tail_data_is_rejected_and_retains_usage_facts() {
    for kind in [
        AdapterKind::ResponsesToMessages,
        AdapterKind::ResponsesToChat,
        AdapterKind::MessagesToChat,
    ] {
        let terminal = terminal_fixture(kind);
        let wire = format!("{terminal}data: {{\"usage\":{{\"unexpected\":9}}}}\n\n");
        for split in 0..=wire.len() {
            let mut adapter = new_adapter(kind);
            let failure = match adapter.push(&wire.as_bytes()[..split]) {
                Err(failure) => failure,
                Ok(_) => adapter.push(&wire.as_bytes()[split..]).unwrap_err(),
            };
            assert_eq!(failure.reason, "events after terminal are unsupported");
            let usage = failure.native_usage.unwrap();
            let input_field = if kind == AdapterKind::ResponsesToMessages {
                "input_tokens"
            } else {
                "prompt_tokens"
            };
            assert_eq!(usage[input_field], 4);
            assert!(!usage.contains_key("unexpected"));
            assert_eq!(failure.observed_usage_raw.unwrap(), json!({"unexpected":9}));
        }
    }
}

#[test]
fn anthropic_initial_text_requires_a_string() {
    for invalid in [Value::Null, json!(42), json!(false), json!({}), json!([])] {
        let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
        adapter.push(anthropic_start().as_bytes()).unwrap();
        let frame = named(
            "content_block_start",
            json!({"type":"content_block_start","index":0,"content_block":{"type":"text","text":invalid}}),
        );
        let failure = adapter.push(frame.as_bytes()).unwrap_err();
        assert_eq!(failure.path, "$.content_block.text");
        assert_eq!(failure.native_usage.unwrap()["input_tokens"], 4);
        assert_eq!(failure.observed_usage_raw.unwrap()["input_tokens"], 4);
        assert!(!failure.usage_verified);
    }
}

#[test]
fn anthropic_text_stream_to_responses_handles_transport_splits_and_usage() {
    let wire = format!(
        "{}{}{}{}{}",
        anthropic_start(),
        named(
            "content_block_start",
            json!({"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}})
        ),
        named(
            "content_block_delta",
            json!({"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}})
        ),
        named(
            "content_block_stop",
            json!({"type":"content_block_stop","index":0})
        ),
        anthropic_stop("end_turn")
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
    let (output, last) = feed_split(&mut adapter, &wire, 23);
    assert!(output.contains("event: response.created"));
    assert!(output.contains("event: response.output_text.delta"));
    assert!(output.contains("event: response.completed"));
    assert!(output.contains("\"text\":\"Hello\""));
    assert_eq!(last.native_usage["input_tokens"], 4);
    assert_eq!(last.native_usage["output_tokens"], 3);
    assert_eq!(last.response_model.as_deref(), Some("m"));
    assert!(last.usage_verified);
    assert!(last.terminal);
    adapter.finish().unwrap();
}

#[test]
fn anthropic_stream_accepts_only_null_optional_metadata() {
    let start = named(
        "message_start",
        json!({"type":"message_start","message":{
        "id":"msg-1","type":"message","role":"assistant","model":"m","content":[],
        "stop_reason":null,"stop_sequence":null,"stop_details":null,"container":null,
        "diagnostics":null,"usage":{"input_tokens":4,"output_tokens":0}}}),
    );
    let text_start = named(
        "content_block_start",
        json!({"type":"content_block_start","index":0,
        "content_block":{"type":"text","text":"","citations":null}}),
    );
    let text_delta = named(
        "content_block_delta",
        json!({"type":"content_block_delta","index":0,
        "delta":{"type":"text_delta","text":"Done"}}),
    );
    let text_stop = named(
        "content_block_stop",
        json!({"type":"content_block_stop","index":0}),
    );
    let finish = named(
        "message_delta",
        json!({"type":"message_delta","delta":{
        "stop_reason":"end_turn","stop_sequence":null,"stop_details":null,"container":null,
        "diagnostics":null},"usage":{"output_tokens":3},"diagnostics":null}),
    );
    let wire = format!(
        "{start}{text_start}{text_delta}{text_stop}{finish}{}",
        named("message_stop", json!({"type":"message_stop"}))
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
    let chunk = adapter.push(wire.as_bytes()).unwrap();
    assert!(chunk.terminal);
    assert_eq!(chunk.native_usage["output_tokens"], 3);
    for (event, pointer, expected_path) in [
        ("message_start", "/message/container", "$.message.container"),
        (
            "content_block_start",
            "/content_block/citations",
            "$.content_block.citations",
        ),
        (
            "message_delta",
            "/delta/stop_details",
            "$.delta.stop_details",
        ),
    ] {
        let mut frame: Value = match event {
            "message_start" => serde_json::from_str(
                start
                    .lines()
                    .nth(1)
                    .unwrap()
                    .strip_prefix("data: ")
                    .unwrap(),
            )
            .unwrap(),
            "content_block_start" => serde_json::from_str(
                text_start
                    .lines()
                    .nth(1)
                    .unwrap()
                    .strip_prefix("data: ")
                    .unwrap(),
            )
            .unwrap(),
            _ => serde_json::from_str(
                finish
                    .lines()
                    .nth(1)
                    .unwrap()
                    .strip_prefix("data: ")
                    .unwrap(),
            )
            .unwrap(),
        };
        *frame.pointer_mut(pointer).unwrap() = json!({"unsupported":true});
        let prefix = match event {
            "message_start" => String::new(),
            "content_block_start" => start.clone(),
            _ => format!("{start}{text_start}{text_delta}{text_stop}"),
        };
        let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
        let failure = adapter
            .push(format!("{prefix}{}", named(event, frame)).as_bytes())
            .unwrap_err();
        assert_eq!(failure.path, expected_path);
    }
}

#[test]
fn anthropic_tool_stream_to_responses_preserves_call_and_arguments() {
    let wire = format!(
        "{}{}{}{}{}{}",
        anthropic_start(),
        named(
            "content_block_start",
            json!({"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t1","name":"lookup","input":{}}})
        ),
        named(
            "content_block_delta",
            json!({"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"q\":"}})
        ),
        named(
            "content_block_delta",
            json!({"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"x\"}"}})
        ),
        named(
            "content_block_stop",
            json!({"type":"content_block_stop","index":0})
        ),
        anthropic_stop("tool_use")
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
    let (output, last) = feed_split(&mut adapter, &wire, wire.len() / 2);
    assert!(output.contains("response.function_call_arguments.delta"));
    assert!(output.contains("response.function_call_arguments.done"));
    assert!(output.contains("\"call_id\":\"t1\""));
    assert!(last.terminal);
}

#[test]
fn chat_text_and_tool_stream_to_responses_keeps_native_usage() {
    let wire = format!(
        "{}{}{}{}{}{}",
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]})
        ),
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"content":"Hello"},"finish_reason":null}]})
        ),
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"t1","type":"function","function":{"name":"lookup","arguments":"{\"q\":"}}]},"finish_reason":null}]})
        ),
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"x\"}"}}]},"finish_reason":"tool_calls"}]})
        ),
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}})
        ),
        "data: [DONE]\n\n"
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToChat);
    let (output, last) = feed_split(&mut adapter, &wire, 41);
    assert!(output.contains("response.output_text.delta"));
    assert!(output.contains("response.function_call_arguments.delta"));
    assert!(output.contains("response.completed"));
    assert!(output.contains("\"total_tokens\":7"));
    assert_eq!(last.native_usage["completion_tokens"], 3);
    assert_eq!(last.response_model.as_deref(), Some("m"));
    assert!(last.usage_verified);
    adapter.finish().unwrap();
}

#[test]
fn chat_to_messages_buffers_until_usage_then_emits_complete_anthropic_stream() {
    let first = chat(
        json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"Hi"},"finish_reason":null}]}),
    );
    let rest = format!(
        "{}{}{}",
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]})
        ),
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}})
        ),
        "data: [DONE]\n\n"
    );
    let mut adapter = new_adapter(AdapterKind::MessagesToChat);
    assert!(adapter.push(first.as_bytes()).unwrap().events.is_empty());
    let final_chunk = adapter.push(rest.as_bytes()).unwrap();
    let output = String::from_utf8(final_chunk.events.to_vec()).unwrap();
    assert!(output.contains("event: message_start"));
    assert!(output.contains("event: content_block_delta"));
    assert!(output.contains("event: message_stop"));
    assert!(output.contains("\"input_tokens\":4"));
    assert_eq!(final_chunk.native_usage["prompt_tokens"], 4);
    adapter.finish().unwrap();
}

#[test]
fn chat_tool_stream_to_messages_emits_tool_blocks_at_terminal() {
    let wire = format!(
        "{}{}{}{}",
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"t1","type":"function","function":{"name":"lookup","arguments":"{\"q\":"}}]},"finish_reason":null}]})
        ),
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"x\"}"}}]},"finish_reason":"tool_calls"}]})
        ),
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}})
        ),
        "data: [DONE]\n\n"
    );
    let mut adapter = new_adapter(AdapterKind::MessagesToChat);
    let result = adapter.push(wire.as_bytes()).unwrap();
    let output = String::from_utf8(result.events.to_vec()).unwrap();
    assert!(output.contains("\"type\":\"tool_use\""));
    assert!(output.contains("\"stop_reason\":\"tool_use\""));
    assert!(output.contains("\"partial_json\":\"{\\\"q\\\":\\\"x\\\"}\""));
    assert!(result.terminal);
}

#[test]
fn chat_to_messages_accepts_standard_created_timestamp() {
    let mut adapter = new_adapter(AdapterKind::MessagesToChat);
    let wire = chat(
        json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","created":10,"choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}),
    );
    assert!(adapter.push(wire.as_bytes()).unwrap().events.is_empty());
}

#[test]
fn responses_stream_events_have_monotonic_sequence_and_stable_item_identity() {
    let wire = format!(
        "{}{}{}{}{}",
        anthropic_start(),
        named(
            "content_block_start",
            json!({"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}})
        ),
        named(
            "content_block_delta",
            json!({"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hi"}})
        ),
        named(
            "content_block_stop",
            json!({"type":"content_block_stop","index":0})
        ),
        anthropic_stop("end_turn")
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
    let chunk = adapter.push(wire.as_bytes()).unwrap();
    let frames: Vec<Value> = std::str::from_utf8(&chunk.events)
        .unwrap()
        .split("\n\n")
        .filter_map(|frame| frame.lines().find_map(|line| line.strip_prefix("data: ")))
        .map(|data| serde_json::from_str(data).unwrap())
        .collect();
    for (index, frame) in frames.iter().enumerate() {
        assert_eq!(frame["sequence_number"], json!(index));
    }
    assert_eq!(frames[1]["type"], "response.in_progress");
    assert_eq!(frames[2]["item"]["id"], "msg_msg-1");
    assert_eq!(frames[2]["item"]["status"], "in_progress");
    assert_eq!(frames[4]["item_id"], "msg_msg-1");
    assert_eq!(frames[7]["item"]["status"], "completed");
    assert_eq!(
        frames.last().unwrap()["response"]["output"][0]["id"],
        "msg_msg-1"
    );
}

#[test]
fn anthropic_empty_tool_delta_and_cumulative_message_deltas_are_supported() {
    let wire = format!(
        "{}{}{}{}{}{}{}",
        anthropic_start(),
        named(
            "content_block_start",
            json!({"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t1","name":"lookup","input":{}}})
        ),
        named(
            "content_block_delta",
            json!({"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":""}})
        ),
        named(
            "content_block_stop",
            json!({"type":"content_block_stop","index":0})
        ),
        named(
            "message_delta",
            json!({"type":"message_delta","delta":{},"usage":{"output_tokens":1}})
        ),
        named(
            "message_delta",
            json!({"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":3}})
        ),
        named("message_stop", json!({"type":"message_stop"}))
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
    let chunk = adapter.push(wire.as_bytes()).unwrap();
    assert!(chunk.terminal);
    assert_eq!(chunk.native_usage["output_tokens"], 3);
    assert!(
        std::str::from_utf8(&chunk.events)
            .unwrap()
            .contains("\"arguments\":\"{}\"")
    );
}

#[test]
fn anthropic_cumulative_usage_cannot_decrease() {
    let wire = format!(
        "{}{}{}",
        anthropic_start(),
        named(
            "message_delta",
            json!({"type":"message_delta","delta":{},"usage":{"output_tokens":3}})
        ),
        named(
            "message_delta",
            json!({"type":"message_delta","delta":{},"usage":{"output_tokens":2}})
        )
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
    assert_eq!(
        adapter.push(wire.as_bytes()).unwrap_err().path,
        "$.usage.output_tokens"
    );
}

#[test]
fn official_style_usage_details_survive_stream_translation() {
    let wire = format!(
        "{}{}{}{}{}",
        named(
            "message_start",
            json!({"type":"message_start","message":{
                "id":"msg-1","type":"message","role":"assistant","model":"m","content":[],
                "stop_reason":null,"stop_sequence":null,
                "usage":{"input_tokens":4,"output_tokens":0,"cache_read_input_tokens":5,"cache_creation_input_tokens":2}
            }})
        ),
        named(
            "content_block_start",
            json!({"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}})
        ),
        named(
            "content_block_delta",
            json!({"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hi"}})
        ),
        named(
            "content_block_stop",
            json!({"type":"content_block_stop","index":0})
        ),
        anthropic_stop("end_turn")
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
    let chunk = adapter.push(wire.as_bytes()).unwrap();
    assert_eq!(chunk.native_usage["cache_read_input_tokens"], 5);
    let output = std::str::from_utf8(&chunk.events).unwrap();
    assert!(output.contains("\"input_tokens\":11"));
    assert!(output.contains("\"cache_write_tokens\":2"));
}

#[test]
fn charged_stream_failure_retains_native_usage() {
    let wire = format!(
        "{}{}{}",
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"t1","type":"function","function":{"name":"lookup","arguments":"bad"}}]},"finish_reason":"tool_calls"}]})
        ),
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[],"usage":{"prompt_tokens":8,"completion_tokens":4,"total_tokens":12,"prompt_tokens_details":{"cached_tokens":3}}})
        ),
        "data: [DONE]\n\n"
    );
    let mut adapter = new_adapter(AdapterKind::MessagesToChat);
    let failure = adapter.push(wire.as_bytes()).unwrap_err();
    assert_eq!(
        failure.native_usage.unwrap()["prompt_tokens_details"]["cached_tokens"],
        3
    );
}

#[test]
fn bounds_transport_chunk_and_tool_identity() {
    let mut adapter = new_adapter(AdapterKind::ResponsesToChat);
    assert_eq!(
        adapter.push(&vec![b'x'; (1 << 20) + 1]).unwrap_err().reason,
        "transport chunk exceeds size limit"
    );
    let large_id = "x".repeat(257);
    let wire = chat(
        json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":large_id,"type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":null}]}),
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToChat);
    assert_eq!(
        adapter.push(wire.as_bytes()).unwrap_err().reason,
        "identifier exceeds size limit"
    );
}

#[test]
fn bounds_output_block_count_even_with_empty_arguments() {
    let mut adapter = new_adapter(AdapterKind::MessagesToChat);
    for index in 0..128 {
        let wire = chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":index,"id":format!("t{index}"),"type":"function","function":{"name":"lookup","arguments":""}}]},"finish_reason":null}]}),
        );
        adapter.push(wire.as_bytes()).unwrap();
    }
    let wire = chat(
        json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":128,"id":"t128","type":"function","function":{"name":"lookup","arguments":""}}]},"finish_reason":null}]}),
    );
    assert_eq!(
        adapter.push(wire.as_bytes()).unwrap_err().reason,
        "too many output blocks"
    );
}

#[test]
fn stream_echo_uses_request_context_and_rejects_missing_context() {
    assert_eq!(
        StreamAdapter::new(AdapterKind::ResponsesToChat, None)
            .err()
            .unwrap()
            .reason,
        "Responses request context is required"
    );
    let request = json!({"model":"logical","input":"Hi","max_output_tokens":16,
        "tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}},"strict":false}],
        "tool_choice":"none","parallel_tool_calls":false});
    let converted = convert_request(
        AdapterKind::ResponsesToChat,
        &serde_json::to_vec(&request).unwrap(),
    )
    .unwrap();
    let mut adapter =
        StreamAdapter::new(AdapterKind::ResponsesToChat, converted.response_context).unwrap();
    let wire = format!(
        "{}{}{}{}",
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"physical","created":10,"choices":[{"index":0,"delta":{"role":"assistant","content":"Hi"},"finish_reason":null}]})
        ),
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"physical","created":10,"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]})
        ),
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"physical","created":10,"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}})
        ),
        "data: [DONE]\n\n"
    );
    let result = adapter.push(wire.as_bytes()).unwrap();
    let frames: Vec<Value> = std::str::from_utf8(&result.events)
        .unwrap()
        .split("\n\n")
        .filter_map(|frame| frame.lines().find_map(|line| line.strip_prefix("data: ")))
        .map(|data| serde_json::from_str(data).unwrap())
        .collect();
    assert_eq!(frames[0]["response"]["model"], "logical");
    assert_eq!(frames[0]["response"]["tools"], request["tools"]);
    assert_eq!(frames[0]["response"]["tool_choice"], "none");
    assert_eq!(frames[0]["response"]["parallel_tool_calls"], false);
    assert_eq!(
        frames.last().unwrap()["response"]["tools"],
        request["tools"]
    );
}

#[test]
fn chat_sse_accepts_standard_metadata_and_null_refusal() {
    let wire = format!(
        "{}{}{}",
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","created":10,"model":"m",
            "system_fingerprint":"fp_abc","service_tier":"default","obfuscation":"padding",
            "choices":[{"index":0,"delta":{"role":"assistant","content":"Hi","refusal":null},"finish_reason":"stop"}]})
        ),
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","created":10,"model":"m",
            "choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}})
        ),
        "data: [DONE]\n\n"
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToChat);
    let chunk = adapter.push(wire.as_bytes()).unwrap();
    let output = std::str::from_utf8(&chunk.events).unwrap();
    assert!(output.contains("\"service_tier\":\"default\""));
    assert!(chunk.terminal);
    let mut adapter = new_adapter(AdapterKind::MessagesToChat);
    assert!(adapter.push(wire.as_bytes()).unwrap().terminal);
    let mut adapter = new_adapter(AdapterKind::ResponsesToChat);
    let refused = chat(
        json!({"id":"chat-1","object":"chat.completion.chunk","model":"m",
        "choices":[{"index":0,"delta":{"role":"assistant","refusal":"No"},"finish_reason":null}],
        "usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}),
    );
    let failure = adapter.push(refused.as_bytes()).unwrap_err();
    assert_eq!(failure.path, "$.choices[0].delta.refusal");
    assert_eq!(failure.observed_usage_raw.unwrap()["total_tokens"], 5);
    assert!(!failure.usage_verified);
}

#[test]
fn usage_is_observed_before_anthropic_delta_validation_fails() {
    let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
    adapter.push(anthropic_start().as_bytes()).unwrap();
    let bad = named(
        "message_delta",
        json!({"type":"message_delta",
        "delta":{"stop_reason":"end_turn","stop_sequence":"END"},
        "usage":{"output_tokens":7,"cache_read_input_tokens":2}}),
    );
    let failure = adapter.push(bad.as_bytes()).unwrap_err();
    assert_eq!(failure.path, "$.delta.stop_sequence");
    assert_eq!(failure.observed_usage_raw.unwrap()["output_tokens"], 7);
    assert_eq!(failure.native_usage.unwrap()["input_tokens"], 4);
    assert!(!failure.usage_verified);
}

#[test]
fn cumulative_native_usage_fields_and_bytes_are_bounded() {
    let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
    adapter.push(anthropic_start().as_bytes()).unwrap();
    let mut field_failure = None;
    for index in 0..70 {
        let usage = json!({"output_tokens":0,format!("field_{index}"):0});
        let wire = named(
            "message_delta",
            json!({"type":"message_delta","delta":{},"usage":usage}),
        );
        if let Err(failure) = adapter.push(wire.as_bytes()) {
            field_failure = Some(failure);
            break;
        }
    }
    let failure = field_failure.expect("field limit should reject cumulative usage");
    assert_eq!(failure.reason, "cumulative native usage exceeds size limit");
    assert!(failure.native_usage.unwrap().len() <= 64);
    assert!(
        failure
            .observed_usage_raw
            .unwrap()
            .as_object()
            .unwrap()
            .contains_key("output_tokens")
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
    adapter.push(anthropic_start().as_bytes()).unwrap();
    let mut byte_failure = None;
    for index in 0..16 {
        let usage = json!({"output_tokens":0,format!("pad_{index}"):"x".repeat(2048)});
        let wire = named(
            "message_delta",
            json!({"type":"message_delta","delta":{},"usage":usage}),
        );
        if let Err(failure) = adapter.push(wire.as_bytes()) {
            byte_failure = Some(failure);
            break;
        }
    }
    let failure = byte_failure.expect("byte limit should reject cumulative usage");
    assert_eq!(failure.reason, "cumulative native usage exceeds size limit");
    assert!(failure.observed_usage_raw.unwrap()["output_tokens"] == 0);
}

#[test]
fn accumulated_stream_output_is_bounded_across_events() {
    let mut adapter = new_adapter(AdapterKind::MessagesToChat);
    let chunk = "x".repeat(600_000);
    let first = chat(
        json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"content":chunk},"finish_reason":null}]}),
    );
    adapter.push(first.as_bytes()).unwrap();
    let second = chat(
        json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"content":chunk},"finish_reason":null}]}),
    );
    assert_eq!(
        adapter.push(second.as_bytes()).unwrap_err().reason,
        "stream output exceeds size limit"
    );
}

#[test]
fn rejects_incomplete_and_unsupported_streams() {
    let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
    adapter.push(anthropic_start().as_bytes()).unwrap();
    assert!(adapter.finish().is_err());
    assert_eq!(
        adapter
            .push(named("error", json!({"type":"error","error":{"message":"bad"}})).as_bytes())
            .unwrap_err()
            .path,
        "$.type"
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToChat);
    assert_eq!(
        adapter.push(b"data: {}\ndata: {}\n\n").unwrap_err().reason,
        "multiple data lines are unsupported"
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToChat);
    assert!(adapter.push(b"data: [DONE]\n\n").is_err());
}

#[test]
fn terminal_requires_settlement_valid_native_usage() {
    let wire = format!(
        "{}{}{}{}{}{}",
        anthropic_start(),
        named(
            "content_block_start",
            json!({"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}})
        ),
        named(
            "content_block_delta",
            json!({"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hi"}})
        ),
        named(
            "content_block_stop",
            json!({"type":"content_block_stop","index":0})
        ),
        named(
            "message_delta",
            json!({"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},
            "usage":{"output_tokens":2,"cache_creation_input_1h_tokens":1}})
        ),
        named("message_stop", json!({"type":"message_stop"}))
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
    let failure = adapter.push(wire.as_bytes()).unwrap_err();
    assert_eq!(failure.path, "$.usage");
    assert_eq!(failure.observed_usage_raw.unwrap()["output_tokens"], 2);
    assert!(!failure.usage_verified);

    let chat_wire = format!(
        "{}{}{}{}",
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"content":"Hi"},"finish_reason":null}]})
        ),
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]})
        ),
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[],
            "usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3,
            "prompt_tokens_details":{"cached_tokens":3}}})
        ),
        "data: [DONE]\n\n"
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToChat);
    let failure = adapter.push(chat_wire.as_bytes()).unwrap_err();
    assert_eq!(failure.path, "$.usage.prompt_tokens_details");
    assert_eq!(failure.observed_usage_raw.unwrap()["total_tokens"], 3);
    assert!(!failure.usage_verified);
}

#[test]
fn stream_rejects_oversized_native_models_before_output() {
    let long_model = "m".repeat(1025);
    let start = named(
        "message_start",
        json!({"type":"message_start","message":{
        "id":"msg-1","type":"message","role":"assistant","model":long_model,
        "content":[],"stop_reason":null,"stop_sequence":null,
        "usage":{"input_tokens":1,"output_tokens":0}}}),
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
    assert_eq!(
        adapter.push(start.as_bytes()).unwrap_err().path,
        "$.message.model"
    );
    let start = chat(
        json!({"id":"chat-1","object":"chat.completion.chunk","model":long_model,
        "choices":[{"index":0,"delta":{"content":"Hi"},"finish_reason":null}]}),
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToChat);
    assert_eq!(adapter.push(start.as_bytes()).unwrap_err().path, "$.model");
}

#[test]
fn ping_usage_is_observed_but_cannot_poison_authoritative_usage() {
    let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
    adapter.push(anthropic_start().as_bytes()).unwrap();
    let poisoned = named(
        "ping",
        json!({"type":"ping","usage":{"input_tokens":100,"output_tokens":100}}),
    );
    let failure = adapter.push(poisoned.as_bytes()).unwrap_err();
    assert_eq!(failure.path, "$.usage");
    assert_eq!(failure.native_usage.unwrap()["input_tokens"], 4);
    assert_eq!(failure.observed_usage_raw.unwrap()["input_tokens"], 100);
    assert!(!failure.usage_verified);
}

#[test]
fn anthropic_terminal_requires_final_delta_usage() {
    let wire = format!(
        "{}{}{}{}{}{}",
        anthropic_start(),
        named(
            "content_block_start",
            json!({"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}})
        ),
        named(
            "content_block_delta",
            json!({"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hi"}})
        ),
        named(
            "content_block_stop",
            json!({"type":"content_block_stop","index":0})
        ),
        named(
            "message_delta",
            json!({"type":"message_delta","delta":{"stop_reason":"end_turn"}})
        ),
        named("message_stop", json!({"type":"message_stop"}))
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
    let failure = adapter.push(wire.as_bytes()).unwrap_err();
    assert_eq!(failure.path, "$.usage");
    assert_eq!(failure.native_usage.unwrap()["input_tokens"], 4);
    assert!(!failure.usage_verified);
}

#[test]
fn chat_rejects_output_after_finish_reason_but_accepts_usage_tail() {
    let first = chat(
        json!({"id":"chat-1","object":"chat.completion.chunk","model":"m",
        "choices":[{"index":0,"delta":{"content":"before"},"finish_reason":"stop"}]}),
    );
    let after = chat(
        json!({"id":"chat-1","object":"chat.completion.chunk","model":"m",
        "choices":[{"index":0,"delta":{"content":"after"},"finish_reason":null}]}),
    );
    let usage = chat(
        json!({"id":"chat-1","object":"chat.completion.chunk","model":"m",
        "choices":[],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}}),
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToChat);
    adapter.push(first.as_bytes()).unwrap();
    let failure = adapter.push(after.as_bytes()).unwrap_err();
    assert_eq!(failure.path, "$.choices");
    assert!(!failure.usage_verified);

    let mut adapter = new_adapter(AdapterKind::ResponsesToChat);
    let terminal = adapter
        .push(format!("{first}{usage}data: [DONE]\n\n").as_bytes())
        .unwrap();
    assert!(terminal.terminal && terminal.usage_verified);
    assert_eq!(terminal.native_usage["total_tokens"], 7);
}

#[test]
fn blank_native_models_cannot_be_verified() {
    let chat = format!(
        "{}{}{}",
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":" \t ",
            "choices":[{"index":0,"delta":{"content":"Hi"},"finish_reason":"stop"}]})
        ),
        chat(
            json!({"id":"chat-1","object":"chat.completion.chunk","model":" \t ",
            "choices":[],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}})
        ),
        "data: [DONE]\n\n"
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToChat);
    let failure = adapter.push(chat.as_bytes()).unwrap_err();
    assert_eq!(failure.path, "$.model");
    assert!(!failure.usage_verified);

    let start = named(
        "message_start",
        json!({"type":"message_start","message":{
        "id":"msg-1","type":"message","role":"assistant","model":" \t ",
        "content":[],"stop_reason":null,"stop_sequence":null,
        "usage":{"input_tokens":4,"output_tokens":0}}}),
    );
    let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
    let failure = adapter.push(start.as_bytes()).unwrap_err();
    assert_eq!(failure.path, "$.message.model");
    assert_eq!(failure.observed_usage_raw.unwrap()["input_tokens"], 4);
    assert!(!failure.usage_verified);
}

#[test]
fn many_empty_sse_lines_are_scanned_in_linear_time() {
    let mut adapter = new_adapter(AdapterKind::ResponsesToMessages);
    let input = vec![b'\n'; 1 << 20];
    let started = std::time::Instant::now();
    let chunk = adapter.push(&input).unwrap();
    assert!(chunk.events.is_empty());
    assert!(started.elapsed() < std::time::Duration::from_secs(3));
    let chunk = adapter.push(anthropic_start().as_bytes()).unwrap();
    assert_eq!(chunk.response_model.as_deref(), Some("m"));
}

#[test]
fn messages_stream_maps_cache_buckets_without_changing_native_usage() {
    for (details, expected) in [
        (None, Some((8, 0, 0))),
        (
            Some(json!({"cached_tokens":0,"cache_write_tokens":0})),
            Some((8, 0, 0)),
        ),
        (Some(json!({"cached_tokens":3})), Some((5, 3, 0))),
        (Some(json!({"cache_write_tokens":2})), Some((6, 0, 2))),
        (
            Some(json!({"cached_tokens":5,"cache_write_tokens":4})),
            None,
        ),
        (Some(json!({"cached_tokens":"3"})), None),
        (Some(json!({"cache_write_tokens":null})), None),
    ] {
        let mut usage = json!({"prompt_tokens":8,"completion_tokens":4,"total_tokens":12});
        if let Some(details) = details {
            usage["prompt_tokens_details"] = details;
        }
        let wire = format!(
            "{}{}{}",
            chat(
                json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"content":"Hi"},"finish_reason":null}]})
            ),
            chat(
                json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]})
            ),
            chat(
                json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[],"usage":usage})
            )
        );
        let mut adapter = new_adapter(AdapterKind::MessagesToChat);
        let first = adapter.push(wire.as_bytes());
        first.unwrap();
        let result = adapter.push(b"data: [DONE]\n\n");
        if let Some((input, read, write)) = expected {
            let chunk = result.unwrap();
            assert_eq!(chunk.native_usage, *usage.as_object().unwrap());
            let event = std::str::from_utf8(&chunk.events)
                .unwrap()
                .lines()
                .find_map(|line| {
                    line.strip_prefix("data: ")
                        .map(|data| serde_json::from_str::<Value>(data).unwrap())
                })
                .unwrap();
            assert_eq!(event["message"]["usage"]["input_tokens"], input);
            assert_eq!(event["message"]["usage"]["cache_read_input_tokens"], read);
            assert_eq!(
                event["message"]["usage"]["cache_creation_input_tokens"],
                write
            );
            assert!(event["message"]["usage"]["cache_creation"].is_null());
        } else {
            let failure = result.unwrap_err();
            assert_eq!(failure.native_usage.unwrap(), *usage.as_object().unwrap());
        }
    }
}

#[test]
fn anthropic_namespace_tool_stream_restores_identity() {
    let request = json!({"model":"m","input":"hi","max_output_tokens":16,"stream":true,"reasoning":{},"include":["reasoning.encrypted_content"],"tools":[{"type":"namespace","name":"message_user","tools":[{"type":"function","name":"request_user_input","strict":false,"parameters":{}}]}]});
    let context = convert_request(
        AdapterKind::ResponsesToMessages,
        &serde_json::to_vec(&request).unwrap(),
    )
    .unwrap()
    .response_context;
    let mut adapter = StreamAdapter::new(AdapterKind::ResponsesToMessages, context).unwrap();
    let wire = format!(
        "{}{}{}{}{}",
        anthropic_start(),
        named(
            "content_block_start",
            json!({"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call","name":"message_user__request_user_input","input":{}}})
        ),
        named(
            "content_block_delta",
            json!({"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}})
        ),
        named(
            "content_block_stop",
            json!({"type":"content_block_stop","index":0})
        ),
        anthropic_stop("tool_use")
    );
    let (output, result) = feed_split(&mut adapter, &wire, wire.len() / 2);
    assert!(result.terminal);
    assert!(output.contains("\"namespace\":\"message_user\""));
    assert!(output.contains("\"name\":\"request_user_input\""));
    assert!(!output.contains("\"name\":\"message_user__request_user_input\""));
}

#[test]
fn chat_filter_prelude_never_becomes_an_output_or_identity() {
    let prelude = json!({"id":"","model":"","object":"","created":0,"choices":[],"prompt_filter_results":[{"prompt_index":0,"content_filter_results":{"hate":{"filtered":false,"severity":"safe"}}}]});
    let mut adapter = new_adapter(AdapterKind::MessagesToChat);
    assert!(
        adapter
            .push(chat(prelude.clone()).as_bytes())
            .unwrap()
            .events
            .is_empty()
    );
    let text = chat(
        json!({"id":"real","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"Hi"},"content_filter_results":{},"finish_reason":"stop"}]}),
    );
    let usage = chat(
        json!({"id":"real","object":"chat.completion.chunk","model":"m","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7},"latency_checkpoint":{"engine_tbt_ms":10},"routing":{"serving_pipereplica":"private"}}),
    );
    let chunk = adapter
        .push(format!("{text}{usage}data: [DONE]\n\n").as_bytes())
        .unwrap();
    let events = String::from_utf8(chunk.events.to_vec()).unwrap();
    assert!(events.contains("message_stop") && events.contains("Hi"));
    assert!(!events.contains("private"));
    assert_eq!(chunk.native_usage["total_tokens"], 7);
    adapter.finish().unwrap();

    let mut filtered = prelude.clone();
    filtered["prompt_filter_results"][0]["content_filter_results"]["hate"]["filtered"] =
        json!(true);
    let mut with_usage = prelude.clone();
    with_usage["usage"] = json!({"prompt_tokens":3,"total_tokens":3,"completion_tokens":0});
    let mut no_filter = prelude.clone();
    no_filter
        .as_object_mut()
        .unwrap()
        .remove("prompt_filter_results");
    for invalid in [filtered, with_usage, no_filter] {
        let mut adapter = new_adapter(AdapterKind::MessagesToChat);
        assert!(adapter.push(chat(invalid).as_bytes()).is_err());
    }
    let mut adapter = new_adapter(AdapterKind::MessagesToChat);
    adapter.push(text.as_bytes()).unwrap();
    assert!(adapter.push(chat(prelude).as_bytes()).is_err());
}

fn thinking_adapter() -> StreamAdapter {
    let request = json!({"model":"m","input":"hi","max_output_tokens":16,"stream":true,"reasoning":{"effort":"medium"}});
    let context = convert_request(
        AdapterKind::ResponsesToMessages,
        &serde_json::to_vec(&request).unwrap(),
    )
    .unwrap()
    .response_context
    .unwrap();
    StreamAdapter::new(AdapterKind::ResponsesToMessages, Some(context)).unwrap()
}

#[test]
fn private_thinking_stream_is_hidden_and_visible_indices_are_contiguous() {
    let wire = format!(
        "{}{}{}{}{}{}{}{}{}{}{}",
        anthropic_start(),
        named(
            "content_block_start",
            json!({"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"private-start"}})
        ),
        named(
            "content_block_delta",
            json!({"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"private-reason"}})
        ),
        named(
            "content_block_delta",
            json!({"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"private-signature"}})
        ),
        named(
            "content_block_stop",
            json!({"type":"content_block_stop","index":0})
        ),
        named(
            "content_block_start",
            json!({"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"private-redacted"}})
        ),
        named(
            "content_block_stop",
            json!({"type":"content_block_stop","index":1})
        ),
        named(
            "content_block_start",
            json!({"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}})
        ),
        named(
            "content_block_delta",
            json!({"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"answer"}})
        ),
        named(
            "content_block_stop",
            json!({"type":"content_block_stop","index":2})
        ),
        anthropic_stop("end_turn")
    );
    let mut adapter = thinking_adapter();
    let (output, last) = feed_split(&mut adapter, &wire, wire.len() / 2);
    assert!(last.terminal);
    assert!(output.contains("answer"));
    assert!(output.contains("\"output_index\":0"));
    assert!(!output.contains("\"output_index\":2"));
    for secret in [
        "private-start",
        "private-reason",
        "private-signature",
        "private-redacted",
    ] {
        assert!(!output.contains(secret));
    }
}

#[test]
fn private_thinking_stream_rejects_unenabled_wrong_order_and_hidden_only() {
    let start = named(
        "content_block_start",
        json!({"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}),
    );
    let mut disabled = new_adapter(AdapterKind::ResponsesToMessages);
    assert!(
        disabled
            .push(format!("{}{}", anthropic_start(), start).as_bytes())
            .is_err()
    );
    let signature = named(
        "content_block_delta",
        json!({"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"s"}}),
    );
    let thought = named(
        "content_block_delta",
        json!({"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"x"}}),
    );
    let stop = named(
        "content_block_stop",
        json!({"type":"content_block_stop","index":0}),
    );
    let mut wrong_order = thinking_adapter();
    assert!(
        wrong_order
            .push(format!("{}{}{}{}", anthropic_start(), start, signature, thought).as_bytes())
            .is_err()
    );
    let mut hidden_only = thinking_adapter();
    assert!(
        hidden_only
            .push(
                format!(
                    "{}{}{}{}",
                    anthropic_start(),
                    start,
                    stop,
                    anthropic_stop("end_turn")
                )
                .as_bytes()
            )
            .is_err()
    );
    let mut wrong_type = thinking_adapter();
    let bad = named(
        "content_block_delta",
        json!({"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":17}}),
    );
    assert!(
        wrong_type
            .push(format!("{}{}{}", anthropic_start(), start, bad).as_bytes())
            .is_err()
    );
    let mut unclosed = thinking_adapter();
    let next = named(
        "content_block_start",
        json!({"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}),
    );
    assert!(
        unclosed
            .push(format!("{}{}{}", anthropic_start(), start, next).as_bytes())
            .is_err()
    );
}

#[test]
fn private_thinking_bounds_and_redacted_deltas_fail_closed() {
    let start = named(
        "content_block_start",
        json!({"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}),
    );
    let mut adapter = thinking_adapter();
    adapter
        .push(format!("{}{}", anthropic_start(), start).as_bytes())
        .unwrap();
    let fragment = named(
        "content_block_delta",
        json!({"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"x".repeat(600_000)}}),
    );
    adapter.push(fragment.as_bytes()).unwrap();
    assert!(adapter.push(fragment.as_bytes()).is_err());
    let mut adapter = thinking_adapter();
    let redacted = named(
        "content_block_start",
        json!({"type":"content_block_start","index":0,"content_block":{"type":"redacted_thinking","data":"private"}}),
    );
    let delta = named(
        "content_block_delta",
        json!({"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"private"}}),
    );
    assert!(
        adapter
            .push(format!("{}{}{}", anthropic_start(), redacted, delta).as_bytes())
            .is_err()
    );
}

#[test]
fn structured_stream_completion_requires_a_matching_value_for_each_adapter() {
    let schema = json!({"type":"object","properties":{"code":{"type":"string"}},"required":["code"],"additionalProperties":false});
    for kind in [
        AdapterKind::ResponsesToMessages,
        AdapterKind::ResponsesToChat,
        AdapterKind::MessagesToChat,
    ] {
        let source = if kind == AdapterKind::MessagesToChat {
            json!({"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true,"max_tokens":100,
                "output_config":{"format":{"type":"json_schema","schema":schema}}})
        } else {
            json!({"model":"m","input":"hi","stream":true,"max_output_tokens":100,
                "text":{"format":{"type":"json_schema","name":"code","strict":true,"schema":schema}}})
        };
        let request = convert_request(kind, &serde_json::to_vec(&source).unwrap()).unwrap();
        let create = || StreamAdapter::new(kind, request.response_context.clone()).unwrap();
        let fixture = terminal_fixture(kind);
        let mut invalid = create();
        let chunk = invalid.push(fixture.as_bytes()).unwrap();
        assert!(chunk.terminal && chunk.usage_verified && chunk.events.is_empty());
        let failure = invalid.finish().unwrap_err();
        assert!(failure.schema_mismatch && failure.usage_verified);
        assert_eq!(failure.path, "$.content");
        assert!(failure.native_usage.is_some());
        let valid = fixture.replace("Hello", r#"{\"code\":\"accepted\"}"#);
        let mut adapter = create();
        let (output, chunk) = feed_split(&mut adapter, &valid, valid.len() / 2);
        assert!(chunk.terminal);
        assert!(output.contains("accepted"));
        if kind != AdapterKind::MessagesToChat {
            assert!(output.contains("json_schema"));
        }
        adapter.finish().unwrap();
    }
}

#[test]
fn standalone_effort_never_emits_an_unexpected_tool() {
    let source = json!({"model":"m","input":"hi","stream":true,"max_output_tokens":64,"reasoning":{"effort":"low"}});
    for kind in [
        AdapterKind::ResponsesToMessages,
        AdapterKind::ResponsesToChat,
        AdapterKind::MessagesToChat,
    ] {
        let request = if kind == AdapterKind::MessagesToChat {
            json!({"model":"m","messages":[{"role":"user","content":"hi"}],"stream":true,"max_tokens":64,
                "thinking":{"type":"adaptive"},"output_config":{"effort":"high"}})
        } else {
            source.clone()
        };
        let context = convert_request(kind, &serde_json::to_vec(&request).unwrap())
            .unwrap()
            .response_context;
        let mut adapter = StreamAdapter::new(kind, context).unwrap();
        let event = if kind == AdapterKind::ResponsesToMessages {
            let _ = adapter.push(anthropic_start().as_bytes()).unwrap();
            named(
                "content_block_start",
                json!({"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"unrequested","name":"read","input":{}}}),
            )
        } else {
            chat(
                json!({"id":"chat-1","object":"chat.completion.chunk","created":10,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"unrequested","type":"function","function":{"name":"read","arguments":"{}"}}]},"finish_reason":null}]}),
            )
        };
        let error = adapter.push(event.as_bytes()).unwrap_err();
        assert_eq!(error.reason, "unexpected tool call");
    }
}

#[test]
fn effort_tool_stream_checks_identity_before_emitting_and_validates_the_final_turn() {
    for kind in [
        AdapterKind::ResponsesToMessages,
        AdapterKind::ResponsesToChat,
        AdapterKind::MessagesToChat,
    ] {
        let mut source = super::tests::mixed_tools(kind);
        source["stream"] = json!(true);
        let context = convert_request(kind, &serde_json::to_vec(&source).unwrap())
            .unwrap()
            .response_context;
        let create = || StreamAdapter::new(kind, context.clone()).unwrap();
        let event = |name: &str| {
            if kind == AdapterKind::ResponsesToMessages {
                anthropic_start()
                    + &named(
                        "content_block_start",
                        json!({"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t1","name":name,"input":{}}}),
                    )
            } else {
                chat(
                    json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,
                    "delta":{"tool_calls":[{"index":0,"id":"t1","type":"function","function":{"name":name,"arguments":"{}"}}]},"finish_reason":"tool_calls"}]}),
                )
            }
        };
        assert_eq!(
            create()
                .push(event("unlisted").as_bytes())
                .unwrap_err()
                .reason,
            "unexpected tool call"
        );
        if kind == AdapterKind::ResponsesToMessages {
            let private = anthropic_start()
                + &named(
                    "content_block_start",
                    json!({"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":"private"}}),
                );
            assert!(create().push(private.as_bytes()).is_err());
        }
        let mut wire = event("lookup");
        if kind == AdapterKind::ResponsesToMessages {
            wire.push_str(&named(
                "content_block_stop",
                json!({"type":"content_block_stop","index":0}),
            ));
            wire.push_str(&anthropic_stop("tool_use"));
        } else {
            wire.push_str(&chat(json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}})));
            wire.push_str("data: [DONE]\n\n");
        }
        let mut adapter = create();
        let (output, last) = feed_split(&mut adapter, &wire, wire.len() / 2);
        assert!(
            last.terminal
                && last.usage_verified
                && output.contains("lookup")
                && output.contains("t1")
        );
        adapter.finish().unwrap();
    }
}

#[test]
fn mixed_schema_output_does_not_emit_a_tool_before_the_terminal_check() {
    for kind in [
        AdapterKind::ResponsesToMessages,
        AdapterKind::ResponsesToChat,
    ] {
        let mut request = super::tests::mixed_tools(kind);
        request["stream"] = json!(true);
        let context = convert_request(kind, &serde_json::to_vec(&request).unwrap())
            .unwrap()
            .response_context;
        let mut adapter = StreamAdapter::new(kind, context).unwrap();
        let (prefix, terminal) = if kind == AdapterKind::ResponsesToMessages {
            (
                anthropic_start()
                    + &named(
                        "content_block_start",
                        json!({"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}),
                    )
                    + &named(
                        "content_block_delta",
                        json!({"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"before"}}),
                    )
                    + &named(
                        "content_block_stop",
                        json!({"type":"content_block_stop","index":0}),
                    )
                    + &named(
                        "content_block_start",
                        json!({"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t1","name":"lookup","input":{}}}),
                    )
                    + &named(
                        "content_block_stop",
                        json!({"type":"content_block_stop","index":1}),
                    ),
                anthropic_stop("tool_use"),
            )
        } else {
            (
                chat(
                    json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"content":"before"},"finish_reason":null}]}),
                ) + &chat(
                    json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"t1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}),
                ),
                chat(
                    json!({"id":"chat-1","object":"chat.completion.chunk","model":"m","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}}),
                ) + "data: [DONE]\n\n",
            )
        };
        let mid = adapter.push(prefix.as_bytes()).unwrap();
        assert!(!String::from_utf8_lossy(&mid.events).contains("function_call"));
        let end = adapter.push(terminal.as_bytes()).unwrap();
        assert!(end.terminal && end.usage_verified && end.events.is_empty());
        assert!(adapter.finish().unwrap_err().schema_mismatch);
    }
}
