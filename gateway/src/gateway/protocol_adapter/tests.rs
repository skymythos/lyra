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
            ], "max_output_tokens":32, "tool_choice":"required",
            "tools":[{"type":"function","name":"lookup","parameters":{"type":"object"},"strict":false}]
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

#[test]
fn client_request_shapes_preserve_text_and_tool_history() {
    let messages = json!({"model":"m","max_tokens":64,"stream":true,
        "metadata":{"user_id":"user"},
        "system":[{"type":"text","text":"first"},{"type":"text","text":"second","cache_control":{"type":"ephemeral"}}],
        "tools":[{"name":"read","input_schema":{"type":"object"},"eager_input_streaming":true,"cache_control":{"type":"ephemeral"}}],
        "messages":[{"role":"assistant","content":[{"type":"tool_use","id":"call","name":"read","input":{}}]},
            {"role":"user","content":[{"type":"tool_result","tool_use_id":"call","content":[{"type":"text","text":"result"}]},{"type":"text","text":"continue","cache_control":{"type":"ephemeral"}}]}]});
    let mapped = request(AdapterKind::MessagesToChat, messages.clone());
    assert_eq!(mapped["messages"][0]["content"], "first");
    assert_eq!(mapped["messages"][1]["content"], "second");
    assert_eq!(mapped["messages"][3]["role"], "tool");
    assert_eq!(mapped["messages"][3]["tool_call_id"], "call");
    assert_eq!(mapped["messages"][3]["content"], "result");
    assert_eq!(mapped["messages"][4]["content"], "continue");
    assert!(
        super::preflight_with_stream(
            "/v1/messages",
            &serde_json::to_vec(&messages).unwrap(),
            true
        )
        .candidates()
        .contains(&"openai_chat_completions")
    );

    let responses = json!({"model":"m","max_output_tokens":64,"stream":true,"store":false,"include":[],
        "text":{"format":{"type":"text"}},"prompt_cache_key":"key","client_metadata":{"session_id":"id"},
        "input":[{"role":"developer","content":[{"type":"input_text","text":"a"},{"type":"input_text","text":"b"}]},
            {"role":"system","content":"c"},{"role":"user","content":"hello"},
            {"type":"function_call","call_id":"call","name":"read","arguments":"{}"},
            {"type":"function_call_output","call_id":"call","output":"result"}],
        "tools":[{"type":"function","name":"read","parameters":{"type":"object"},"strict":false}],"parallel_tool_calls":true});
    let mapped = request(AdapterKind::ResponsesToMessages, responses.clone());
    assert_eq!(mapped["system"][0]["text"], "ab");
    assert_eq!(mapped["system"][1]["text"], "c");
    assert_eq!(mapped["messages"][2]["content"][0]["tool_use_id"], "call");
    assert_eq!(mapped["messages"][2]["content"][0]["content"], "result");
    assert!(
        super::preflight_with_stream(
            "/v1/responses",
            &serde_json::to_vec(&responses).unwrap(),
            true
        )
        .candidates()
        .contains(&"anthropic_messages")
    );
}

#[test]
fn client_request_unsupported_semantics_remain_rejected() {
    let base = json!({"model":"m","max_output_tokens":64,"input":"hi"});
    for extra in [
        json!({"store":true}),
        json!({"include":["reasoning.encrypted_content"]}),
        json!({"reasoning":{"summary":"auto"}}),
        json!({"text":{"format":{"type":"json_object"}}}),
        json!({"previous_response_id":"id"}),
        json!({"client_metadata":{"unknown":"x"}}),
        json!({"tools":[{"type":"function","name":"f","parameters":{},"strict":true}]}),
        json!({"tools":[{"type":"namespace","name":"n","tools":[]}]}),
        json!({"input":[{"role":"user","content":"a"},{"role":"developer","content":"b"}]}),
    ] {
        let mut input = base.clone();
        input
            .as_object_mut()
            .unwrap()
            .extend(extra.as_object().unwrap().clone());
        assert!(
            convert_request(
                AdapterKind::ResponsesToMessages,
                &serde_json::to_vec(&input).unwrap()
            )
            .is_err(),
            "{extra}"
        );
    }
    let input = json!({"model":"m","max_tokens":10,"messages":[{"role":"user","content":[{"type":"text","text":"x","cache_control":{"type":"other"}}]}]});
    assert!(
        convert_request(
            AdapterKind::MessagesToChat,
            &serde_json::to_vec(&input).unwrap()
        )
        .is_err()
    );
}

#[test]
fn named_response_choice_requires_declared_top_level_function() {
    let mut source = json!({"model":"m","input":"hi","max_output_tokens":64,
        "parallel_tool_calls":false,
        "tools":[{"type":"function","name":"lookup","parameters":{"type":"object"},"strict":false},
            {"type":"namespace","name":"ns","tools":[{"type":"function","name":"other","parameters":{},"strict":false}]}],
        "tool_choice":{"type":"function","name":"lookup"}});
    assert_eq!(
        request(AdapterKind::ResponsesToMessages, source.clone())["tool_choice"],
        json!({"type":"tool","name":"lookup","disable_parallel_tool_use":true})
    );
    assert_eq!(
        request(AdapterKind::ResponsesToChat, source.clone())["tool_choice"],
        json!({"type":"function","function":{"name":"lookup"}})
    );
    for choice in [
        json!({"type":"function","name":"other"}),
        json!({"type":"function","name":"ns__other"}),
        json!({"type":"function","name":"lookup","namespace":"ns"}),
        json!({"type":"custom","name":"lookup"}),
        json!({"type":"function"}),
    ] {
        source["tool_choice"] = choice;
        let raw = serde_json::to_vec(&source).unwrap();
        for kind in [
            AdapterKind::ResponsesToMessages,
            AdapterKind::ResponsesToChat,
        ] {
            assert!(convert_request(kind, &raw).is_err());
            assert!(
                !preflight_with_stream("/v1/responses", &raw, false)
                    .candidates()
                    .contains(&kind.upstream_protocol())
            );
        }
    }
}

#[test]
fn codex_empty_reasoning_namespace_round_trip_and_collisions() {
    let source = json!({"model":"m","max_output_tokens":64,"stream":true,"reasoning":{},
        "include":["reasoning.encrypted_content"],"store":false,
        "input":[{"role":"developer","content":"rules"},{"role":"user","content":"hi"}],
        "tools":[{"type":"namespace","name":"message_user","description":"namespace description","tools":[{"type":"function","name":"request_user_input","description":"function description","strict":false,"parameters":{"type":"object"}}]}]});
    let converted = convert_request(
        AdapterKind::ResponsesToMessages,
        &serde_json::to_vec(&source).unwrap(),
    )
    .unwrap();
    let mapped: Value = serde_json::from_slice(&converted.body).unwrap();
    assert_eq!(
        mapped["tools"][0]["name"],
        "message_user__request_user_input"
    );
    assert!(
        mapped["tools"][0]["description"]
            .as_str()
            .unwrap()
            .contains("namespace description")
    );
    assert!(
        mapped["tools"][0]["description"]
            .as_str()
            .unwrap()
            .contains("function description")
    );
    let native = json!({"id":"msg","type":"message","role":"assistant","model":"m","content":[{"type":"tool_use","id":"call","name":"message_user__request_user_input","input":{}}],"stop_reason":"tool_use","usage":{"input_tokens":1,"output_tokens":1}});
    let reply = convert_response(
        AdapterKind::ResponsesToMessages,
        &serde_json::to_vec(&native).unwrap(),
        converted.response_context.as_ref(),
    )
    .unwrap();
    let reply: Value = serde_json::from_slice(&reply.body).unwrap();
    assert_eq!(reply["output"][0]["namespace"], "message_user");
    assert_eq!(reply["output"][0]["name"], "request_user_input");
    assert_eq!(reply["output"][0]["call_id"], "call");
    let mut replay = source.clone();
    replay["input"] = json!([{"role":"developer","content":"rules"},{"role":"user","content":"hi"},reply["output"][0],{"type":"function_call_output","call_id":"call","output":"ok"}]);
    let mapped = request(AdapterKind::ResponsesToMessages, replay);
    assert_eq!(
        mapped["messages"][1]["content"][0]["name"],
        "message_user__request_user_input"
    );
    assert_eq!(mapped["messages"][2]["content"][0]["tool_use_id"], "call");
    let mut collision = source.clone();
    collision["tools"].as_array_mut().unwrap().push(json!({"type":"function","name":"message_user__request_user_input","strict":false,"parameters":{}}));
    assert!(
        convert_request(
            AdapterKind::ResponsesToMessages,
            &serde_json::to_vec(&collision).unwrap()
        )
        .is_err()
    );
    let mut effort = source.clone();
    effort["reasoning"] = json!({"effort":"high"});
    let target = request(AdapterKind::ResponsesToMessages, effort.clone());
    assert_eq!(target["output_config"]["effort"], "high");
    assert!(target.get("thinking").is_none());
    assert!(
        convert_request(
            AdapterKind::ResponsesToChat,
            &serde_json::to_vec(&effort).unwrap()
        )
        .is_err()
    );
    effort.as_object_mut().unwrap().remove("tools");
    assert!(
        convert_request(
            AdapterKind::ResponsesToMessages,
            &serde_json::to_vec(&effort).unwrap()
        )
        .is_err()
    );
    for extra in [
        json!({"reasoning":{"effort":"high","summary":"auto"}}),
        json!({"include":["reasoning.encrypted_content"],"reasoning":null}),
        json!({"input":[{"type":"reasoning","encrypted_content":"opaque"}]}),
    ] {
        let mut invalid = source.clone();
        invalid
            .as_object_mut()
            .unwrap()
            .extend(extra.as_object().unwrap().clone());
        assert!(
            convert_request(
                AdapterKind::ResponsesToMessages,
                &serde_json::to_vec(&invalid).unwrap()
            )
            .is_err()
        );
    }
}

#[test]
fn namespace_expansion_is_bounded_before_description_duplication() {
    let children: Vec<_> = (0..600)
        .map(|i| json!({"type":"function","name":format!("f{i}"),"strict":false,"parameters":{}}))
        .collect();
    let source = json!({"model":"m","max_output_tokens":16,"input":"hi","tools":[{"type":"namespace","name":"n","description":"x".repeat(2000),"tools":children}]});
    let raw = serde_json::to_vec(&source).unwrap();
    assert!(raw.len() < super::preflight::MAX_PREFLIGHT_BYTES);
    assert!(convert_request(AdapterKind::ResponsesToMessages, &raw).is_err());
    assert!(
        !super::preflight_with_stream("/v1/responses", &raw, true)
            .candidates()
            .contains(&"anthropic_messages")
    );
    let children: Vec<_> = (0..1025)
        .map(|i| json!({"type":"function","name":format!("f{i}"),"strict":false,"parameters":{}}))
        .collect();
    let source = json!({"model":"m","max_output_tokens":16,"input":"hi","tools":[{"type":"namespace","name":"n","tools":children}]});
    assert!(
        convert_request(
            AdapterKind::ResponsesToMessages,
            &serde_json::to_vec(&source).unwrap()
        )
        .is_err()
    );
}

#[test]
fn tool_result_id_is_validated_and_unqualified_alias_cannot_be_replayed() {
    let mut source = json!({"model":"m","max_output_tokens":16,"input":[
        {"type":"function_call","namespace":"n","name":"f","call_id":"call","arguments":"{}"},
        {"type":"function_call_output","id":"item","call_id":"call","output":"ok"}],
        "tools":[{"type":"namespace","name":"n","tools":[{"type":"function","name":"f","strict":false,"parameters":{}}]}]});
    let mapped = request(AdapterKind::ResponsesToMessages, source.clone());
    assert_eq!(mapped["messages"][1]["content"][0]["tool_use_id"], "call");
    source["input"][1]["id"] = json!(5);
    assert!(
        convert_request(
            AdapterKind::ResponsesToMessages,
            &serde_json::to_vec(&source).unwrap()
        )
        .is_err()
    );
    source["input"][1]["id"] = json!("item");
    source["input"][0]
        .as_object_mut()
        .unwrap()
        .remove("namespace");
    source["input"][0]["name"] = json!("n__f");
    assert!(
        convert_request(
            AdapterKind::ResponsesToMessages,
            &serde_json::to_vec(&source).unwrap()
        )
        .is_err()
    );
}

#[test]
fn converts_observational_metadata_without_dropping_filtered_output_or_citations() {
    let source = json!({"id":"chat-1","object":"chat.completion","model":"m",
        "prompt_filter_results":[{"prompt_index":0,"content_filter_results":{"hate":{"filtered":false}}}],
        "routing":{"serving_pipereplica":"private"},
        "choices":[{"index":0,"content_filter_results":{"hate":{"filtered":false}},"message":{"role":"assistant","content":"Hi","annotations":[]},"finish_reason":"stop"}],
        "usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}});
    let (messages, _) = response(AdapterKind::MessagesToChat, source.clone());
    assert_eq!(messages["content"][0]["text"], "Hi");
    assert!(!messages.to_string().contains("private"));
    let mut blocked = source.clone();
    blocked["choices"][0]["content_filter_results"]["hate"]["filtered"] = json!(true);
    let mut annotated = source;
    annotated["choices"][0]["message"]["annotations"] = json!([{"type":"url_citation"}]);
    for value in [blocked, annotated] {
        assert!(chat_response(&value, true, None).is_err());
    }
}

#[test]
fn messages_tool_result_accepts_explicit_success_and_rejects_errors() {
    let input = json!({"model":"m","max_tokens":4096,"stream":true,
        "system":[{"type":"text","text":"system","cache_control":{"type":"ephemeral"}}],
        "tools":[{"name":"read","input_schema":{"type":"object"},"eager_input_streaming":true,"cache_control":{"type":"ephemeral"}}],
        "messages":[{"role":"user","content":[{"type":"text","text":"read"}]},
            {"role":"assistant","content":[{"type":"tool_use","id":"call","name":"read","input":{"path":"file"}}]},
            {"role":"user","content":[{"type":"tool_result","tool_use_id":"call","content":"result","is_error":false,"cache_control":{"type":"ephemeral"}}]}]});
    let raw = serde_json::to_vec(&input).unwrap();
    assert!(
        super::preflight_with_stream("/v1/messages", &raw, true)
            .candidates()
            .contains(&"openai_chat_completions")
    );
    let mapped = request(AdapterKind::MessagesToChat, input.clone());
    assert_eq!(mapped["messages"][3]["role"], "tool");
    assert_eq!(mapped["messages"][3]["tool_call_id"], "call");
    assert_eq!(mapped["messages"][3]["content"], "result");
    for bad in [json!(true), json!(null), json!("false")] {
        let mut bad_input = input.clone();
        bad_input["messages"][2]["content"][0]["is_error"] = bad;
        let raw = serde_json::to_vec(&bad_input).unwrap();
        assert_eq!(
            convert_request(AdapterKind::MessagesToChat, &raw)
                .unwrap_err()
                .path,
            "$.messages[2].content[0].is_error"
        );
        assert!(
            !super::preflight_with_stream("/v1/messages", &raw, true)
                .candidates()
                .contains(&"openai_chat_completions")
        );
    }
}

fn portable_output_examples() -> (Value, Value) {
    let schema = json!({"type":"object","properties":{"code":{"type":"string"}},"required":["code"],"additionalProperties":false});
    let responses = json!({"model":"m","input":"Hi","max_output_tokens":512,
        "reasoning":{"effort":"low"},
        "text":{"format":{"type":"json_schema","name":"code","strict":true,"schema":schema}}});
    let messages = json!({"model":"m","messages":[{"role":"user","content":"Hi"}],"max_tokens":512,
        "thinking":{"type":"adaptive"},
        "output_config":{"effort":"low","format":{"type":"json_schema","schema":schema}}});
    (responses, messages)
}

#[test]
fn structured_output_and_effort_travel_together_without_losing_constraints() {
    let (mut responses, mut messages) = portable_output_examples();
    for level in ["low", "medium", "high"] {
        responses["reasoning"]["effort"] = json!(level);
        messages["output_config"]["effort"] = json!(level);
        let upstream = request(AdapterKind::ResponsesToMessages, responses.clone());
        assert_eq!(
            upstream["thinking"],
            json!({"type":"adaptive","display":"omitted"})
        );
        assert_eq!(upstream["output_config"], messages["output_config"]);
        for (kind, source) in [
            (AdapterKind::ResponsesToChat, &responses),
            (AdapterKind::MessagesToChat, &messages),
        ] {
            let chat = request(kind, source.clone());
            assert_eq!(chat["reasoning_effort"], level);
            let format = &chat["response_format"];
            assert_eq!(format["type"], "json_schema");
            assert_eq!(format["json_schema"]["strict"], true);
            assert_eq!(
                format["json_schema"]["schema"],
                responses["text"]["format"]["schema"]
            );
            assert!(format["json_schema"]["name"].is_string());
        }
    }
}

#[test]
fn thinking_blocks_remain_private_and_strict_values_are_never_rewritten() {
    let (source, _) = portable_output_examples();
    let kind = AdapterKind::ResponsesToMessages;
    let ctx = convert_request(kind, &serde_json::to_vec(&source).unwrap())
        .unwrap()
        .response_context;
    let literal = json!({"code":r#"{"code":"literal"}"#}).to_string();
    let mut native = json!({"id":"msg","model":"up","type":"message","role":"assistant",
        "content":[{"type":"thinking","thinking":"private","signature":"secret"},{"type":"redacted_thinking","data":"hidden"},{"type":"text","text":literal}],
        "usage":{"input_tokens":10,"output_tokens":5},"stop_reason":"end_turn"});
    let convert = |v: &Value| convert_response(kind, &serde_json::to_vec(v).unwrap(), ctx.as_ref());
    let converted = convert(&native).unwrap();
    let output: Value = serde_json::from_slice(&converted.body).unwrap();
    assert_eq!(output["output"][0]["content"][0]["text"], literal);
    assert_eq!(output["text"], source["text"]);
    assert_eq!(output["reasoning"], source["reasoning"]);
    assert_eq!(converted.native_usage["output_tokens"], 5);
    for marker in ["private", "secret", "hidden", "signature"] {
        assert!(!output.to_string().contains(marker));
    }
    for text in [
        "broken",
        r#"{"code":3}"#,
        r#"{"code":"a","x":"b"}"#,
        r#"{}"#,
    ] {
        native["content"][2]["text"] = json!(text);
        let err = convert(&native).unwrap_err();
        assert!(err.usage_verified);
        assert_eq!(err.native_usage.unwrap()["input_tokens"], 10);
    }
    native["stop_reason"] = json!("max_tokens");
    let partial: Value = serde_json::from_slice(&convert(&native).unwrap().body).unwrap();
    assert_eq!(partial["status"], "incomplete");
    native["content"][0]["signature"] = json!(42);
    assert!(convert(&native).is_err());
}

#[test]
fn unsupported_output_constraints_and_reasoning_stay_native() {
    let (responses, messages) = portable_output_examples();
    for (field, value) in [
        ("/text/format/schema/required", json!([])),
        ("/text/format/schema/additionalProperties", json!(true)),
        (
            "/text/format/schema/properties/code",
            json!({"type":"string","pattern":"abc"}),
        ),
        ("/text/format/schema/properties/code", json!({"$ref":"#"})),
        ("/text/format/strict", json!(false)),
        ("/reasoning", json!({"effort":"low","summary":"auto"})),
        ("/reasoning", json!({"effort":"max"})),
    ] {
        let mut invalid = responses.clone();
        *invalid.pointer_mut(field).unwrap() = value;
        let bytes = serde_json::to_vec(&invalid).unwrap();
        assert_eq!(
            preflight_with_stream("/v1/responses", &bytes, true).candidates(),
            ["openai_responses"]
        );
    }
    for thinking in [
        json!({"type":"enabled","budget_tokens":1024}),
        json!({"type":"adaptive","display":"summarized"}),
        json!({"type":"disabled"}),
    ] {
        let mut invalid = messages.clone();
        invalid["thinking"] = thinking;
        let bytes = serde_json::to_vec(&invalid).unwrap();
        assert_eq!(
            preflight_with_stream("/v1/messages", &bytes, true).candidates(),
            ["anthropic_messages"]
        );
    }
}

pub(super) fn mixed_tools(kind: AdapterKind) -> Value {
    let (mut responses, mut messages) = portable_output_examples();
    if kind == AdapterKind::MessagesToChat {
        messages["tools"] = json!([{"name":"lookup","input_schema":{"type":"object"}}]);
        messages["tool_choice"] =
            json!({"type":"tool","name":"lookup","disable_parallel_tool_use":true});
        messages
    } else {
        responses["tools"] = json!([{"type":"function","name":"lookup","parameters":{"type":"object"},"strict":false}]);
        responses["parallel_tool_calls"] = json!(false);
        responses["tool_choice"] = json!({"type":"function","name":"lookup"});
        responses
    }
}

fn native_tool_output(kind: AdapterKind) -> Value {
    if kind == AdapterKind::ResponsesToMessages {
        json!({"id":"msg-1","type":"message","role":"assistant","model":"m",
            "content":[{"type":"tool_use","id":"t1","name":"lookup","input":{"key":"x"}}],
            "stop_reason":"tool_use","usage":{"input_tokens":2,"output_tokens":3}})
    } else {
        json!({"id":"chat-1","object":"chat.completion","created":1,"model":"m",
            "choices":[{"index":0,"message":{"role":"assistant","content":null,
            "tool_calls":[{"id":"t1","type":"function","function":{"name":"lookup","arguments":"{\"key\":\"x\"}"}}]},
            "finish_reason":"tool_calls"}],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}})
    }
}

#[test]
fn effort_and_schema_follow_the_declared_tool_through_its_result() {
    for kind in [
        AdapterKind::ResponsesToMessages,
        AdapterKind::ResponsesToChat,
        AdapterKind::MessagesToChat,
    ] {
        let mut source = mixed_tools(kind);
        let converted = convert_request(kind, &serde_json::to_vec(&source).unwrap()).unwrap();
        let target: Value = serde_json::from_slice(&converted.body).unwrap();
        if kind == AdapterKind::ResponsesToMessages {
            assert!(target.get("thinking").is_none());
            assert_eq!(target["output_config"]["effort"], "low");
            assert_eq!(target["tool_choice"]["disable_parallel_tool_use"], true);
        } else {
            assert_eq!(target["reasoning_effort"], "low");
            assert_eq!(target["parallel_tool_calls"], false);
        }
        let ctx = converted.response_context.as_ref().unwrap();
        assert!(ctx.check_tool("new", "other", false, 0).is_err());
        assert!(ctx.check_tool("new", "lookup", true, 0).is_err());
        assert!(ctx.check_tool("new", "lookup", false, 1).is_err());
        assert!(ctx.check_answer(r#"{"code":"ok"}"#, "stop").is_err());
        let native = native_tool_output(kind);
        let out = convert_response(kind, &serde_json::to_vec(&native).unwrap(), Some(ctx)).unwrap();
        let reply: Value = serde_json::from_slice(&out.body).unwrap();
        if kind == AdapterKind::MessagesToChat {
            assert_eq!(reply["content"][0]["id"], "t1");
            source["messages"] = json!([{"role":"user","content":"Hi"},{"role":"assistant","content":reply["content"]},
                {"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}]);
        } else {
            assert_eq!(reply["output"][0]["call_id"], "t1");
            source["input"] = json!([{"role":"user","content":"Hi"},reply["output"][0],{"type":"function_call_output","call_id":"t1","output":"ok"}]);
        }
        source.as_object_mut().unwrap().remove("tool_choice");
        let replay = convert_request(kind, &serde_json::to_vec(&source).unwrap()).unwrap();
        let replay_target: Value = serde_json::from_slice(&replay.body).unwrap();
        assert_eq!(replay_target["messages"].as_array().unwrap().len(), 3);
        assert!(replay_target.get("thinking").is_none());
        let ctx = replay.response_context.as_ref().unwrap();
        assert!(convert_response(kind, &serde_json::to_vec(&native).unwrap(), Some(ctx)).is_err());
        ctx.check_tool("t2", "lookup", false, 0).unwrap();
        ctx.check_answer(r#"{"code":"ok"}"#, "stop").unwrap();
        assert!(ctx.check_answer(r#"{"wrong":"ok"}"#, "stop").is_err());
        let key = if kind == AdapterKind::MessagesToChat {
            "messages"
        } else {
            "input"
        };
        let items = source[key].as_array_mut().unwrap();
        items.pop();
        assert!(convert_request(kind, &serde_json::to_vec(&source).unwrap()).is_err());
    }
}

#[test]
fn effort_tool_turns_reject_private_blocks_and_inconsistent_history() {
    let kind = AdapterKind::ResponsesToMessages;
    let mut request = mixed_tools(kind);
    let mut native = native_tool_output(kind);
    let ctx = convert_request(kind, &serde_json::to_vec(&request).unwrap())
        .unwrap()
        .response_context
        .unwrap();
    native["content"].as_array_mut().unwrap().insert(
        0,
        json!({"type":"thinking","thinking":"","signature":"private"}),
    );
    assert!(convert_response(kind, &serde_json::to_vec(&native).unwrap(), Some(&ctx)).is_err());
    request["tool_choice"] = json!("none");
    let ctx = convert_request(kind, &serde_json::to_vec(&request).unwrap())
        .unwrap()
        .response_context
        .unwrap();
    assert!(
        convert_response(
            kind,
            &serde_json::to_vec(&native_tool_output(kind)).unwrap(),
            Some(&ctx)
        )
        .is_err()
    );
    let mut messages = mixed_tools(AdapterKind::MessagesToChat);
    let call = json!({"role":"assistant","content":[{"type":"tool_use","id":"a","name":"lookup","input":{}}]});
    let result =
        json!({"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"ok"}]});
    for invalid in [
        json!([result]),
        json!([call,{"role":"user","content":"skip"},result]),
        json!([call, result, call, result]),
        json!([call, result, result]),
    ] {
        messages["messages"] = invalid;
        assert!(
            convert_request(
                AdapterKind::MessagesToChat,
                &serde_json::to_vec(&messages).unwrap()
            )
            .is_err()
        );
    }
}

#[test]
fn messages_parallel_constraint_is_checked_without_reasoning() {
    let mut source = mixed_tools(AdapterKind::MessagesToChat);
    let fields = source.as_object_mut().unwrap();
    fields.remove("output_config");
    fields.remove("thinking");
    source["tool_choice"] = json!({"type":"auto","disable_parallel_tool_use":true});
    let converted = convert_request(
        AdapterKind::MessagesToChat,
        &serde_json::to_vec(&source).unwrap(),
    )
    .unwrap();
    let ctx = converted.response_context.unwrap();
    assert!(ctx.check_tool("new", "other", false, 0).is_err());
    assert!(ctx.check_tool("new", "lookup", false, 1).is_err());
    ctx.check_tool("new", "lookup", false, 0).unwrap();
}

fn effort_tool_messages() -> Value {
    json!({"model":"public","messages":[{"role":"user","content":"Look this up"}],
        "system":"Be brief","thinking":{"type":"adaptive"},"output_config":{"effort":"low"},
        "max_tokens":512,"tools":[{"name":"lookup","input_schema":{"type":"object","properties":{}}}],
        "tool_choice":{"type":"tool","name":"lookup","disable_parallel_tool_use":true}})
}

#[test]
fn messages_with_effort_and_functions_prefer_responses_without_widening_other_routes() {
    let mut body = effort_tool_messages();
    for stream in [false, true] {
        body["stream"] = json!(stream);
        let request = encode(&body).unwrap();
        let profile = preflight_with_stream("/v1/messages", &request, true);
        assert_eq!(
            profile.candidates(),
            &[
                "anthropic_messages",
                "openai_responses",
                "openai_chat_completions"
            ]
        );
        let kind = profile.adapter_for("openai_responses").unwrap();
        assert_eq!(kind, AdapterKind::MessagesToResponses);
        assert_eq!(kind.upstream_path(), "/v1/responses");
        let converted = convert_request(kind, &request).unwrap();
        let target: Value = serde_json::from_slice(&converted.body).unwrap();
        assert_eq!(
            target,
            json!({
                "model":"public","stream":stream,"store":false,"max_output_tokens":512,
                "input":[{"role":"system","content":"Be brief"},{"role":"user","content":"Look this up"}],
                "tools":[{"name":"lookup","type":"function","parameters":{"type":"object","properties":{}},"strict":false}],
                "tool_choice":{"type":"function","name":"lookup"},"parallel_tool_calls":false,
                "reasoning":{"effort":"low"}
            })
        );
        assert!(profile.input_bound(request.len()) >= converted.body.len() as i64);
    }
    for remove in [["tools", "tool_choice"], ["thinking", "output_config"]] {
        let mut other = body.clone();
        for key in remove {
            other.as_object_mut().unwrap().remove(key);
        }
        assert_eq!(
            preflight_with_stream("/v1/messages", &encode(&other).unwrap(), true).candidates(),
            &["anthropic_messages", "openai_chat_completions"]
        );
    }
    body["thinking"] = json!({"type":"enabled","budget_tokens":2048});
    assert_eq!(
        preflight_with_stream("/v1/messages", &encode(&body).unwrap(), true).candidates(),
        &["anthropic_messages"]
    );
}

fn tool_response() -> Value {
    json!({"object":"response","id":"resp_a","model":"upstream","status":"completed",
        "output":[{"type":"reasoning","id":"rs","summary":[]},
          {"type":"function_call","id":"fc_item","status":"completed","call_id":"call_1","name":"lookup","arguments":"{}"}],
        "usage":{"input_tokens":12,"output_tokens":7,"total_tokens":19,
            "input_tokens_details":{"cached_tokens":4,"cache_write_tokens":2},
            "output_tokens_details":{"reasoning_tokens":3}}})
}

#[test]
fn messages_responses_roundtrip_uses_call_id_and_preserves_schema_and_native_usage() {
    let kind = AdapterKind::MessagesToResponses;
    let mut body = effort_tool_messages();
    let schema = json!({"type":"object","properties":{"v":{"type":"string"}},"required":["v"],"additionalProperties":false});
    body["output_config"]["format"] = json!({"type":"json_schema","schema":schema});
    let context = convert_request(kind, &encode(&body).unwrap())
        .unwrap()
        .response_context;
    let mut response = tool_response();
    response["output"][0]["encrypted_content"] = json!("opaque-test-only");
    let raw = encode(&response).unwrap();
    let tool = convert_response(kind, &raw, context.as_ref()).unwrap();
    assert!(
        !std::str::from_utf8(&tool.body)
            .unwrap()
            .contains("opaque-test-only")
    );
    assert_eq!(
        tool.native_usage,
        parse_native_usage(kind, &raw).unwrap().usage
    );
    let result: Value = serde_json::from_slice(&tool.body).unwrap();
    assert_eq!(
        result["content"],
        json!([{"type":"tool_use","id":"call_1","name":"lookup","input":{}}])
    );
    assert_eq!(result["usage"]["input_tokens"], 6);
    assert_eq!(result["usage"]["output_tokens"], 7);
    assert_eq!(result["stop_reason"], "tool_use");
    body["messages"]
        .as_array_mut()
        .unwrap()
        .push(json!({"role":"assistant","content":result["content"]}));
    body["messages"].as_array_mut().unwrap().push(json!({"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":"ok"}]}));
    body.as_object_mut().unwrap().remove("tool_choice");
    let next = convert_request(kind, &encode(&body).unwrap()).unwrap();
    let target: Value = serde_json::from_slice(&next.body).unwrap();
    assert_eq!(
        target["input"][2],
        json!({"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{}"})
    );
    assert_eq!(
        target["input"][3],
        json!({"type":"function_call_output","call_id":"call_1","output":"ok"})
    );
    assert_eq!(target["text"]["format"]["schema"], schema);
    assert_eq!(target["text"]["format"]["strict"], true);
    assert!(convert_response(kind, &raw, next.response_context.as_ref()).is_err());
    response["output"] = json!([{"type":"message","role":"assistant","phase":"final_answer","status":"completed",
        "content":[{"type":"output_text","annotations":[],"logprobs":[],"text":"{\"v\":\"ok\"}"}]}]);
    let converted = convert_response(
        kind,
        &encode(&response).unwrap(),
        next.response_context.as_ref(),
    )
    .unwrap();
    let message: Value = serde_json::from_slice(&converted.body).unwrap();
    assert_eq!(message["stop_reason"], "end_turn");
    assert_eq!(message["content"][0]["text"], r#"{"v":"ok"}"#);
    response["output"][0]["content"][0]["text"] = json!("{}");
    assert!(
        convert_response(
            kind,
            &encode(&response).unwrap(),
            next.response_context.as_ref()
        )
        .unwrap_err()
        .schema_mismatch
    );
}

#[test]
fn messages_responses_reject_private_output_bad_tool_and_mixed_usage() {
    let kind = AdapterKind::MessagesToResponses;
    let context = convert_request(kind, &encode(&effort_tool_messages()).unwrap())
        .unwrap()
        .response_context;
    for (pointer, invalid) in [
        (
            "/output/0/summary",
            json!([{"type":"summary_text","text":"hidden"}]),
        ),
        ("/output/1/name", json!("other")),
        ("/output/1/arguments", json!("[]")),
        (
            "/output/1/arguments",
            json!(r#"{"code":"one","code":"two"}"#),
        ),
        ("/output/1/status", json!("incomplete")),
        ("/status", json!("failed")),
        ("/usage/total_tokens", json!(18)),
        ("/usage/input_tokens_details/cached_tokens", json!(11)),
        ("/usage/output_tokens_details/reasoning_tokens", json!(8)),
    ] {
        let mut response = tool_response();
        *response.pointer_mut(pointer).unwrap() = invalid;
        let raw = encode(&response).unwrap();
        assert!(
            convert_response(kind, &raw, context.as_ref()).is_err(),
            "{pointer}"
        );
        assert_eq!(
            parse_native_usage(kind, &raw).is_none(),
            pointer.starts_with("/usage")
        );
    }
    let mut response = tool_response();
    let duplicate = response.to_string().replace(
        r#""input_tokens":12"#,
        r#""input_tokens":9,"input_tokens":12"#,
    );
    assert!(parse_native_usage(kind, duplicate.as_bytes()).is_none());
    assert!(convert_response(kind, duplicate.as_bytes(), context.as_ref()).is_err());
    response["usage"]["prompt_tokens"] = json!(12);
    assert!(parse_native_usage(kind, &encode(&response).unwrap()).is_none());
}
