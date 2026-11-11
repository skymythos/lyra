use super::*;

#[test]
fn adapter_targets_match_supported_upstream_dialects() {
    assert_eq!(
        AdapterKind::ResponsesToMessages.upstream_path(),
        "/v1/messages"
    );
    assert_eq!(
        AdapterKind::ResponsesToMessages.upstream_protocol(),
        "anthropic_messages"
    );
    for kind in [AdapterKind::ResponsesToChat, AdapterKind::MessagesToChat] {
        assert_eq!(kind.upstream_path(), "/v1/chat/completions");
        assert_eq!(kind.upstream_protocol(), "openai_chat_completions");
    }
}

fn request(kind: AdapterKind, source: Value) -> Value {
    serde_json::from_slice(
        &convert_request(kind, &serde_json::to_vec(&source).unwrap())
            .unwrap()
            .body,
    )
    .unwrap()
}

fn response(kind: AdapterKind, source: Value) -> (Value, Map<String, Value>) {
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
    let converted = convert_response(
        kind,
        &serde_json::to_vec(&source).unwrap(),
        context.as_ref(),
    )
    .unwrap();
    (
        serde_json::from_slice(&converted.body).unwrap(),
        converted.native_usage,
    )
}

#[test]
fn responses_to_messages_text_and_tool_round_trip_shape() {
    let source = json!({
        "model":"logical-model", "instructions":"Be concise", "max_output_tokens":128,
        "input":[
            {"role":"user","content":[{"type":"input_text","text":"Hello"}]},
            {"type":"function_call","call_id":"call-1","name":"lookup","arguments":"{\"key\":\"x\"}"},
            {"type":"function_call_output","call_id":"call-1","output":"found"}
        ],
        "tools":[{"type":"function","name":"lookup","description":"Find a key","parameters":{"type":"object","properties":{"key":{"type":"string"}}},"strict":false}],
        "tool_choice":"auto"
    });
    let mapped = request(AdapterKind::ResponsesToMessages, source);
    assert_eq!(mapped["system"], "Be concise");
    assert_eq!(mapped["max_tokens"], 128);
    assert_eq!(mapped["messages"][0]["content"], "Hello");
    assert_eq!(mapped["messages"][1]["content"][0]["type"], "tool_use");
    assert_eq!(mapped["messages"][1]["content"][0]["input"]["key"], "x");
    assert_eq!(mapped["messages"][2]["content"][0]["type"], "tool_result");
    assert_eq!(mapped["tools"][0]["input_schema"]["type"], "object");
    assert_eq!(mapped["tool_choice"]["type"], "auto");
}

#[test]
fn responses_to_chat_text_and_tool_shape() {
    let mapped = request(
        AdapterKind::ResponsesToChat,
        json!({
            "model":"m", "instructions":"Be concise", "input":[
                {"role":"user","content":"Hello"},
                {"type":"function_call","call_id":"call-1","name":"lookup","arguments":"{\"key\":\"x\"}"},
                {"type":"function_call_output","call_id":"call-1","output":"found"}
            ], "max_output_tokens":32, "tool_choice":"required"
        }),
    );
    assert_eq!(mapped["messages"][0]["role"], "system");
    assert_eq!(mapped["messages"][1]["content"], "Hello");
    assert_eq!(
        mapped["messages"][2]["tool_calls"][0]["function"]["arguments"],
        "{\"key\":\"x\"}"
    );
    assert_eq!(mapped["messages"][3]["role"], "tool");
    assert_eq!(mapped["max_completion_tokens"], 32);
}

#[test]
fn responses_history_groups_parallel_calls_and_matches_results() {
    let input = json!({"model":"m","input":[
        {"role":"user","content":"Find both"},
        {"type":"function_call","call_id":"a","name":"lookup","arguments":"{\"key\":\"a\"}"},
        {"type":"function_call","call_id":"b","name":"lookup","arguments":"{\"key\":\"b\"}"},
        {"type":"function_call_output","call_id":"b","output":"B"},
        {"type":"function_call_output","call_id":"a","output":"A"},
        {"role":"user","content":"Summarize"}
    ]});
    let chat = request(AdapterKind::ResponsesToChat, input.clone());
    assert_eq!(chat["messages"].as_array().unwrap().len(), 5);
    assert_eq!(chat["messages"][1]["tool_calls"][0]["id"], "a");
    assert_eq!(chat["messages"][1]["tool_calls"][1]["id"], "b");
    assert_eq!(chat["messages"][2]["tool_call_id"], "b");
    assert_eq!(chat["messages"][3]["tool_call_id"], "a");
    let anthropic = request(
        AdapterKind::ResponsesToMessages,
        json!({"max_output_tokens":16,"model":"m","input":input["input"]}),
    );
    assert_eq!(
        anthropic["messages"][1]["content"]
            .as_array()
            .unwrap()
            .len(),
        2
    );
}

#[test]
fn responses_history_rejects_unmatched_or_ambiguous_tool_turns() {
    let base = json!({"model":"m","input":[
        {"type":"function_call","call_id":"a","name":"lookup","arguments":"{}"},
        {"type":"function_call","call_id":"b","name":"lookup","arguments":"{}"},
        {"type":"function_call_output","call_id":"a","output":"A"},
        {"type":"function_call_output","call_id":"b","output":"B"}
    ]});
    for kind in [
        AdapterKind::ResponsesToChat,
        AdapterKind::ResponsesToMessages,
    ] {
        let mut source = base.clone();
        source["max_output_tokens"] = json!(16);
        source["input"][3]["call_id"] = json!("unknown");
        assert_eq!(
            convert_request(kind, &serde_json::to_vec(&source).unwrap())
                .unwrap_err()
                .path,
            "$.input[3].call_id"
        );
        source["input"][3]["call_id"] = json!("b");
        source["input"][2] = json!({"role":"user","content":"interrupt"});
        assert_eq!(
            convert_request(kind, &serde_json::to_vec(&source).unwrap())
                .unwrap_err()
                .path,
            "$.input[2]"
        );
        source["input"][2] = json!({"type":"function_call_output","call_id":"a","output":"A"});
        source["input"][3] =
            json!({"type":"function_call","call_id":"c","name":"lookup","arguments":"{}"});
        assert_eq!(
            convert_request(kind, &serde_json::to_vec(&source).unwrap())
                .unwrap_err()
                .path,
            "$.input[3]"
        );
    }
}

#[test]
fn messages_to_chat_preserves_text_tools_and_limits() {
    let mapped = request(
        AdapterKind::MessagesToChat,
        json!({
            "model":"m", "system":"system", "max_tokens":64,
            "messages":[
                {"role":"assistant","content":[{"type":"text","text":"I will look"},{"type":"tool_use","id":"t1","name":"lookup","input":{"q":"x"}}]},
                {"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"answer"}]}
            ],
            "tools":[{"name":"lookup","input_schema":{"type":"object"}}],
            "tool_choice":{"type":"tool","name":"lookup"},
            "stop_sequences":[]
        }),
    );
    assert_eq!(mapped["messages"][0]["role"], "system");
    assert_eq!(mapped["messages"][1]["content"], "I will look");
    assert_eq!(
        mapped["messages"][1]["tool_calls"][0]["function"]["name"],
        "lookup"
    );
    assert_eq!(mapped["messages"][2]["role"], "tool");
    assert!(mapped.get("stop").is_none());
    assert_eq!(mapped["max_completion_tokens"], 64);
}

#[test]
fn anthropic_response_to_both_client_shapes_keeps_native_usage() {
    let source = json!({"id":"msg-1","type":"message","role":"assistant","model":"m",
        "content":[{"type":"text","text":"Result"},{"type":"tool_use","id":"t1","name":"lookup","input":{"q":"x"}}],
        "stop_reason":"tool_use","stop_sequence":null,"usage":{"input_tokens":12,"output_tokens":5}});
    let (responses, native) = response(AdapterKind::ResponsesToMessages, source.clone());
    assert_eq!(responses["output"][0]["content"][0]["text"], "Result");
    assert!(responses["created_at"].as_u64().is_some());
    assert_eq!(responses["parallel_tool_calls"], true);
    assert_eq!(responses["tool_choice"], "auto");
    assert_eq!(responses["tools"], json!([]));
    assert_eq!(
        responses["output"][0]["content"][0]["annotations"],
        json!([])
    );
    assert_eq!(
        responses["usage"]["output_tokens_details"]["reasoning_tokens"],
        0
    );
    assert_eq!(responses["output"][0]["status"], "completed");
    assert_eq!(responses["output"][1]["id"], "fc_t1");
    assert_eq!(responses["output"][1]["type"], "function_call");
    assert_eq!(responses["usage"]["total_tokens"], 17);
    assert_eq!(native["input_tokens"], 12);
}

#[test]
fn anthropic_nullable_response_metadata_is_accepted_but_content_is_rejected() {
    let mut source = json!({"id":"msg-1","type":"message","role":"assistant","model":"m",
        "content":[{"type":"text","text":"Done","citations":null}],
        "stop_reason":"end_turn","stop_sequence":null,"stop_details":null,
        "container":null,"diagnostics":null,
        "usage":{"input_tokens":2,"output_tokens":3}});
    let (converted, native) = response(AdapterKind::ResponsesToMessages, source.clone());
    assert_eq!(converted["output"][0]["content"][0]["text"], "Done");
    assert_eq!(native["input_tokens"], 2);
    for (pointer, path) in [
        ("/stop_details", "$.stop_details"),
        ("/container", "$.container"),
        ("/diagnostics", "$.diagnostics"),
        ("/content/0/citations", "$.content[0].citations"),
    ] {
        *source.pointer_mut(pointer).unwrap() = json!({"unexpected":true});
        let failure = convert_response(
            AdapterKind::ResponsesToMessages,
            &serde_json::to_vec(&source).unwrap(),
            convert_request(
                AdapterKind::ResponsesToMessages,
                &serde_json::to_vec(&json!({"model":"m","input":"Hi","max_output_tokens":16}))
                    .unwrap(),
            )
            .unwrap()
            .response_context
            .as_ref(),
        )
        .unwrap_err();
        assert_eq!(failure.path, path);
        assert_eq!(failure.native_usage.unwrap()["output_tokens"], 3);
        *source.pointer_mut(pointer).unwrap() = Value::Null;
    }
}

#[test]
fn chat_response_to_both_client_shapes_keeps_native_usage() {
    let source = json!({"id":"chat-1","object":"chat.completion","model":"m","created":12,
        "choices":[{"index":0,"message":{"role":"assistant","content":"Done","tool_calls":[{"id":"t1","type":"function","function":{"name":"lookup","arguments":"{\"q\":\"x\"}"}}]},"finish_reason":"tool_calls"}],
        "usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}});
    let (responses, native) = response(AdapterKind::ResponsesToChat, source.clone());
    assert_eq!(responses["output"][0]["content"][0]["text"], "Done");
    assert_eq!(responses["output"][1]["type"], "function_call");
    assert_eq!(responses["usage"]["total_tokens"], 18);
    assert_eq!(native["completion_tokens"], 7);
    let (messages, native) = response(AdapterKind::MessagesToChat, source);
    assert_eq!(messages["content"][1]["type"], "tool_use");
    assert_eq!(messages["stop_reason"], "tool_use");
    assert_eq!(messages["usage"]["output_tokens"], 7);
    assert_eq!(native["prompt_tokens"], 11);
}

#[test]
fn preserves_streaming_and_rejects_fields_that_would_be_lost() {
    let stream = json!({"model":"m","input":"Hi","stream":true});
    let mapped = request(AdapterKind::ResponsesToChat, stream);
    assert_eq!(mapped["stream"], true);
    assert_eq!(mapped["stream_options"]["include_usage"], true);
    let mapped = request(
        AdapterKind::ResponsesToMessages,
        json!({"model":"m","input":"Hi","max_output_tokens":16,"stream":true}),
    );
    assert_eq!(mapped["stream"], true);
    let mapped = request(
        AdapterKind::MessagesToChat,
        json!({"model":"m","messages":[{"role":"user","content":"Hi"}],"max_tokens":16,"stream":true}),
    );
    assert_eq!(mapped["stream"], true);
    assert_eq!(mapped["stream_options"]["include_usage"], true);
    assert_eq!(
        convert_request(
            AdapterKind::ResponsesToChat,
            br#"{"model":"m","input":"Hi","stream":"true"}"#
        )
        .unwrap_err()
        .path,
        "$.stream"
    );
    let image = json!({"model":"m","input":[{"role":"user","content":[{"type":"input_image","image_url":"https://example.test/x"}]}]});
    assert_eq!(
        convert_request(
            AdapterKind::ResponsesToChat,
            &serde_json::to_vec(&image).unwrap()
        )
        .unwrap_err()
        .path,
        "$.input[0].content[0].image_url"
    );
    let hosted_tool = json!({"model":"m","input":"Hi","tools":[{"type":"web_search_preview"}]});
    assert_eq!(
        convert_request(
            AdapterKind::ResponsesToChat,
            &serde_json::to_vec(&hosted_tool).unwrap()
        )
        .unwrap_err()
        .path,
        "$.tools[0].type"
    );
    let stateful = json!({"model":"m","input":"Hi","previous_response_id":"resp-old"});
    assert_eq!(
        convert_request(
            AdapterKind::ResponsesToChat,
            &serde_json::to_vec(&stateful).unwrap()
        )
        .unwrap_err()
        .path,
        "$.previous_response_id"
    );
}

#[test]
fn preserves_native_usage_details_and_rejects_unportable_output() {
    let cached = json!({"id":"msg-1","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"Hi"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1,"cache_read_input_tokens":4}});
    let (mapped, native) = response(AdapterKind::ResponsesToMessages, cached);
    assert_eq!(mapped["usage"]["input_tokens"], 5);
    assert_eq!(mapped["usage"]["input_tokens_details"]["cached_tokens"], 4);
    assert_eq!(mapped["usage"]["total_tokens"], 6);
    assert_eq!(native["cache_read_input_tokens"], 4);
    let reasoning = json!({"id":"chat-1","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"Hi","reasoning_content":"secret"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}});
    let context = convert_request(
        AdapterKind::ResponsesToChat,
        br#"{"model":"m","input":"Hi"}"#,
    )
    .unwrap()
    .response_context;
    let failure = convert_response(
        AdapterKind::ResponsesToChat,
        &serde_json::to_vec(&reasoning).unwrap(),
        context.as_ref(),
    )
    .unwrap_err();
    assert_eq!(failure.path, "$.choices[0].message.reasoning_content");
    assert_eq!(failure.native_usage.unwrap()["prompt_tokens"], 1);
}

#[test]
fn chat_usage_details_are_preserved_and_mapped_without_duplicate_tokens() {
    let source = json!({"id":"chat-1","object":"chat.completion","created":10,"model":"m",
        "choices":[{"index":0,"message":{"role":"assistant","content":"Hi"},"finish_reason":"stop"}],
        "usage":{"prompt_tokens":8,"completion_tokens":4,"total_tokens":12,
            "prompt_tokens_details":{"cached_tokens":3,"cache_write_tokens":2},
            "completion_tokens_details":{"reasoning_tokens":1}}});
    let (mapped, native) = response(AdapterKind::ResponsesToChat, source.clone());
    assert_eq!(mapped["usage"]["input_tokens"], 8);
    assert_eq!(mapped["usage"]["input_tokens_details"]["cached_tokens"], 3);
    assert_eq!(
        mapped["usage"]["input_tokens_details"]["cache_write_tokens"],
        2
    );
    assert_eq!(
        mapped["usage"]["output_tokens_details"]["reasoning_tokens"],
        1
    );
    assert_eq!(mapped["usage"]["total_tokens"], 12);
    assert_eq!(native["prompt_tokens_details"]["cached_tokens"], 3);
    let (messages, native) = response(AdapterKind::MessagesToChat, source);
    assert_eq!(messages["usage"]["input_tokens"], 3);
    assert_eq!(messages["usage"]["cache_read_input_tokens"], 3);
    assert_eq!(messages["usage"]["cache_creation_input_tokens"], 2);
    assert!(messages["usage"]["cache_creation"].is_null());
    assert_eq!(native["completion_tokens_details"]["reasoning_tokens"], 1);
}

#[test]
fn messages_usage_maps_cache_buckets_and_rejects_invalid_totals() {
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
        let mut source = json!({"id":"chat-1","object":"chat.completion","model":"m",
            "choices":[{"index":0,"message":{"role":"assistant","content":"Hi"},"finish_reason":"stop"}],
            "usage":{"prompt_tokens":8,"completion_tokens":4,"total_tokens":12}});
        if let Some(details) = details {
            source["usage"]["prompt_tokens_details"] = details;
        }
        let result = convert_response(
            AdapterKind::MessagesToChat,
            &serde_json::to_vec(&source).unwrap(),
            None,
        );
        if let Some((input, read, write)) = expected {
            let result = result.unwrap();
            assert_eq!(result.native_usage, *source["usage"].as_object().unwrap());
            let body: Value = serde_json::from_slice(&result.body).unwrap();
            assert_eq!(body["usage"]["input_tokens"], input);
            assert_eq!(body["usage"]["cache_read_input_tokens"], read);
            assert_eq!(body["usage"]["cache_creation_input_tokens"], write);
            assert!(body["usage"]["cache_creation"].is_null());
        } else {
            let failure = result.unwrap_err();
            assert_eq!(
                failure.native_usage.unwrap(),
                *source["usage"].as_object().unwrap()
            );
        }
    }
}

#[test]
fn maps_tool_choice_none_for_both_upstream_protocols() {
    let responses = json!({"model":"m","input":"Hi","max_output_tokens":16,"tool_choice":"none"});
    assert_eq!(
        request(AdapterKind::ResponsesToMessages, responses.clone())["tool_choice"],
        json!({"type":"none"})
    );
    assert_eq!(
        request(AdapterKind::ResponsesToChat, responses)["tool_choice"],
        "none"
    );
    let messages = json!({"model":"m","max_tokens":16,"messages":[{"role":"user","content":"Hi"}],"tool_choice":{"type":"none"}});
    assert_eq!(
        request(AdapterKind::MessagesToChat, messages)["tool_choice"],
        "none"
    );
}

#[test]
fn response_echo_uses_original_nondefault_request_context() {
    let source_request = json!({"model":"logical","input":"Hi","max_output_tokens":16,
        "instructions":"Be terse","temperature":0.3,"top_p":0.8,
        "tools":[{"type":"function","name":"lookup","description":"Lookup","parameters":{"type":"object","properties":{}},"strict":false}],
        "tool_choice":"required","parallel_tool_calls":false});
    let converted_request = convert_request(
        AdapterKind::ResponsesToChat,
        &serde_json::to_vec(&source_request).unwrap(),
    )
    .unwrap();
    let upstream_request: Value = serde_json::from_slice(&converted_request.body).unwrap();
    assert_eq!(upstream_request["tool_choice"], "required");
    assert_eq!(upstream_request["parallel_tool_calls"], false);
    let upstream_response = json!({"id":"chat-1","object":"chat.completion","created":10,"model":"physical",
        "choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"t1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}],
        "usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}});
    let converted = convert_response(
        AdapterKind::ResponsesToChat,
        &serde_json::to_vec(&upstream_response).unwrap(),
        converted_request.response_context.as_ref(),
    )
    .unwrap();
    let result: Value = serde_json::from_slice(&converted.body).unwrap();
    assert_eq!(result["model"], "logical");
    assert_eq!(result["tools"], source_request["tools"]);
    assert_eq!(result["tool_choice"], "required");
    assert_eq!(result["parallel_tool_calls"], false);
    assert_eq!(result["instructions"], "Be terse");
    assert_eq!(result["max_output_tokens"], 16);
    assert_eq!(result["temperature"], 0.3);
    assert_eq!(result["top_p"], 0.8);
    let converted_anthropic = convert_request(
        AdapterKind::ResponsesToMessages,
        &serde_json::to_vec(&source_request).unwrap(),
    )
    .unwrap();
    let anthropic_request: Value = serde_json::from_slice(&converted_anthropic.body).unwrap();
    assert_eq!(
        anthropic_request["tool_choice"],
        json!({"type":"any","disable_parallel_tool_use":true})
    );
    let anthropic_response = json!({"id":"msg-1","type":"message","role":"assistant","model":"physical",
        "content":[{"type":"tool_use","id":"t1","name":"lookup","input":{}}],
        "stop_reason":"tool_use","usage":{"input_tokens":3,"output_tokens":2}});
    let converted = convert_response(
        AdapterKind::ResponsesToMessages,
        &serde_json::to_vec(&anthropic_response).unwrap(),
        converted_anthropic.response_context.as_ref(),
    )
    .unwrap();
    let result: Value = serde_json::from_slice(&converted.body).unwrap();
    assert_eq!(result["model"], "logical");
    assert_eq!(result["tools"], source_request["tools"]);
    assert_eq!(result["tool_choice"], "required");
    assert_eq!(result["parallel_tool_calls"], false);
}

#[test]
fn missing_response_context_rejects_with_native_usage() {
    let source = json!({"id":"chat-1","object":"chat.completion","created":10,"model":"physical",
        "choices":[{"index":0,"message":{"role":"assistant","content":"Hi"},"finish_reason":"stop"}],
        "usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}});
    let failure = convert_response(
        AdapterKind::ResponsesToChat,
        &serde_json::to_vec(&source).unwrap(),
        None,
    )
    .unwrap_err();
    assert_eq!(failure.reason, "Responses request context is required");
    assert_eq!(failure.native_usage.unwrap()["total_tokens"], 5);
}

#[test]
fn accepts_standard_chat_metadata_and_null_refusal() {
    let source = json!({"id":"chat-1","object":"chat.completion","created":10,"model":"m",
        "system_fingerprint":"fp_abc","service_tier":"default","obfuscation":"padding",
        "choices":[{"index":0,"message":{"role":"assistant","content":"Hi","refusal":null},"finish_reason":"stop"}],
        "usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}});
    let (responses, _) = response(AdapterKind::ResponsesToChat, source.clone());
    assert_eq!(responses["service_tier"], "default");
    let (messages, _) = response(AdapterKind::MessagesToChat, source.clone());
    assert_eq!(messages["content"][0]["text"], "Hi");
    let mut refusal = source;
    refusal["choices"][0]["message"]["refusal"] = json!("I cannot help");
    let context = convert_request(
        AdapterKind::ResponsesToChat,
        br#"{"model":"m","input":"Hi"}"#,
    )
    .unwrap()
    .response_context;
    let failure = convert_response(
        AdapterKind::ResponsesToChat,
        &serde_json::to_vec(&refusal).unwrap(),
        context.as_ref(),
    )
    .unwrap_err();
    assert_eq!(failure.path, "$.choices[0].message.refusal");
    assert!(failure.usage_verified);
    assert_eq!(failure.native_usage.unwrap()["total_tokens"], 5);
}

#[test]
fn generated_response_items_can_be_replayed_without_losing_text_or_tools() {
    let upstream = json!({"id":"msg-1","type":"message","role":"assistant","model":"m",
        "content":[{"type":"text","text":"I will look"},{"type":"tool_use","id":"t1","name":"lookup","input":{"key":"x"}}],
        "stop_reason":"tool_use","usage":{"input_tokens":2,"output_tokens":3}});
    let (generated, _) = response(AdapterKind::ResponsesToMessages, upstream);
    let items = generated["output"].as_array().unwrap();
    let replay = json!({"model":"m","max_output_tokens":16,
        "input":[items[0],items[1],{"type":"function_call_output","call_id":"t1","output":"found"}]});
    let chat = request(AdapterKind::ResponsesToChat, replay.clone());
    assert_eq!(chat["messages"][0]["content"], "I will look");
    assert_eq!(chat["messages"][1]["tool_calls"][0]["id"], "t1");
    assert_eq!(chat["messages"][2]["role"], "tool");
    let anthropic = request(AdapterKind::ResponsesToMessages, replay.clone());
    assert_eq!(anthropic["messages"][1]["content"][0]["type"], "tool_use");
    let mut annotated = replay.clone();
    annotated["input"][0]["content"][0]["annotations"] =
        json!([{"type":"url_citation","url":"https://example.test"}]);
    assert_eq!(
        convert_request(
            AdapterKind::ResponsesToChat,
            &serde_json::to_vec(&annotated).unwrap()
        )
        .unwrap_err()
        .path,
        "$.input[0].content[0].annotations"
    );
    let mut unfinished = replay;
    unfinished["input"][1]["status"] = json!("in_progress");
    assert_eq!(
        convert_request(
            AdapterKind::ResponsesToChat,
            &serde_json::to_vec(&unfinished).unwrap()
        )
        .unwrap_err()
        .path,
        "$.input[1].status"
    );
}

#[test]
fn portable_tools_require_explicit_strict_false() {
    let mut source = json!({"model":"m","input":"Hi","max_output_tokens":16,
        "tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}}]});
    assert_eq!(
        convert_request(
            AdapterKind::ResponsesToChat,
            &serde_json::to_vec(&source).unwrap()
        )
        .unwrap_err()
        .path,
        "$.tools[0].strict"
    );
    source["tools"][0]["strict"] = json!(true);
    assert_eq!(
        convert_request(
            AdapterKind::ResponsesToMessages,
            &serde_json::to_vec(&source).unwrap()
        )
        .unwrap_err()
        .path,
        "$.tools[0].strict"
    );
    source["tools"][0]["strict"] = json!(false);
    assert_eq!(
        request(AdapterKind::ResponsesToChat, source)["tools"][0]["function"]["name"],
        "lookup"
    );
}

#[test]
fn nonempty_messages_stop_sequences_fail_before_upstream_dispatch() {
    let source = json!({"model":"m","max_tokens":16,"messages":[{"role":"user","content":"Hi"}],"stop_sequences":["END"]});
    assert_eq!(
        convert_request(
            AdapterKind::MessagesToChat,
            &serde_json::to_vec(&source).unwrap()
        )
        .unwrap_err()
        .path,
        "$.stop_sequences"
    );
}

#[test]
fn malformed_provider_usage_is_observed_but_unverified() {
    let source = json!({"id":"chat-1","object":"chat.completion","created":10,"model":"m",
        "choices":[{"index":0,"message":{"role":"assistant","content":"Hi"},"finish_reason":"stop"}],
        "usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":9}});
    let context = convert_request(
        AdapterKind::ResponsesToChat,
        br#"{"model":"m","input":"Hi"}"#,
    )
    .unwrap()
    .response_context;
    let failure = convert_response(
        AdapterKind::ResponsesToChat,
        &serde_json::to_vec(&source).unwrap(),
        context.as_ref(),
    )
    .unwrap_err();
    assert!(!failure.usage_verified);
    assert_eq!(failure.observed_usage_raw.unwrap()["total_tokens"], 9);
    assert_eq!(failure.native_usage.unwrap()["prompt_tokens"], 3);
}

#[test]
fn rejects_tool_order_and_unrepresentable_metadata() {
    let reordered = json!({"model":"m","max_tokens":16,"messages":[{"role":"assistant","content":[
        {"type":"tool_use","id":"t1","name":"lookup","input":{}},
        {"type":"text","text":"after"}
    ]}]});
    assert_eq!(
        convert_request(
            AdapterKind::MessagesToChat,
            &serde_json::to_vec(&reordered).unwrap()
        )
        .unwrap_err()
        .path,
        "$.messages[0].content[1].type"
    );
    let created = json!({"id":"chat-1","object":"chat.completion","model":"m","created":10,
        "choices":[{"index":0,"message":{"role":"assistant","content":"Done"},"finish_reason":"stop"}],
        "usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}});
    let (mapped, _) = response(AdapterKind::MessagesToChat, created);
    assert_eq!(mapped["content"][0]["text"], "Done");
}
