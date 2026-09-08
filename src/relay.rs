//! Verification for Platform-signed relay client IP metadata.

use chrono::{DateTime, Utc};
use hyper::HeaderMap;
use sha2::{Digest, Sha256};

const RELAY_CLIENT_IP: &str = "x-tidemind-relay-client-ip";
const RELAY_TIMESTAMP: &str = "x-tidemind-relay-timestamp";
const RELAY_SIGNATURE: &str = "x-tidemind-relay-signature";
const MAX_RELAY_AGE_SECONDS: i64 = 30;

/// Removes relay metadata and returns the verified, normalized client address.
pub(crate) fn take_relay_client_ip(
    headers: &mut HeaderMap,
    secret: &str,
    api_key_hash: &str,
    method: &str,
    path: &str,
    now: DateTime<Utc>,
) -> Option<String> {
    let client_ip = take_header(headers, RELAY_CLIENT_IP);
    let timestamp = take_header(headers, RELAY_TIMESTAMP);
    let signature = take_header(headers, RELAY_SIGNATURE);
    let seconds = timestamp.parse::<i64>().ok()?;
    if secret.trim().is_empty()
        || api_key_hash.is_empty()
        || signature.is_empty()
        || now.timestamp().abs_diff(seconds) > MAX_RELAY_AGE_SECONDS as u64
    {
        return None;
    }
    let address: std::net::IpAddr = client_ip.parse().ok()?;
    let normalized = address.to_string();
    let payload = format!("v1\n{timestamp}\n{method}\n{path}\n{api_key_hash}\n{normalized}");
    verify_hex_signature(secret.as_bytes(), payload.as_bytes(), &signature).then_some(normalized)
}

fn take_header(headers: &mut HeaderMap, name: &'static str) -> String {
    headers
        .remove(name)
        .and_then(|value| value.to_str().ok().map(str::trim).map(str::to_owned))
        .unwrap_or_default()
}

fn verify_hex_signature(key: &[u8], message: &[u8], signature: &str) -> bool {
    let Some(provided) = decode_hex(signature) else {
        return false;
    };
    constant_time_equal(&provided, &hmac_sha256(key, message))
}

fn hmac_sha256(key: &[u8], message: &[u8]) -> [u8; 32] {
    const BLOCK: usize = 64;
    let mut normalized = [0_u8; BLOCK];
    if key.len() > BLOCK {
        normalized[..32].copy_from_slice(&Sha256::digest(key));
    } else {
        normalized[..key.len()].copy_from_slice(key);
    }
    let mut inner = [0x36_u8; BLOCK];
    let mut outer = [0x5c_u8; BLOCK];
    for index in 0..BLOCK {
        inner[index] ^= normalized[index];
        outer[index] ^= normalized[index];
    }
    let mut digest = Sha256::new();
    digest.update(inner);
    digest.update(message);
    let inner_hash = digest.finalize();
    let mut digest = Sha256::new();
    digest.update(outer);
    digest.update(inner_hash);
    digest.finalize().into()
}

fn constant_time_equal(left: &[u8], right: &[u8]) -> bool {
    left.len() == right.len()
        && left
            .iter()
            .zip(right)
            .fold(0_u8, |difference, (left, right)| {
                difference | (left ^ right)
            })
            == 0
}

fn decode_hex(value: &str) -> Option<Vec<u8>> {
    if !value.len().is_multiple_of(2) {
        return None;
    }
    value
        .as_bytes()
        .chunks_exact(2)
        .map(|pair| {
            let high = (pair[0] as char).to_digit(16)?;
            let low = (pair[1] as char).to_digit(16)?;
            Some(((high << 4) | low) as u8)
        })
        .collect()
}

#[cfg(test)]
mod tests {
    use chrono::{Duration, Utc};
    use hyper::{HeaderMap, header::HeaderValue};

    use super::{
        RELAY_CLIENT_IP, RELAY_SIGNATURE, RELAY_TIMESTAMP, hmac_sha256, take_relay_client_ip,
    };

    #[test]
    fn accepts_only_a_fresh_bound_and_signed_client_ip() {
        let now = Utc::now();
        let timestamp = now.timestamp().to_string();
        let key_hash = "ab".repeat(32);
        let address = "203.0.113.10";
        let payload = format!("v1\n{timestamp}\nPOST\n/v1/chat/completions\n{key_hash}\n{address}");
        let signature = hmac_sha256(b"relay-secret", payload.as_bytes())
            .iter()
            .map(|byte| format!("{byte:02x}"))
            .collect::<String>();
        let mut headers = HeaderMap::new();
        headers.insert(RELAY_CLIENT_IP, HeaderValue::from_static(address));
        headers.insert(
            RELAY_TIMESTAMP,
            timestamp.parse().expect("timestamp header"),
        );
        headers.insert(
            RELAY_SIGNATURE,
            signature.parse().expect("signature header"),
        );

        assert_eq!(
            take_relay_client_ip(
                &mut headers,
                "relay-secret",
                &key_hash,
                "POST",
                "/v1/chat/completions",
                now,
            ),
            Some(address.into())
        );
        assert!(!headers.contains_key(RELAY_CLIENT_IP));
        assert!(!headers.contains_key(RELAY_TIMESTAMP));
        assert!(!headers.contains_key(RELAY_SIGNATURE));
    }

    #[test]
    fn rejects_expired_metadata() {
        let now = Utc::now();
        let mut headers = HeaderMap::new();
        headers.insert(RELAY_CLIENT_IP, HeaderValue::from_static("203.0.113.10"));
        headers.insert(
            RELAY_TIMESTAMP,
            (now - Duration::seconds(31))
                .timestamp()
                .to_string()
                .parse()
                .expect("timestamp header"),
        );
        headers.insert(RELAY_SIGNATURE, HeaderValue::from_static("00"));

        assert_eq!(
            take_relay_client_ip(
                &mut headers,
                "relay-secret",
                "ab",
                "POST",
                "/v1/chat/completions",
                now
            ),
            None
        );
    }

    #[test]
    fn rejects_extreme_timestamps_and_wrong_signature_bindings() {
        let now = Utc::now();
        let mut headers = HeaderMap::new();
        headers.insert(RELAY_CLIENT_IP, HeaderValue::from_static("203.0.113.10"));
        headers.insert(
            RELAY_TIMESTAMP,
            HeaderValue::from_static("-9223372036854775808"),
        );
        headers.insert(RELAY_SIGNATURE, HeaderValue::from_static("00"));
        assert_eq!(
            take_relay_client_ip(
                &mut headers,
                "relay-secret",
                "ab",
                "POST",
                "/v1/chat/completions",
                now,
            ),
            None
        );

        let timestamp = now.timestamp().to_string();
        let key_hash = "ab".repeat(32);
        let payload =
            format!("v1\n{timestamp}\nPOST\n/v1/chat/completions\n{key_hash}\n203.0.113.10");
        let signature = hmac_sha256(b"relay-secret", payload.as_bytes())
            .iter()
            .map(|byte| format!("{byte:02x}"))
            .collect::<String>();
        let mut headers = HeaderMap::new();
        headers.insert(RELAY_CLIENT_IP, HeaderValue::from_static("203.0.113.10"));
        headers.insert(
            RELAY_TIMESTAMP,
            timestamp.parse().expect("timestamp header"),
        );
        headers.insert(
            RELAY_SIGNATURE,
            signature.parse().expect("signature header"),
        );
        assert_eq!(
            take_relay_client_ip(
                &mut headers,
                "wrong-secret",
                &key_hash,
                "POST",
                "/v1/responses",
                now,
            ),
            None
        );
    }
}
