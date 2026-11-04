//! Signed delegation and per-attempt context shared with Lyra.
use base64::{Engine as _, engine::general_purpose::URL_SAFE_NO_PAD};
use chrono::{DateTime, Duration, Utc};
use serde::{Deserialize, Serialize};
use std::collections::{BTreeMap, BTreeSet};
use thiserror::Error;
pub(crate) mod signing {
    use aws_lc_rs::hmac;
    pub fn hmac_sha256(key: &[u8], message: &[u8]) -> [u8; 32] {
        let key = hmac::Key::new(hmac::HMAC_SHA256, key);
        let tag = hmac::sign(&key, message);
        let mut result = [0; 32];
        result.copy_from_slice(tag.as_ref());
        result
    }
    pub fn constant_time_equal(left: &[u8], right: &[u8]) -> bool {
        aws_lc_rs::constant_time::verify_slices_are_equal(left, right).is_ok()
    }
}
pub const DELEGATION_HEADER: &str = "x-gateway-delegation";
pub const CALL_CONTEXT_HEADER: &str = "x-gateway-call-context";

#[derive(Clone, Debug, Error, Eq, PartialEq)]
#[error("invalid delegated model call context")]
pub struct ContractError;

#[derive(Clone, Debug, Deserialize, Eq, PartialEq, Serialize)]
#[serde(deny_unknown_fields)]
pub struct ExecutionContext {
    pub version: u32,
    pub provider_id: String,
    pub settlement_kind: String,
    pub execution_id: String,
    pub call_id: String,
    pub parent_request_id: String,
    pub labels: BTreeMap<String, String>,
}
impl ExecutionContext {
    pub fn decode(encoded: &str) -> Result<Self, ContractError> {
        if encoded.len() > 8192 {
            return Err(ContractError);
        }
        let bytes = URL_SAFE_NO_PAD.decode(encoded).map_err(|_| ContractError)?;
        let context: Self = serde_json::from_slice(&bytes).map_err(|_| ContractError)?;
        context.validate()?;
        Ok(context)
    }
    pub fn validate(&self) -> Result<(), ContractError> {
        if self.version != 1
            || !valid_provider_id(&self.provider_id)
            || !bounded(&self.settlement_kind, 64)
            || !bounded(&self.execution_id, 128)
            || uuid::Uuid::parse_str(&self.call_id).is_err()
            || !bounded(&self.parent_request_id, 128)
            || self
                .labels
                .get("role")
                .is_none_or(|role| !bounded(role, 256))
            || self.labels.len() > 16
            || self
                .labels
                .iter()
                .any(|(k, v)| !bounded(k, 64) || !bounded(v, 256))
        {
            return Err(ContractError);
        }
        Ok(())
    }
}

#[derive(Clone, Debug, Deserialize, Eq, PartialEq, Serialize)]
#[serde(deny_unknown_fields)]
pub struct Delegation {
    pub version: u32,
    pub api_key_id: i64,
    pub workspace_id: String,
    pub provider_id: String,
    pub parent_request_id: String,
    pub lyra_model: String,
    pub lyra_model_version: i64,
    pub lyra_protocol: String,
    /// Canonical client IP captured and signed at the public entry point.
    pub client_ip: String,
    pub audience: String,
    pub issued_at: DateTime<Utc>,
    pub expires_at: DateTime<Utc>,
    pub nonce: String,
    pub allowed_models: Vec<String>,
    pub max_calls: i64,
}
impl Delegation {
    pub fn validate(&self, now: DateTime<Utc>) -> Result<(), ContractError> {
        let models: BTreeSet<_> = self
            .allowed_models
            .iter()
            .map(|s| s.to_ascii_lowercase())
            .collect();
        let ttl = self.expires_at.signed_duration_since(self.issued_at);
        if self.version != 1
            || self.api_key_id <= 0
            || !bounded(&self.workspace_id, 128)
            || !valid_provider_id(&self.provider_id)
            || !bounded(&self.parent_request_id, 128)
            || !self.lyra_model.starts_with("lyra/")
            || !bounded(&self.lyra_model, 128)
            || self.lyra_model_version <= 0
            || !matches!(
                self.lyra_protocol.as_str(),
                "openai_chat_completions" | "openai_responses" | "anthropic_messages"
            )
            || (!self.client_ip.is_empty() && self.client_ip.parse::<std::net::IpAddr>().is_err())
            || self.audience != "gateway-model-call"
            || !bounded(&self.nonce, 128)
            || self.allowed_models.is_empty()
            || self.allowed_models.len() > 256
            || models.len() != self.allowed_models.len()
            || self.allowed_models.iter().any(|m| !bounded(m, 128))
            || !(1..=256).contains(&self.max_calls)
            || ttl <= Duration::zero()
            || ttl > Duration::minutes(20)
            || now < self.issued_at
            || now >= self.expires_at
        {
            return Err(ContractError);
        }
        Ok(())
    }
    pub fn sign(&self, key: &[u8]) -> Result<String, ContractError> {
        self.validate(self.issued_at)?;
        if key.is_empty() {
            return Err(ContractError);
        }
        let payload = URL_SAFE_NO_PAD.encode(serde_json::to_vec(self).map_err(|_| ContractError)?);
        let sig = signing::hmac_sha256(key, payload.as_bytes());
        Ok(format!("{payload}.{}", URL_SAFE_NO_PAD.encode(sig)))
    }
    pub fn verify(encoded: &str, key: &[u8], now: DateTime<Utc>) -> Result<Self, ContractError> {
        if encoded.len() > 65536 || key.is_empty() {
            return Err(ContractError);
        }
        let (payload, sig) = encoded.split_once('.').ok_or(ContractError)?;
        let sig = URL_SAFE_NO_PAD.decode(sig).map_err(|_| ContractError)?;
        if !signing::constant_time_equal(&sig, &signing::hmac_sha256(key, payload.as_bytes())) {
            return Err(ContractError);
        }
        let raw = URL_SAFE_NO_PAD.decode(payload).map_err(|_| ContractError)?;
        let value: Self = serde_json::from_slice(&raw).map_err(|_| ContractError)?;
        value.validate(now)?;
        Ok(value)
    }
    pub fn allows(&self, model: &str, context: &ExecutionContext) -> bool {
        context.validate().is_ok()
            && context.settlement_kind == "lyra_execution"
            && context.provider_id == self.provider_id
            && context.parent_request_id == self.parent_request_id
            && self
                .allowed_models
                .iter()
                .any(|m| m.eq_ignore_ascii_case(model))
    }
}
fn valid_provider_id(value: &str) -> bool {
    !value.is_empty()
        && value.len() <= 63
        && value
            .bytes()
            .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == b'_' || c == b'-')
}
fn bounded(value: &str, max: usize) -> bool {
    !value.is_empty()
        && value == value.trim()
        && value.len() <= max
        && !value.chars().any(char::is_control)
}

#[cfg(test)]
mod tests {
    use super::*;
    use chrono::TimeZone;

    fn grant() -> Delegation {
        let now = Utc.with_ymd_and_hms(2026, 1, 1, 0, 0, 0).single().unwrap();
        Delegation {
            version: 1,
            api_key_id: 7,
            workspace_id: "platform:1".into(),
            provider_id: "lyra".into(),
            parent_request_id: "parent".into(),
            lyra_model: "lyra/team".into(),
            lyra_model_version: 1,
            lyra_protocol: "openai_responses".into(),
            client_ip: String::new(),
            audience: "gateway-model-call".into(),
            issued_at: now,
            expires_at: now + Duration::minutes(5),
            nonce: "nonce".into(),
            allowed_models: vec!["model-a".into()],
            max_calls: 2,
        }
    }
    fn context() -> ExecutionContext {
        ExecutionContext {
            version: 1,
            provider_id: "lyra".into(),
            settlement_kind: "lyra_execution".into(),
            execution_id: "execution".into(),
            call_id: "00000000-0000-0000-0000-000000000001".into(),
            parent_request_id: "parent".into(),
            labels: BTreeMap::from([("role".into(), "member".into())]),
        }
    }
    #[test]
    fn tamper_expiry_and_context_are_rejected() {
        let grant = grant();
        let signed = grant.sign(b"test-key").unwrap();
        assert_eq!(
            Delegation::verify(&signed, b"test-key", grant.issued_at).unwrap(),
            grant
        );
        assert!(Delegation::verify(&signed, b"wrong-key", grant.issued_at).is_err());
        assert!(Delegation::verify(&signed, b"test-key", grant.expires_at).is_err());
        let (payload, signature) = signed.split_once('.').unwrap();
        let mut value: serde_json::Value =
            serde_json::from_slice(&URL_SAFE_NO_PAD.decode(payload).unwrap()).unwrap();
        for (field, replacement) in [
            ("lyra_model", serde_json::json!("lyra/other")),
            ("lyra_model_version", serde_json::json!(2)),
            ("lyra_protocol", serde_json::json!("anthropic_messages")),
        ] {
            let original = value[field].clone();
            value[field] = replacement;
            let tampered = format!(
                "{}.{}",
                URL_SAFE_NO_PAD.encode(serde_json::to_vec(&value).unwrap()),
                signature
            );
            assert!(Delegation::verify(&tampered, b"test-key", grant.issued_at).is_err());
            value[field] = original;
        }
        let mut changed = signed.into_bytes();
        changed[0] = if changed[0] == b'A' { b'B' } else { b'A' };
        assert!(
            Delegation::verify(
                std::str::from_utf8(&changed).unwrap(),
                b"test-key",
                grant.issued_at
            )
            .is_err()
        );
        assert!(grant.allows("model-a", &context()));
        let mut altered = context();
        altered.parent_request_id = "other".into();
        assert!(!grant.allows("model-a", &altered));
        altered = context();
        altered.settlement_kind = "other".into();
        assert!(!grant.allows("model-a", &altered));
        assert!(!grant.allows("lyra/recursive", &context()));
    }
}
