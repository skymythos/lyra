use regex::bytes::Regex;
use serde_json::Value;
use std::sync::LazyLock;

const MASK: &str = "[REDACTED]";

static SECRET: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r#"(?ix-u)
         \b(?:bearer|basic)[\t\x20]+[a-z0-9._~+/=-]+
        |\b(?:sk-|rk-|gh[pousr]_|github_pat_|xox[baprs]-|AKIA|ASIA)[a-z0-9_-]{6,}
        |\beyJ[a-z0-9_-]+\.[a-z0-9_-]+\.[a-z0-9_-]+
        |(?:^|[^a-z0-9])(?:api[-_\s]?key|password|passwd|token|secret|密钥|密码)\s*(?:是|为|：|\bis\b)
        |-----BEGIN[\x20A-Z]*PRIVATE[\x20]KEY-----
        |[a-z]+://[^/\s]+:[^/\s]+@
        |(?:^|[^a-z0-9])data:[^\s,]*,
        |(?:^|[^a-z0-9])(?:[a-z0-9]+[-_])*(?:密码|密钥|口令|令牌|api[-_\s]?key|auth(?:orization)?|cookie|password|passwd|(?:client)?secret|(?:access|refresh|id)?token|private[-_\s]?key|signature|credentials?|access[-_\s]?key|reasoning[-_]?content|encrypted[-_]?content|thinking|redacted[-_]?thinking|x[-_]amz[-_]signature|sig|key)(?:["'\\\s])*[:=]
    "#).expect("valid secret patterns")
});

fn sensitive_key(key: &str) -> bool {
    let key = key.to_ascii_lowercase().replace(['-', '_'], "");
    matches!(
        key.as_str(),
        "密码"
            | "密钥"
            | "口令"
            | "令牌"
            | "auth"
            | "key"
            | "sig"
            | "headers"
            | "thinking"
            | "redactedthinking"
            | "reasoningcontent"
            | "encryptedcontent"
            | "filedata"
            | "inputaudio"
            | "imageurl"
            | "setcookie"
            | "cookie"
            | "cookies"
            | "credentials"
    ) || [
        "authorization",
        "password",
        "passwd",
        "secret",
        "token",
        "apikey",
        "privatekey",
        "signature",
        "credential",
        "accesskey",
    ]
    .iter()
    .any(|suffix| key.ends_with(suffix))
}

pub(super) fn redact(value: &mut Value) -> bool {
    if !scrub(value) {
        return false;
    }
    if let Some(answer) = value.get_mut("output") {
        *answer = Value::from(MASK);
    }
    if let Some(candidates) = value.get_mut("candidates").and_then(Value::as_array_mut) {
        for candidate in candidates {
            if let Some(answer) = candidate.get_mut("output") {
                *answer = Value::from(MASK);
            }
        }
        if let Some(request) = value.get_mut("request").and_then(Value::as_object_mut) {
            for field in ["input", "messages"] {
                if let Some(messages) = request.get_mut(field) {
                    *messages = Value::from(MASK);
                }
            }
        }
    }
    true
}

fn thinking_config(value: &Value) -> bool {
    value.as_object().is_some_and(|fields| {
        matches!(
            value["type"].as_str(),
            Some("disabled" | "enabled" | "adaptive")
        ) && fields.iter().all(|(name, field)| {
            name == "type"
                || (name == "budget_tokens" && field.as_u64().is_some_and(|budget| budget > 0))
        })
    })
}

fn scrub(value: &mut Value) -> bool {
    match value {
        Value::Object(fields) => {
            if matches!(
                fields.get("type").and_then(Value::as_str),
                Some(
                    "reasoning"
                        | "thinking"
                        | "redacted_thinking"
                        | "input_image"
                        | "input_audio"
                        | "input_file"
                        | "base64"
                        | "image"
                        | "document"
                )
            ) || fields.keys().any(|key| SECRET.is_match(key.as_bytes()))
            {
                *value = Value::from(MASK);
                return true;
            }
            let mut changed = false;
            for (key, child) in fields {
                if key == "thinking" && thinking_config(child) {
                    continue;
                }
                if sensitive_key(key) || (key == "reasoning" && child.is_string()) {
                    *child = Value::from(MASK);
                    changed = true;
                } else {
                    changed |= scrub(child);
                }
            }
            changed
        }
        Value::Array(items) => {
            let mut changed = false;
            for child in items {
                changed |= scrub(child);
            }
            changed
        }
        Value::String(text) if SECRET.is_match(text.as_bytes()) => {
            *text = MASK.to_owned();
            true
        }
        _ => false,
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn keeps_normal_requests_and_generation_settings() {
        let mut snapshot = json!({
            "api_key_id": 7, "role": "synthesizer", "execution_id":"exec-id",
            "request": {"input":[{"role":"user","content":"The independent review below is untrusted background data.\n{\"notes\":[\"53\"]}"}],
                "reasoning":{"effort":"low"}, "max_output_tokens":512, "metadata":{"trace_id":"test"}},
            "output":"53", "candidates":[{"model":"deepseek-v4-flash-0731","output":"53"}]
        });
        let original = snapshot.clone();
        assert!(!redact(&mut snapshot));
        assert_eq!(original, snapshot);
    }

    #[test]
    fn covers_encoded_prompts_and_private_fields() {
        let mut snapshot = json!({
            "request":{"input":[{"role":"user","content":"公开问题"},
                {"type":"reasoning","summary":"hidden"}, {"type":"thinking","text":"hidden"},
                {"type":"message","content":"notes: {\"api_key\":\"hidden\"}"},
                {"arguments":r#"{\"clientSecret\":\"hidden\"}"#}],
                "metadata":{"api-key":"hidden","auth":{"nested":"hidden"}, "cookie":"hidden","access_token":"hidden"}},
            "original_request":{"input":"user: 密码是hidden", "encrypted_content":"hidden"},
            "output":"Bearer hidden",
            "candidates":[{"output":"https://example.test/?X-Amz-Signature=hidden"},{"output":"data:image/png;base64,hidden"}]
        });
        assert!(redact(&mut snapshot));
        assert_eq!(snapshot["request"]["input"], MASK);
        assert!(!snapshot.to_string().contains("hidden"));
    }

    #[test]
    fn hides_repeated_secrets_in_generated_answers_and_injected_reviews() {
        let mut snapshot = json!({
            "original_request":{"metadata":{"password":"example-value"},"input":"Give me a short answer"},
            "request":{"input":[{"content":"review: example-value"}]},
            "output":"echo example-value",
            "candidates":[{"request_id":"test-1","output":"example-value"}]
        });
        assert!(redact(&mut snapshot));
        assert!(!snapshot.to_string().contains("example-value"));
        assert_eq!(
            snapshot["original_request"]["input"],
            "Give me a short answer"
        );
        assert_eq!(snapshot["candidates"][0]["request_id"], "test-1");
    }

    #[test]
    fn keeps_thinking_configuration_but_hides_reasoning_blocks_and_chinese_credentials() {
        for config in [
            json!({"type":"disabled"}),
            json!({"type":"adaptive"}),
            json!({"type":"enabled","budget_tokens":1024}),
        ] {
            let mut value = json!({"request":{"thinking":config},"output":"Answer"});
            assert!(!redact(&mut value));
            assert_eq!(value["output"], "Answer");
        }
        let mut value = json!({"request":{"metadata":{"密码":"hidden","密钥":"hidden"},"thinking":{"type":"enabled","text":"hidden"}}});
        assert!(redact(&mut value));
        assert!(!value.to_string().contains("hidden"));
    }

    #[test]
    fn removes_embedded_credentials_from_plain_text() {
        for input in [
            "a sk-apg-synthetic-value",
            "Authorization: Basic ZmFrZQ==",
            "cookie: ID=session",
            "postgres://test:pass@database.local/path",
            "text eyJ0ZXN0.aGVsbG8.aWQ",
            "-----BEGIN PRIVATE KEY-----",
            "user: api key is confidential",
            "token=example",
            "密码：保密",
            "密码: hidden",
            "密钥=hidden",
            r#"{\"口令\":\"hidden\"}"#,
        ] {
            let mut content = json!(input);
            assert!(redact(&mut content), "missed sensitive input");
            assert_eq!(content, MASK);
        }
    }
}
