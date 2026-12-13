use crate::engine::EngineError;
use serde_json::Value;

pub(super) const TOOL_OUTPUT: &str = "answer_tool_output_unsupported";
// Source: Go answerTextGuard buffers at most 64 code delimiters whose opening/closing status is undetermined.
const MAX_MARKER_WIDTH: usize = 64;
const TOOL_MARKERS: [&str; 8] = [
    "<tool_call",
    "</tool_call",
    "<tool_response",
    "</tool_response",
    "<tool_result",
    "</tool_result",
    "<function_calls",
    "</function_calls",
];

#[derive(Default)]
pub(super) struct TextGuard {
    pending: String,
    code: Option<(char, usize)>,
    admitted_on_error: String,
}
impl TextGuard {
    pub(super) fn take_admitted(&mut self) -> String {
        std::mem::take(&mut self.admitted_on_error)
    }
    pub(super) fn push(&mut self, text: &str, final_chunk: bool) -> Result<String, EngineError> {
        self.pending.push_str(text);
        let mut output = String::new();
        while let Some(c) = self.pending.chars().next() {
            if matches!(c, '`' | '~') {
                let width = self.pending.chars().take_while(|v| *v == c).count();
                if width == self.pending.len() && !final_chunk && width < MAX_MARKER_WIDTH {
                    break;
                }
                match self.code {
                    None if c == '`' || width >= 3 => self.code = Some((c, width)),
                    Some(marker) if marker == (c, width) => self.code = None,
                    _ => {}
                }
                output.push_str(&self.pending[..width]);
                self.pending.drain(..width);
                continue;
            }
            if self.code.is_none() && c == '<' {
                let lower: String = self
                    .pending
                    .chars()
                    .take(32)
                    .collect::<String>()
                    .to_lowercase();
                if TOOL_MARKERS.iter().any(|marker| {
                    lower.starts_with(marker)
                        && lower.as_bytes().get(marker.len()).is_some_and(|v| {
                            matches!(v, b'>' | b' ' | b'\t' | b'\r' | b'\n' | b'/')
                        })
                }) {
                    self.admitted_on_error = output;
                    return Err(error(TOOL_OUTPUT));
                }
                if !final_chunk && TOOL_MARKERS.iter().any(|marker| marker.starts_with(&lower)) {
                    break;
                }
            }
            output.push(c);
            self.pending.drain(..c.len_utf8());
        }
        Ok(output)
    }
}

pub(super) fn error(text: impl Into<String>) -> EngineError {
    EngineError::Invocation(text.into())
}
pub(super) fn string(value: &Value) -> &str {
    value.as_str().unwrap_or_default()
}
pub(super) fn list(value: &Value) -> &[Value] {
    value.as_array().map(Vec::as_slice).unwrap_or_default()
}
pub(super) fn text(value: &Value) -> String {
    if let Some(value) = value.as_str() {
        return value.into();
    }
    list(value)
        .iter()
        .filter(|item| {
            matches!(
                string(&item["type"]),
                "text" | "output_text" | "summary_text" | "reasoning_text"
            )
        })
        .map(|item| string(&item["text"]))
        .collect()
}
fn first_string<'a>(value: &'a Value, keys: &[&str]) -> &'a str {
    keys.iter()
        .map(|key| string(&value[*key]))
        .find(|text| !text.is_empty())
        .unwrap_or_default()
}
pub(super) fn snapshot(raw: &Value, protocol: &str) -> (String, String) {
    match protocol {
        "" | "openai_chat_completions" => {
            let message = &raw["choices"][0]["message"];
            (
                text(&message["content"]),
                first_string(message, &["reasoning_content", "reasoning", "thinking"]).into(),
            )
        }
        "openai_responses" => {
            let content = list(&raw["output"])
                .iter()
                .filter(|item| item["type"] == "message")
                .map(|item| text(&item["content"]))
                .collect();
            let reasoning = list(&raw["output"])
                .iter()
                .filter(|item| item["type"] == "reasoning")
                .map(|item| text(&item["summary"]))
                .collect();
            (content, reasoning)
        }
        "anthropic_messages" => {
            let content = list(&raw["content"])
                .iter()
                .filter(|item| item["type"] == "text")
                .map(|item| string(&item["text"]))
                .collect();
            let reasoning = list(&raw["content"])
                .iter()
                .filter(|item| item["type"] == "thinking")
                .map(|item| string(&item["thinking"]))
                .collect();
            (content, reasoning)
        }
        _ => (String::new(), String::new()),
    }
}
fn tool_item(value: &Value) -> bool {
    matches!(
        string(&value["type"]),
        "tool_use"
            | "server_tool_use"
            | "function_call"
            | "custom_tool_call"
            | "web_search_call"
            | "computer_call"
            | "code_interpreter_call"
    )
}
pub(super) fn tool_output(raw: &Value, protocol: &str) -> bool {
    match protocol {
        "openai_chat_completions" => {
            let choice = &raw["choices"][0];
            ["message", "delta"].iter().any(|field| {
                !list(&choice[*field]["tool_calls"]).is_empty()
                    || !choice[*field]["function_call"].is_null()
            }) || matches!(
                string(&choice["finish_reason"]),
                "tool_calls" | "function_call"
            )
        }
        "openai_responses" => {
            let response = if raw["response"].is_null() {
                raw
            } else {
                &raw["response"]
            };
            let event = string(&raw["type"]);
            event.starts_with("response.function_call")
                || event.starts_with("response.custom_tool_call_input.")
                || tool_item(&raw["item"])
                || list(&response["output"]).iter().any(tool_item)
        }
        "anthropic_messages" => {
            tool_item(&raw["content_block"]) || list(&raw["content"]).iter().any(tool_item)
        }
        _ => false,
    }
}
pub(super) fn delta(
    raw: &Value,
    protocol: &str,
    allow_snapshot: bool,
) -> Result<(String, String, bool), EngineError> {
    match protocol {
        "openai_chat_completions" => {
            let delta = &raw["choices"][0]["delta"];
            Ok((
                text(&delta["content"]),
                first_string(delta, &["reasoning_content", "reasoning", "thinking"]).into(),
                false,
            ))
        }
        "openai_responses" => match string(&raw["type"]) {
            "response.output_text.delta" => {
                Ok((string(&raw["delta"]).into(), String::new(), false))
            }
            "response.reasoning_summary_text.delta" | "response.reasoning_text.delta" => {
                Ok((String::new(), string(&raw["delta"]).into(), false))
            }
            "response.completed" | "response.incomplete" => {
                let (c, r) = if allow_snapshot || raw["type"] == "response.incomplete" {
                    snapshot(&raw["response"], protocol)
                } else {
                    (String::new(), String::new())
                };
                Ok((c, r, true))
            }
            "response.failed" => Err(error("provider response failed")),
            _ => Ok((String::new(), String::new(), false)),
        },
        "anthropic_messages" => {
            let (field, content_key, reasoning_key) = if raw["type"] == "content_block_start" {
                ("content_block", "text", "thinking")
            } else {
                ("delta", "text_delta", "thinking_delta")
            };
            let value = &raw[field];
            Ok((
                if value["type"] == content_key {
                    string(&value["text"]).into()
                } else {
                    String::new()
                },
                if value["type"] == reasoning_key {
                    string(&value["thinking"]).into()
                } else {
                    String::new()
                },
                raw["type"] == "message_stop",
            ))
        }
        _ => Err(error("unsupported provider stream protocol")),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn responses_detects_custom_tool_items_and_input_events() {
        for response in [
            serde_json::json!({"output":[{"type":"custom_tool_call","call_id":"call_native"}]}),
            serde_json::json!({"type":"response.custom_tool_call_input.delta","delta":"argument"}),
        ] {
            assert!(tool_output(&response, "openai_responses"));
        }
    }

    #[test]
    fn guard_rejects_split_markup_but_preserves_code() {
        let mut guard = TextGuard::default();
        assert_eq!(guard.push("hello <tool_", false).unwrap(), "hello ");
        assert!(guard.push("call>", false).is_err());
        let mut guard = TextGuard::default();
        assert_eq!(guard.push("`<tool_call>`", true).unwrap(), "`<tool_call>`");
    }
}
