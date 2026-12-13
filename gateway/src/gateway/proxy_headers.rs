use hyper::{HeaderMap, header::HeaderValue};

pub(super) fn upstream_request_id(headers: &HeaderMap, gateway_id: &str) -> String {
    crate::provider::transport::PROVIDER_REQUEST_ID_HEADERS
        .into_iter()
        .find_map(|name| provider_id_header(headers, name, gateway_id))
        .unwrap_or_default()
        .to_owned()
}

pub(super) fn provider_id_header<'a>(
    headers: &'a HeaderMap,
    name: &str,
    gateway_id: &str,
) -> Option<&'a str> {
    let mut values = headers.get_all(name).iter();
    let value = values.next()?.to_str().ok()?;
    (values.next().is_none()
        && !value.is_empty()
        && value.len() <= 512
        && value.trim() == value
        && !value.eq_ignore_ascii_case(gateway_id)
        && !value.chars().any(char::is_control))
    .then_some(value)
}

pub(super) fn resolve_client_ip(
    headers: &HeaderMap,
    peer: Option<crate::server::PeerAddr>,
    trusted_hops: usize,
) -> String {
    let fallback = || {
        peer.map(|peer| peer.0.ip().to_canonical().to_string())
            .unwrap_or_default()
    };
    let Some(forwarded) = headers
        .get("x-forwarded-for")
        .and_then(|value| value.to_str().ok())
        .map(str::trim)
        .filter(|value| !value.is_empty())
    else {
        return fallback();
    };
    let mut addresses = Vec::new();
    for value in forwarded.split(',') {
        let Ok(address) = value.trim().parse::<std::net::IpAddr>() else {
            return fallback();
        };
        addresses.push(address.to_canonical());
    }
    addresses
        .len()
        .checked_sub(1 + trusted_hops)
        .and_then(|index| addresses.get(index))
        .map(ToString::to_string)
        .unwrap_or_else(fallback)
}

pub(super) fn apply_forwarded_headers(
    headers: &mut HeaderMap,
    peer: Option<crate::server::PeerAddr>,
    inbound_host: Option<&str>,
) {
    if let Some(peer) = peer {
        let client_ip = peer.0.ip().to_canonical().to_string();
        let prior = headers
            .get_all("x-forwarded-for")
            .iter()
            .filter_map(|value| value.to_str().ok())
            .collect::<Vec<_>>()
            .join(", ");
        let forwarded = if prior.is_empty() {
            client_ip
        } else {
            format!("{prior}, {client_ip}")
        };
        if let Ok(value) = HeaderValue::from_str(&forwarded) {
            headers.insert("x-forwarded-for", value);
        }
    }
    if let Some(host) = inbound_host.and_then(|host| HeaderValue::from_str(host).ok()) {
        headers.insert("x-forwarded-host", host);
    }
    headers.insert("x-forwarded-proto", HeaderValue::from_static("http"));
}

pub(super) fn trusted_managed_retry(headers: &HeaderMap, expected_token: &str) -> bool {
    if expected_token.trim().is_empty()
        || headers
            .get("x-tidemind-quota-retry-managed")
            .and_then(|value| value.to_str().ok())
            .map(str::trim)
            != Some("1")
        || headers
            .get("x-tidemind-quota-retry-terminal")
            .and_then(|value| value.to_str().ok())
            .is_some_and(|value| !value.trim().is_empty())
    {
        return false;
    }
    let provided = headers
        .get("x-platform-authorization")
        .and_then(|value| value.to_str().ok())
        .map(str::trim)
        .and_then(|value| value.strip_prefix("Bearer "))
        .map(str::trim)
        .unwrap_or_default();
    constant_time_equal(provided.as_bytes(), expected_token.trim().as_bytes())
}

fn constant_time_equal(left: &[u8], right: &[u8]) -> bool {
    if left.len() != right.len() {
        return false;
    }
    left.iter()
        .zip(right)
        .fold(0_u8, |difference, (left, right)| {
            difference | (left ^ right)
        })
        == 0
}

pub(super) fn strip_internal_headers(headers: &mut HeaderMap) {
    let sensitive: Vec<_> = headers
        .keys()
        .filter(|name| {
            name.as_str().starts_with("x-gateway-") || name.as_str().starts_with("x-lyra-")
        })
        .cloned()
        .collect();
    for name in sensitive {
        headers.remove(name);
    }
    for name in [
        "x-apigo-request-id",
        "x-backend-request-id",
        "x-upstream-request-id",
        "x-apigo-userid",
        "x-platform-authorization",
        "x-tidemind-quota-retry-managed",
        "x-tidemind-quota-retry-terminal",
        "x-tidemind-quota-mode",
        "x-tidemind-quota-reason",
        "x-tidemind-quota-scope",
        "x-tidemind-quota-dimension",
        "x-tidemind-quota-apikey-rpm-limit",
        "x-tidemind-quota-apikey-tpm-limit",
        "x-tidemind-quota-apikey-concurrency-limit",
    ] {
        headers.remove(name);
    }
}

pub(super) fn sanitize_transformed_response_headers(headers: &mut HeaderMap) {
    for name in [
        "content-length",
        "content-encoding",
        "content-range",
        "transfer-encoding",
        "etag",
        "content-md5",
        "digest",
    ] {
        headers.remove(name);
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn skips_echoes_and_ambiguous_ids_on_all_header_names() {
        for name in crate::provider::transport::PROVIDER_REQUEST_ID_HEADERS {
            let mut headers = HeaderMap::new();
            for id in ["gateway-id", "GATEWAY-ID", "x\ty", " x", &"x".repeat(513)] {
                headers.insert(name, HeaderValue::from_str(id).unwrap());
                assert!(upstream_request_id(&headers, "gateway-id").is_empty());
            }
            headers.insert(name, HeaderValue::from_static("provider"));
            assert_eq!(upstream_request_id(&headers, "gateway-id"), "provider");
            headers.append(name, HeaderValue::from_static("ambiguous"));
            assert!(upstream_request_id(&headers, "gateway-id").is_empty());
        }
        let mut headers = HeaderMap::new();
        headers.insert("x-apigo-request-id", HeaderValue::from_static("gateway-id"));
        headers.insert("x-request-id", HeaderValue::from_static("provider"));
        assert_eq!(upstream_request_id(&headers, "gateway-id"), "provider");
    }

    #[test]
    fn anthropic_request_id_is_available_to_attempt_and_usage_paths() {
        let mut headers = HeaderMap::new();
        headers.insert("request-id", HeaderValue::from_static("anthropic-actual-1"));
        headers.insert("x-request-id", HeaderValue::from_static("gateway-1"));
        assert_eq!(
            upstream_request_id(&headers, "gateway-1"),
            "anthropic-actual-1"
        );
        headers.insert("x-request-id", HeaderValue::from_static("openai-actual-1"));
        assert_eq!(
            upstream_request_id(&headers, "gateway-1"),
            "openai-actual-1"
        );
    }
}
