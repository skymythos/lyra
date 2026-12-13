//! Bounded request candidates for the `text-v1` contract.

use super::{AdapterKind, convert_request};
use serde_json::{Value, json};

pub(super) const MAX_PREFLIGHT_BYTES: usize = 1 << 20;
pub(super) const MAX_UPSTREAM_MODEL_BYTES: usize = 1024;

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
enum Classification {
    NativeOnly,
    PortableTextTools,
    SizeLimit,
}

pub(in crate::gateway) struct RequestProfile {
    classification: Classification,
    candidates: Vec<&'static str>,
    max_body_bytes: usize,
}

impl RequestProfile {
    pub(in crate::gateway) fn classification(&self) -> &'static str {
        match self.classification {
            Classification::NativeOnly => "native_only",
            Classification::PortableTextTools => "portable_text_tools",
            Classification::SizeLimit => "size_limit",
        }
    }

    pub(in crate::gateway) fn candidate_count(&self) -> usize {
        self.candidates.len()
    }

    pub(in crate::gateway) fn candidates(&self) -> &[&'static str] {
        &self.candidates
    }

    pub(in crate::gateway) fn restrict_to_native(&mut self) {
        self.candidates.truncate(1);
        self.classification = Classification::NativeOnly;
    }

    pub(in crate::gateway) fn conversion_contract(&self) -> &'static str {
        if self.candidates.len() > 1 {
            "text-v1"
        } else {
            ""
        }
    }

    pub(in crate::gateway) fn input_bound(&self, original_bytes: usize) -> i64 {
        let bytes = if self.conversion_contract().is_empty() {
            original_bytes
        } else {
            // The probe already includes the largest output-limit encoding.
            // A validated upstream model can add at most six JSON bytes per
            // source byte; every selected encoded request is checked again.
            original_bytes.max(self.max_body_bytes) + 6 * MAX_UPSTREAM_MODEL_BYTES
        };
        i64::try_from(bytes).unwrap_or(i64::MAX)
    }

    pub(in crate::gateway) fn adapter_for(&self, upstream: &str) -> Option<AdapterKind> {
        if !self.candidates.contains(&upstream) {
            return None;
        }
        match (self.candidates.first().copied(), upstream) {
            (Some("openai_responses"), "anthropic_messages") => {
                Some(AdapterKind::ResponsesToMessages)
            }
            (Some("openai_responses"), "openai_chat_completions") => {
                Some(AdapterKind::ResponsesToChat)
            }
            (Some("anthropic_messages"), "openai_chat_completions") => {
                Some(AdapterKind::MessagesToChat)
            }
            (Some("anthropic_messages"), "openai_responses") => {
                Some(AdapterKind::MessagesToResponses)
            }
            _ => None,
        }
    }
}

/// Discover request-side candidates without mutating or rejecting the native body.
/// A candidate means only that the bounded request conversion succeeds; response
/// conversion, settlement, and provider capability checks remain separate gates.
#[cfg(test)]
pub(in crate::gateway) fn preflight(path: &str, raw: &[u8]) -> RequestProfile {
    preflight_with_stream(path, raw, false)
}

/// Stream candidates require an explicit opt-in and the same contract checks.
pub(in crate::gateway) fn preflight_with_stream(
    path: &str,
    raw: &[u8],
    stream_conversion_enabled: bool,
) -> RequestProfile {
    let native = crate::gateway::request_protocol(path);
    let mut profile = RequestProfile {
        classification: Classification::NativeOnly,
        candidates: if native.is_empty() {
            vec![]
        } else {
            vec![native]
        },
        max_body_bytes: raw.len(),
    };
    let adapters: &[AdapterKind] = match native {
        "openai_responses" => &[
            AdapterKind::ResponsesToMessages,
            AdapterKind::ResponsesToChat,
        ],
        "anthropic_messages" => &[
            AdapterKind::MessagesToResponses,
            AdapterKind::MessagesToChat,
        ],
        _ => return profile,
    };
    if raw.len() > MAX_PREFLIGHT_BYTES {
        profile.classification = Classification::SizeLimit;
        return profile;
    }
    let Ok(mut probe) = serde_json::from_slice::<Value>(raw) else {
        return profile;
    };
    match probe.get("stream") {
        None | Some(Value::Bool(false)) => (),
        Some(Value::Bool(true)) if stream_conversion_enabled => (),
        _ => return profile,
    }
    let Some(object) = probe.as_object_mut() else {
        return profile;
    };
    let limit = if native == "openai_responses" {
        "max_output_tokens"
    } else {
        "max_tokens"
    };
    if object
        .get(limit)
        .is_some_and(|value| value.as_i64().is_none_or(|limit| limit <= 0))
    {
        return profile;
    }
    object.entry(limit).or_insert_with(|| json!(i64::MAX));
    let effort_tools = object
        .get("tools")
        .and_then(Value::as_array)
        .is_some_and(|tools| !tools.is_empty())
        && object
            .get("output_config")
            .is_some_and(|c| c.get("effort").is_some());
    let Ok(probe) = serde_json::to_vec(&probe) else {
        return profile;
    };
    profile.max_body_bytes = profile.max_body_bytes.max(probe.len());
    for &kind in adapters {
        if kind == AdapterKind::MessagesToResponses && !effort_tools {
            continue;
        }
        if let Ok(converted) = convert_request(kind, &probe)
            && converted.body.len() <= MAX_PREFLIGHT_BYTES
        {
            profile.candidates.push(kind.upstream_protocol());
            profile.max_body_bytes = profile.max_body_bytes.max(converted.body.len());
            profile.classification = Classification::PortableTextTools;
        }
    }
    profile
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::{Value, json};

    fn responses(source: Value) -> RequestProfile {
        preflight("/v1/responses", &serde_json::to_vec(&source).unwrap())
    }

    #[test]
    fn portable_candidates_keep_native_first_and_do_not_modify_input() {
        let source = br#"{"model":"m","input":"hello","max_output_tokens":16}"#;
        let original = source.to_vec();
        let profile = preflight("/v1/responses", source);
        assert_eq!(profile.classification(), "portable_text_tools");
        assert_eq!(profile.candidate_count(), 3);
        assert_eq!(
            profile.candidates,
            [
                "openai_responses",
                "anthropic_messages",
                "openai_chat_completions"
            ]
        );
        assert_eq!(source.as_slice(), original);
        let without_limit = responses(json!({"model":"m","input":"hello"}));
        assert_eq!(
            without_limit.candidates,
            [
                "openai_responses",
                "anthropic_messages",
                "openai_chat_completions"
            ]
        );
        let messages = preflight(
            "/v1/messages",
            br#"{"model":"m","messages":[{"role":"user","content":"hello"}],"max_tokens":16}"#,
        );
        assert_eq!(
            messages.candidates,
            ["anthropic_messages", "openai_chat_completions"]
        );
    }

    #[test]
    fn unsupported_semantics_never_remove_the_native_candidate() {
        for extra in [
            json!({"previous_response_id":"resp_1"}),
            json!({"store":true}),
            json!({"tools":[{"type":"web_search"}]}),
            json!({"input":[{"role":"user","content":[{"type":"input_image","image_url":"https://example.com/a.png"}]}]}),
            json!({"reasoning":{"effort":"high","summary":"auto"}}),
            json!({"future_field":true}),
            json!({"stream":true}),
            json!({"max_output_tokens":u64::MAX}),
        ] {
            let mut input = json!({"model":"m","input":"hello","max_output_tokens":16});
            input
                .as_object_mut()
                .unwrap()
                .extend(extra.as_object().unwrap().clone());
            let profile = responses(input);
            assert_eq!(profile.classification(), "native_only");
            assert_eq!(profile.candidates, ["openai_responses"]);
        }
        let malformed = preflight("/v1/responses", b"{");
        assert_eq!(malformed.candidates, ["openai_responses"]);
        assert_eq!(malformed.classification(), "native_only");
    }

    #[test]
    fn bounded_preflight_skips_large_bodies_and_native_dialects() {
        let large = vec![b' '; MAX_PREFLIGHT_BYTES + 1];
        let skipped = preflight("/v1/responses", &large);
        assert_eq!(skipped.classification(), "size_limit");
        assert_eq!(skipped.candidates, ["openai_responses"]);
        for (path, native) in [
            ("/v1/chat/completions", "openai_chat_completions"),
            ("/v1/embeddings", "openai_embeddings"),
            (
                "/v1beta/models/m:generateContent",
                "gemini_generate_content",
            ),
        ] {
            let profile = preflight(path, &large);
            assert_eq!(profile.classification(), "native_only");
            assert_eq!(profile.candidates, [native]);
        }
    }

    #[test]
    fn stream_candidates_are_opt_in_and_restricted_to_three_text_edges() {
        let responses = serde_json::to_vec(&json!({
            "model":"m", "input":"hello", "stream":true, "max_output_tokens":16
        }))
        .unwrap();
        let disabled = preflight_with_stream("/v1/responses", &responses, false);
        assert_eq!(disabled.candidates(), &["openai_responses"]);
        let enabled = preflight_with_stream("/v1/responses", &responses, true);
        assert_eq!(enabled.conversion_contract(), "text-v1");
        assert_eq!(
            enabled.candidates(),
            &[
                "openai_responses",
                "anthropic_messages",
                "openai_chat_completions"
            ]
        );
        assert_eq!(
            enabled.adapter_for("anthropic_messages"),
            Some(AdapterKind::ResponsesToMessages)
        );
        assert_eq!(
            enabled.adapter_for("openai_chat_completions"),
            Some(AdapterKind::ResponsesToChat)
        );

        let messages = serde_json::to_vec(&json!({
            "model":"m", "messages":[{"role":"user","content":"hello"}],
            "stream":true, "max_tokens":16
        }))
        .unwrap();
        let enabled = preflight_with_stream("/v1/messages", &messages, true);
        assert_eq!(
            enabled.candidates(),
            &["anthropic_messages", "openai_chat_completions"]
        );
        assert_eq!(
            enabled.adapter_for("openai_chat_completions"),
            Some(AdapterKind::MessagesToChat)
        );
        assert_eq!(enabled.adapter_for("openai_responses"), None);

        let chat = preflight_with_stream("/v1/chat/completions", &responses, true);
        assert_eq!(chat.candidates(), &["openai_chat_completions"]);
    }

    #[test]
    fn stream_preflight_fails_closed_for_unrepresentable_or_large_requests() {
        for source in [
            json!({"model":"m","input":"hello","stream":true,"previous_response_id":"resp_1"}),
            json!({"model":"m","input":"hello","stream":true,"tools":[{"type":"web_search"}]}),
            json!({"model":"m","input":"hello","stream":"true"}),
        ] {
            let raw = serde_json::to_vec(&source).unwrap();
            assert_eq!(
                preflight_with_stream("/v1/responses", &raw, true).candidates(),
                &["openai_responses"]
            );
        }
        let large = vec![b' '; MAX_PREFLIGHT_BYTES + 1];
        let profile = preflight_with_stream("/v1/responses", &large, true);
        assert_eq!(profile.classification(), "size_limit");
        assert_eq!(profile.candidates(), &["openai_responses"]);
    }
}
