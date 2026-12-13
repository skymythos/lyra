use super::{
    ConversionError, ResponseContext, checked_keys, checked_object, error, field, required_object,
    required_string,
};
use serde::Deserialize;
use serde::de::{DeserializeSeed, Deserializer, MapAccess, SeqAccess, Visitor};
use serde_json::{Map, Value, json};
use std::collections::HashSet;
use std::fmt;

type Fields = Map<String, Value>;

fn effort(value: &Value, path: &str) -> Result<(), ConversionError> {
    match value.as_str() {
        Some("low" | "medium" | "high") => Ok(()),
        _ => Err(error(path, "expected low, medium or high effort")),
    }
}

fn tool_turn(source: &Fields) -> bool {
    source.contains_key("tool_choice")
        || source
            .get("tools")
            .and_then(Value::as_array)
            .is_some_and(|v| !v.is_empty())
        || source
            .get("input")
            .and_then(Value::as_array)
            .is_some_and(|items| {
                items.iter().any(|item| {
                    matches!(
                        item["type"].as_str(),
                        Some("function_call" | "function_call_output")
                    )
                })
            })
}

pub(super) fn responses(
    source: &Fields,
    anthropic: bool,
    target: &mut Fields,
) -> Result<(), ConversionError> {
    let mut config = Fields::new();
    if let Some(reasoning) = source.get("reasoning") {
        let options = checked_object(reasoning, "$.reasoning", &["effort"])?;
        if let Some(level) = options.get("effort") {
            effort(level, "$.reasoning.effort")?;
            if anthropic {
                if !tool_turn(source) {
                    target.insert(
                        "thinking".into(),
                        json!({"type":"adaptive","display":"omitted"}),
                    );
                }
                config.insert("effort".into(), level.clone());
            } else {
                target.insert("reasoning_effort".into(), level.clone());
            }
        }
    }
    if let Some(text) = source.get("text") {
        checked_object(text, "$.text", &["format"])?;
        let format = field(text, "format", "$.text")?;
        let path = "$.text.format";
        if format["type"] == "text" {
            checked_object(format, path, &["type"])?;
        } else {
            checked_object(format, path, &["type", "name", "strict", "schema"])?;
            if format["strict"] != true {
                return Err(error(
                    "$.text.format.strict",
                    "only strict schemas are portable",
                ));
            }
            let name = required_string(field(format, "name", path)?, "$.text.format.name")?;
            if name.len() > 64
                || !name
                    .bytes()
                    .all(|c| c.is_ascii_alphanumeric() || matches!(c, b'-' | b'_'))
            {
                return Err(error("$.text.format.name", "invalid schema name"));
            }
            let schema = portable_schema(format, path)?;
            if anthropic {
                config.insert(
                    "format".into(),
                    json!({"type":"json_schema","schema":schema}),
                );
            } else {
                target.insert("response_format".into(), chat_format(name, schema));
            }
        }
    }
    if !config.is_empty() {
        target.insert("output_config".into(), Value::Object(config));
    }
    Ok(())
}

pub(super) fn messages(source: &Fields, target: &mut Fields) -> Result<(), ConversionError> {
    let config = source
        .get("output_config")
        .map(|v| checked_object(v, "$.output_config", &["effort", "format"]))
        .transpose()?;
    let level = config.and_then(|c| c.get("effort"));
    if config.is_some_and(Fields::is_empty) {
        return Err(error("$.output_config", "expected effort or format"));
    }
    match (source.get("thinking"), level) {
        (None, None) => (),
        (Some(thinking), Some(level)) => {
            checked_object(thinking, "$.thinking", &["type", "display"])?;
            if thinking["type"] != "adaptive"
                || thinking.get("display").is_some_and(|d| d != "omitted")
            {
                return Err(error(
                    "$.thinking",
                    "only adaptive thinking without a summary is portable",
                ));
            }
            effort(level, "$.output_config.effort")?;
            target.insert("reasoning_effort".into(), level.clone());
        }
        _ => {
            return Err(error(
                "$.thinking",
                "adaptive thinking and explicit effort must be paired",
            ));
        }
    }
    if let Some(format) = config.and_then(|c| c.get("format")) {
        let path = "$.output_config.format";
        checked_object(format, path, &["type", "schema"])?;
        let schema = portable_schema(format, path)?;
        target.insert(
            "response_format".into(),
            chat_format("structured_output", schema),
        );
    }
    Ok(())
}

fn chat_format(name: &str, schema: &Value) -> Value {
    json!({"type":"json_schema","json_schema":{"name":name,"strict":true,"schema":schema}})
}

fn portable_schema<'a>(format: &'a Value, path: &str) -> Result<&'a Value, ConversionError> {
    let schema = field(format, "schema", path)?;
    if format["type"] != "json_schema" || schema["type"] != "object" || !supported(schema, 0) {
        return Err(error(
            path,
            "expected a closed object schema with portable required fields",
        ));
    }
    Ok(schema)
}

fn supported(schema: &Value, depth: usize) -> bool {
    let Some(fields) = schema.as_object() else {
        return false;
    };
    if depth > 12 || fields.get("description").is_some_and(|v| !v.is_string()) {
        return false;
    }
    let only = |extra: &[&str]| {
        fields.keys().all(|key| {
            matches!(key.as_str(), "type" | "description") || extra.contains(&key.as_str())
        })
    };
    match schema["type"].as_str() {
        Some("object") => {
            let (Some(properties), Some(required)) = (
                schema["properties"].as_object(),
                schema["required"].as_array(),
            ) else {
                return false;
            };
            let mut names = HashSet::new();
            only(&["properties", "additionalProperties", "required"])
                && schema["additionalProperties"] == false
                && properties.len() == required.len()
                && required.iter().all(|v| {
                    v.as_str()
                        .is_some_and(|name| names.insert(name) && properties.contains_key(name))
                })
                && properties.values().all(|s| supported(s, depth + 1))
        }
        Some("array") => only(&["items"]) && supported(&schema["items"], depth + 1),
        Some("string" | "number" | "integer" | "boolean" | "null") => only(&[]),
        _ => false,
    }
}

struct SchemaSeed<'a>(&'a Value);

impl<'de> DeserializeSeed<'de> for SchemaSeed<'_> {
    type Value = ();

    fn deserialize<D: Deserializer<'de>>(self, deserializer: D) -> Result<(), D::Error> {
        if self.0["type"] == "number" {
            let raw = <&serde_json::value::RawValue>::deserialize(deserializer)?;
            let value = raw.get();
            if value.starts_with('-') || value.as_bytes().first().is_some_and(u8::is_ascii_digit) {
                return value
                    .parse::<serde_json::Number>()
                    .map(|_| ())
                    .map_err(serde::de::Error::custom);
            }
            return Err(serde::de::Error::custom("expected number"));
        }
        deserializer.deserialize_any(self)
    }
}

impl<'de> Visitor<'de> for SchemaSeed<'_> {
    type Value = ();

    fn expecting(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        formatter.write_str("a value matching the requested schema")
    }

    fn visit_map<A: MapAccess<'de>>(self, mut map: A) -> Result<(), A::Error> {
        if self.0["type"] != "object" {
            return Err(serde::de::Error::custom("expected a different type"));
        }
        let properties = self.0["properties"]
            .as_object()
            .ok_or_else(|| serde::de::Error::custom("invalid schema"))?;
        let mut seen = HashSet::new();
        while let Some(key) = map.next_key::<String>()? {
            let child = properties
                .get(&key)
                .ok_or_else(|| serde::de::Error::custom("unexpected property"))?;
            if !seen.insert(key) {
                return Err(serde::de::Error::custom("duplicate property"));
            }
            map.next_value_seed(SchemaSeed(child))?;
        }
        if seen.len() != properties.len() {
            return Err(serde::de::Error::custom("missing property"));
        }
        Ok(())
    }

    fn visit_seq<A: SeqAccess<'de>>(self, mut seq: A) -> Result<(), A::Error> {
        if self.0["type"] != "array" {
            return Err(serde::de::Error::custom("expected a different type"));
        }
        while seq
            .next_element_seed(SchemaSeed(&self.0["items"]))?
            .is_some()
        {}
        Ok(())
    }

    fn visit_str<E: serde::de::Error>(self, _: &str) -> Result<(), E> {
        if self.0["type"] == "string" {
            Ok(())
        } else {
            Err(E::custom("expected a different type"))
        }
    }
    fn visit_bool<E: serde::de::Error>(self, _: bool) -> Result<(), E> {
        if self.0["type"] == "boolean" {
            Ok(())
        } else {
            Err(E::custom("expected a different type"))
        }
    }
    fn visit_unit<E: serde::de::Error>(self) -> Result<(), E> {
        if self.0["type"] == "null" {
            Ok(())
        } else {
            Err(E::custom("expected a different type"))
        }
    }
    fn visit_i64<E: serde::de::Error>(self, _: i64) -> Result<(), E> {
        if matches!(self.0["type"].as_str(), Some("integer" | "number")) {
            Ok(())
        } else {
            Err(E::custom("expected a different type"))
        }
    }
    fn visit_u64<E: serde::de::Error>(self, _: u64) -> Result<(), E> {
        if matches!(self.0["type"].as_str(), Some("integer" | "number")) {
            Ok(())
        } else {
            Err(E::custom("expected a different type"))
        }
    }
    fn visit_f64<E: serde::de::Error>(self, _: f64) -> Result<(), E> {
        if self.0["type"] == "number" {
            Ok(())
        } else {
            Err(E::custom("expected a different type"))
        }
    }
}

fn matches_schema(schema: &Value, raw: &str) -> bool {
    let mut decoder = serde_json::Deserializer::from_str(raw);
    SchemaSeed(schema).deserialize(&mut decoder).is_ok() && decoder.end().is_ok()
}

#[derive(Clone, Debug)]
pub(super) struct ToolPolicy {
    prior_ids: HashSet<String>,
    names: HashSet<String>,
    parallel: bool,
    required: bool,
}

impl ToolPolicy {
    pub(super) fn from_target(target: &Value) -> Result<Option<Self>, ConversionError> {
        if target.get("output_config").is_none()
            && target.get("reasoning_effort").is_none()
            && target.get("response_format").is_none()
            && target.get("tools").is_none()
            && target.get("tool_choice").is_none()
        {
            return Ok(None);
        }
        let mut names = HashSet::new();
        for tool in target["tools"].as_array().into_iter().flatten() {
            let name = tool["name"]
                .as_str()
                .or_else(|| tool["function"]["name"].as_str())
                .ok_or_else(|| error("$.tools", "missing function name"))?;
            if !names.insert(name.to_owned()) {
                return Err(error("$.tools", "duplicate function name"));
            }
        }
        let prior_ids = validate_tool_history(target, &names)?;
        let choice = &target["tool_choice"];
        let mode = choice.as_str().or_else(|| choice["type"].as_str());
        let required = matches!(mode, Some("required" | "any" | "function" | "tool"));
        let parallel =
            target["parallel_tool_calls"] != false && choice["disable_parallel_tool_use"] != true;
        if mode == Some("none") {
            names.clear();
        }
        if let Some(name) = choice["name"]
            .as_str()
            .or_else(|| choice["function"]["name"].as_str())
        {
            names.retain(|n| n == name);
        }
        if required && names.is_empty() {
            return Err(error("$.tool_choice", "expected a declared function"));
        }
        Ok(Some(Self {
            prior_ids,
            names,
            parallel,
            required,
        }))
    }
}

fn validate_tool_history(
    target: &Value,
    names: &HashSet<String>,
) -> Result<HashSet<String>, ConversionError> {
    let mut seen = HashSet::new();
    let mut pending = HashSet::new();
    for message in target["messages"].as_array().into_iter().flatten() {
        let blocks = message["content"]
            .as_array()
            .map(Vec::as_slice)
            .unwrap_or_default();
        let results = blocks
            .iter()
            .filter(|b| b["type"] == "tool_result")
            .map(|b| &b["tool_use_id"])
            .chain(message.get("tool_call_id"));
        let mut returned = false;
        for value in results {
            let id = required_string(value, "$.tool_call_id")?;
            if !pending.remove(id) {
                return Err(error("$.messages", "tool result has no unresolved call"));
            }
            returned = true;
        }
        if returned {
            continue;
        }
        if !pending.is_empty() {
            return Err(error(
                "$.messages",
                "tool results must precede the next message",
            ));
        }
        let calls = blocks
            .iter()
            .filter(|b| b["type"] == "tool_use")
            .map(|b| (&b["id"], &b["name"]))
            .chain(
                message["tool_calls"]
                    .as_array()
                    .into_iter()
                    .flatten()
                    .map(|t| (&t["id"], &t["function"]["name"])),
            );
        for (id, name) in calls {
            let id = required_string(id, "$.tool_call_id")?;
            let name = required_string(name, "$.tools.name")?;
            if !names.contains(name) || !seen.insert(id.to_owned()) {
                return Err(error("$.messages", "ambiguous or undeclared tool call"));
            }
            pending.insert(id);
        }
    }
    if !pending.is_empty() {
        return Err(error("$.messages", "missing tool result"));
    }
    Ok(seen)
}

impl ResponseContext {
    pub(super) fn allows_private_thinking(&self) -> bool {
        self.adaptive_thinking
    }

    pub(super) fn schema(&self) -> Option<&Value> {
        self.messages_schema
            .as_ref()
            .or_else(|| self.text.as_ref()?.pointer("/format/schema"))
    }

    pub(super) fn check_tool(
        &self,
        id: &str,
        name: &str,
        duplicate: bool,
        count: usize,
    ) -> Result<(), ConversionError> {
        if let Some(policy) = &self.tool_policy
            && (!policy.names.contains(name)
                || policy.prior_ids.contains(id)
                || duplicate
                || (!policy.parallel && count > 0))
        {
            return Err(error("$.tools", "unexpected tool call"));
        }
        Ok(())
    }

    pub(super) fn check_answer(&self, text: &str, reason: &str) -> Result<(), ConversionError> {
        if reason == "stop" && self.tool_policy.as_ref().is_some_and(|p| p.required) {
            return Err(error("$.tool_choice", "required tool call missing"));
        }
        if reason == "tool_calls" && text.is_empty() {
            return Ok(());
        }
        if let Some(schema) = self.schema()
            && reason != "length"
            && (reason != "stop" || !matches_schema(schema, text))
        {
            let mut failure = error("$.content", "output violates the requested JSON schema");
            failure.schema_mismatch = true;
            return Err(failure);
        }
        Ok(())
    }
}

pub(super) fn private_block_size(block: &Value, path: &str) -> Result<usize, ConversionError> {
    let fields = required_object(block, path)?;
    if block["type"] == "redacted_thinking" {
        checked_keys(fields, path, &["type", "data"])?;
        return Ok(required_string(field(block, "data", path)?, &format!("{path}.data"))?.len());
    }
    checked_keys(fields, path, &["type", "thinking", "signature"])?;
    let text = field(block, "thinking", path)?
        .as_str()
        .ok_or_else(|| error(path, "expected thinking string"))?;
    let signature = fields
        .get("signature")
        .map(|v| {
            v.as_str()
                .ok_or_else(|| error(path, "expected signature string"))
        })
        .transpose()?;
    Ok(text.len().saturating_add(signature.map_or(0, str::len)))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn schema_validation_reads_nested_json_without_losing_keys_or_numbers() {
        let schema = json!({"type":"object","additionalProperties":false,
            "required":["items","note"],"properties":{
                "items":{"type":"array","items":{"type":"object","additionalProperties":false,
                    "required":["id","value","enabled","nothing"],"properties":{
                        "id":{"type":"integer"},"value":{"type":"number"},
                        "enabled":{"type":"boolean"},"nothing":{"type":"null"}}}},
                "note":{"type":"string"}}});
        assert!(supported(&schema, 0));
        let good = r#"{"items":[{"id":18446744073709551615,"value":1.5,"enabled":true,"nothing":null}],"note":"a\"b\\c"}"#;
        assert!(matches_schema(&schema, good));
        assert!(matches_schema(
            &schema,
            r#"{"items":[{"id":0,"value":1e400,"enabled":false,"nothing":null}],"note":"ok"}"#
        ));
        for bad in [
            r#"{"items":[{"id":1,"id":2,"value":1,"enabled":true,"nothing":null}],"note":"ok"}"#,
            r#"{"items":[{"id":1,"\u0069d":2,"value":1,"enabled":true,"nothing":null}],"note":"ok"}"#,
            r#"{"items":[{"id":1.0,"value":1,"enabled":true,"nothing":null}],"note":"ok"}"#,
            r#"{"items":[{"id":1e0,"value":1,"enabled":true,"nothing":null}],"note":"ok"}"#,
            r#"{"items":[{"id":1,"value":{"$serde_json::private::Number":"1"},"enabled":true,"nothing":null}],"note":"ok"}"#,
            r#"{"items":[{"id":18446744073709551616,"value":1,"enabled":true,"nothing":null}],"note":"ok"}"#,
            r#"{"items":[{"id":-9223372036854775809,"value":1,"enabled":true,"nothing":null}],"note":"ok"}"#,
            r#"{"items":[{"id":1,"value":1,"enabled":"true","nothing":null}],"note":"ok"}"#,
            r#"{"items":[{"id":1,"value":1,"enabled":true}],"note":"ok"}"#,
            r#"{"items":[{"id":1,"value":1,"enabled":true,"nothing":null,"extra":0}],"note":"ok"}"#,
            r#"{"items":[],"note":"ok"} null"#,
            r#"{"items":[],"note":"ok","note":"again"}"#,
        ] {
            assert!(!matches_schema(&schema, bad), "{bad}");
        }
    }
}
