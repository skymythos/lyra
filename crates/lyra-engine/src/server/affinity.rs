//! Interoperate with Go AES-256-GCM session hints; hints contain only logical models, never credentials.
use super::wire::*;
use aws_lc_rs::{
    aead::{AES_256_GCM, Aad, LessSafeKey, Nonce, UnboundKey},
    rand::{SecureRandom, SystemRandom},
};
use axum::http::HeaderMap;
use base64::{Engine as _, engine::general_purpose::URL_SAFE_NO_PAD};
use serde_json::{Value, json};
use sha2::{Digest, Sha256};
/// Go GCM nonce is fixed at 12 bytes; session hints expire after 24 hours.
const NONCE_BYTES: usize = 12;
const AFFINITY_TTL_SECONDS: i64 = 24 * 60 * 60;
const AAD: &[u8] = b"lyra-session-affinity-v1";
#[derive(Clone)]
pub(super) struct Affinity {
    key: Vec<u8>,
    session: String,
    model: String,
    preset: String,
    protocol: String,
}
fn plain_id(value: &str) -> bool {
    !value.is_empty()
        && value.len() <= 128
        && value
            .bytes()
            .all(|v| v.is_ascii_alphanumeric() || matches!(v, b'_' | b'-'))
}
fn cipher(key: &[u8]) -> Result<LessSafeKey, &'static str> {
    UnboundKey::new(&AES_256_GCM, key)
        .map(LessSafeKey::new)
        .map_err(|_| "affinity key")
}
pub(super) fn prepare(
    root: &Value,
    context: &Value,
    binding: (&str, &str, &str),
) -> Result<(Option<Affinity>, Value), &'static str> {
    let ext = &root["lyra"];
    if !text(ext, "turn_id").is_empty() || !text(ext, "parent_turn_id").is_empty() {
        return Err("invalid_request");
    }
    let session = text(ext, "session_id");
    if session.is_empty() {
        return Ok((None, Value::Null));
    }
    let key = URL_SAFE_NO_PAD
        .decode(text(context, "affinity_key"))
        .map_err(|_| "affinity key")?;
    if key.len() != 32 {
        return Err("affinity key");
    }
    let (model, preset, protocol) = binding;
    let mut state = Affinity {
        key,
        session: session.into(),
        model: model.into(),
        preset: preset.into(),
        protocol: protocol.into(),
    };
    if !session.starts_with("lra1_") {
        if !plain_id(session) {
            return Err("session");
        }
        return Ok((Some(state), Value::Null));
    }
    if let Some(payload) = state.decode(session) {
        state.session = text(&payload, "session").into();
        return Ok((Some(state), payload["affinity"].clone()));
    }
    let mut random = [0; 16];
    SystemRandom::new()
        .fill(&mut random)
        .map_err(|_| "random")?;
    state.session = random.iter().map(|v| format!("{v:02x}")).collect();
    Ok((Some(state), Value::Null))
}
impl Affinity {
    fn decode(&self, token: &str) -> Option<Value> {
        let mut raw = URL_SAFE_NO_PAD.decode(token.strip_prefix("lra1_")?).ok()?;
        if raw.len() < NONCE_BYTES + 16 {
            return None;
        }
        let mut nonce = [0; NONCE_BYTES];
        nonce.copy_from_slice(&raw[..NONCE_BYTES]);
        let plaintext = cipher(&self.key)
            .ok()?
            .open_in_place(
                Nonce::assume_unique_for_key(nonce),
                Aad::from(AAD),
                &mut raw[NONCE_BYTES..],
            )
            .ok()?;
        let value: Value = serde_json::from_slice(plaintext).ok()?;
        if number(&value, "version") != 1
            || number(&value, "expires") <= chrono::Utc::now().timestamp()
            || !plain_id(text(&value, "session"))
            || text(&value, "model") != self.model
            || text(&value, "preset") != self.preset
            || value["affinity"].is_null()
            || text(&value["affinity"], "protocol") != self.protocol
        {
            return None;
        }
        Some(value)
    }
    pub(super) fn encode(&self, hint: &Value) -> Result<String, &'static str> {
        if hint.is_null() {
            return Ok(String::new());
        }
        let payload = json!({"version":1,"session":self.session,"model":self.model,"preset":self.preset,"expires":chrono::Utc::now().timestamp()+AFFINITY_TTL_SECONDS,"affinity":hint});
        let mut plaintext = serde_json::to_vec(&payload).map_err(|_| "affinity")?;
        let mut nonce = [0; NONCE_BYTES];
        SystemRandom::new().fill(&mut nonce).map_err(|_| "random")?;
        cipher(&self.key)?
            .seal_in_place_append_tag(
                Nonce::assume_unique_for_key(nonce),
                Aad::from(AAD),
                &mut plaintext,
            )
            .map_err(|_| "affinity")?;
        let mut raw = nonce.to_vec();
        raw.extend(plaintext);
        let token = format!("lra1_{}", URL_SAFE_NO_PAD.encode(raw));
        if token.len() > 4096 {
            return Err("affinity token too large");
        }
        Ok(token)
    }
}
fn valid_header(headers: &HeaderMap, key: &str) -> Option<String> {
    let values: Vec<_> = headers.get_all(key).iter().collect();
    if values.len() != 1 {
        return None;
    }
    let value = values[0].to_str().ok()?;
    (!value.is_empty() && value.len() <= 512 && value.bytes().all(|v| (33..=126).contains(&v)))
        .then(|| value.into())
}
fn optional_header(headers: &HeaderMap, key: &str) -> Value {
    let values: Vec<_> = headers.get_all(key).iter().collect();
    if values.len() != 1 {
        return Value::Null;
    }
    values[0]
        .to_str()
        .ok()
        .filter(|v| !v.is_empty() && v.len() <= 512)
        .map_or(Value::Null, |v| json!(v))
}
pub(super) fn client_session(
    headers: &HeaderMap,
    context: &Value,
    binding: (&str, &str, &str),
) -> Value {
    let (protocol, model, preset) = binding;
    let explicit = valid_header(headers, "x-lyra-session-id");
    let claude = (protocol == "anthropic_messages")
        .then(|| valid_header(headers, "x-claude-code-session-id"))
        .flatten();
    let codex = (protocol == "openai_responses")
        .then(|| valid_header(headers, "session-id"))
        .flatten();
    let identity = if let Some(value) = explicit {
        json!([
            "explicit",
            value,
            optional_header(headers, "x-claude-code-agent-id"),
            optional_header(headers, "x-claude-code-parent-agent-id")
        ])
    } else if let Some(value) = claude {
        json!([
            "claude",
            value,
            optional_header(headers, "x-claude-code-agent-id"),
            optional_header(headers, "x-claude-code-parent-agent-id")
        ])
    } else if let Some(value) = codex {
        json!(["codex", value])
    } else {
        return Value::Null;
    };
    let inner = hex_digest(go_json(&identity).as_bytes());
    let outer = json!([
        "lyra-cli-session-v1",
        context["workspace_id"],
        context["api_key_id"],
        protocol,
        model,
        preset,
        inner
    ]);
    json!({"version":1,"scope_id":format!("apikey:{}",context["api_key_id"].as_u64().unwrap_or_default()),"session_id":hex_digest(go_json(&outer).as_bytes())})
}

fn hex_digest(value: &[u8]) -> String {
    Sha256::digest(value)
        .iter()
        .map(|v| format!("{v:02x}"))
        .collect()
}
