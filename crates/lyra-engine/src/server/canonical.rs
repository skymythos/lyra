//! Legacy non-routing catalogs retain Go encoding/json byte-level canonical validation.
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::collections::BTreeMap;
#[derive(Default, Deserialize, Serialize)]
#[serde(default)]
struct Definition {
    version: i64,
    source: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    mode: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    snapshot_hash: String,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    authorized_models: Vec<String>,
    candidate_models: Option<Vec<String>>,
    synthesizer_model: String,
    #[serde(skip_serializing_if = "is_zero")]
    max_attempts: i64,
    #[serde(skip_serializing_if = "is_zero")]
    execution_timeout_ms: i64,
    #[serde(skip_serializing_if = "BTreeMap::is_empty")]
    protocol_compositions: BTreeMap<String, Value>,
    #[serde(skip_serializing_if = "Option::is_none")]
    auto: Option<Value>,
}
fn is_zero(value: &i64) -> bool {
    *value == 0
}
fn go_escape(value: String) -> String {
    value
        .replace('&', "\\u0026")
        .replace('<', "\\u003c")
        .replace('>', "\\u003e")
        .replace('\u{2028}', "\\u2028")
        .replace('\u{2029}', "\\u2029")
}
pub(super) fn valid(raw: &Value) -> bool {
    let raw = match raw {
        Value::String(v) => v.clone(),
        v => v.to_string(),
    };
    let Ok(definitions) = serde_json::from_str::<BTreeMap<String, Definition>>(&raw) else {
        return false;
    };
    let routing = definitions.values().any(|v| {
        !v.protocol_compositions.is_empty()
            || v.auto.as_ref().is_some_and(|v| v["schema_version"] == 5)
    });
    if routing {
        return true;
    }
    serde_json::to_string(&definitions).is_ok_and(|value| go_escape(value) == raw)
}
#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn go_struct_field_order_is_part_of_legacy_directory_contract() {
        let canonical = r#"{"lyra/x":{"version":1,"source":"custom","candidate_models":["a"],"synthesizer_model":"b"}}"#;
        assert!(valid(&Value::String(canonical.into())));
        assert!(!valid(&Value::String(canonical.replace(
            "\"version\":1,\"source\":\"custom\"",
            "\"source\":\"custom\",\"version\":1"
        ))));
    }
}
