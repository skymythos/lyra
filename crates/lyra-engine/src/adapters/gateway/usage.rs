use serde_json::Value;

// Source: Go Gateway adapter native metering limit and maximum recursion depth.
const MAX_USAGE_BYTES: usize = 64 << 10;
const MAX_USAGE_DEPTH: usize = 16;

pub(super) fn original_size_valid(raw: &[u8]) -> bool {
    serde_json::from_slice::<std::collections::BTreeMap<String, Box<serde_json::value::RawValue>>>(
        raw,
    )
    .ok()
    .and_then(|mut root| root.remove("usage"))
    .is_some_and(|usage| usage.get().len() <= MAX_USAGE_BYTES)
}

pub(super) fn valid(value: &Value) -> bool {
    value.is_object() && value.to_string().len() <= MAX_USAGE_BYTES && !unsafe_value(value, 0, &[])
}

fn unsafe_value(value: &Value, depth: usize, path: &[String]) -> bool {
    if depth > MAX_USAGE_DEPTH {
        return true;
    }
    match value {
        Value::Object(fields) => fields
            .iter()
            .any(|(key, nested)| unsafe_field(key, nested, depth, path)),
        Value::Array(items) => items
            .iter()
            .any(|item| unsafe_value(item, depth + 1, &next_path(path, "[]"))),
        Value::Number(number) => number.as_f64().is_none_or(|number| !number.is_finite()),
        Value::String(text) => {
            path != ["key:x_details", "[]", "key:x_billing_type"] || text != "response_api"
        }
        _ => false,
    }
}

fn unsafe_field(key: &str, value: &Value, depth: usize, path: &[String]) -> bool {
    if path.is_empty() {
        if let Some(valid) = label(key, value) {
            return !valid;
        }
        if key == "iterations" {
            return unsafe_iterations(value, depth + 1);
        }
    }
    if key == "x_billing_type"
        && path == ["key:x_details", "[]"]
        && value.as_str() != Some("response_api")
    {
        return true;
    }
    forbidden_key(key) || unsafe_value(value, depth + 1, &next_path(path, &format!("key:{key}")))
}

fn next_path(path: &[String], segment: &str) -> Vec<String> {
    let mut next = path.to_vec();
    next.push(segment.to_owned());
    next
}

fn label(key: &str, value: &Value) -> Option<bool> {
    let allowed: &[&str] = match key {
        "service_tier" => &["standard", "priority", "batch"],
        "inference_geo" => &["global", "us"],
        "speed" => &["standard", "fast"],
        _ => return None,
    };
    Some(value.is_null() || value.as_str().is_some_and(|v| allowed.contains(&v)))
}

fn unsafe_iterations(value: &Value, depth: usize) -> bool {
    if value.is_null() {
        return false;
    }
    let Some(items) = value.as_array() else {
        return true;
    };
    items.iter().any(|item| {
        let Some(fields) = item.as_object() else {
            return true;
        };
        if !matches!(
            fields.get("type").and_then(Value::as_str),
            Some("message" | "compaction")
        ) {
            return true;
        }
        fields
            .iter()
            .filter(|(key, _)| key.as_str() != "type")
            .any(|(key, value)| {
                unsafe_field(
                    key,
                    value,
                    depth + 1,
                    &["key:iterations".into(), "[]".into()],
                )
            })
    })
}

fn forbidden_key(key: &str) -> bool {
    matches!(
        key.trim().to_lowercase().replace('-', "_").as_str(),
        "prompt"
            | "response"
            | "request"
            | "messages"
            | "content"
            | "authorization"
            | "auth"
            | "bearer"
            | "token"
            | "api_key"
            | "apikey"
            | "x_api_key"
            | "xapikey"
            | "access_token"
            | "accesstoken"
            | "refresh_token"
            | "refreshtoken"
            | "oauth_token"
            | "oauthtoken"
            | "id_token"
            | "idtoken"
            | "private_key"
            | "privatekey"
            | "client_secret"
            | "clientsecret"
            | "credential"
            | "credentials"
            | "secret"
            | "password"
            | "cookie"
            | "set_cookie"
    )
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;
    #[test]
    fn admits_only_native_labels_and_precise_numbers() {
        let value: Value = serde_json::from_str(r#"{"input_tokens":9007199254740993,"service_tier":"standard","iterations":[{"type":"message","output_tokens":4}]}"#).unwrap();
        assert!(valid(&value));
        assert_eq!(value["input_tokens"].to_string(), "9007199254740993");
        for bad in [
            json!({"metadata":{"service_tier":"standard"}}),
            json!({"service_tier":7}),
            json!({"iterations":[{"type":"message","api_key":1}]}),
            json!({"iterations":[{"type":"secret"}]}),
        ] {
            assert!(!valid(&bad));
        }
        assert!(!valid(
            &serde_json::from_str::<Value>(r#"{"input_tokens":1e10000}"#).unwrap()
        ));
        assert!(valid(
            &json!({"x_details":[{"x_billing_type":"response_api","input_tokens":2}]})
        ));
    }
}
