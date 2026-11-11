//! API key snapshot resolution and invalidation.

use hyper::HeaderMap;
use sha2::{Digest, Sha256};
use zeroize::Zeroizing;

mod l1;
mod model_metadata;
pub(crate) use model_metadata::ModelMetadata;
mod resolver;
mod snapshot;

#[allow(
    unused_imports,
    reason = "RuntimeState integration is implemented by a separate module"
)]
pub(crate) use l1::{L1Ttls, ShardedL1};
#[allow(
    unused_imports,
    reason = "GatewayEngine wiring is implemented separately"
)]
pub(crate) use resolver::{ResolveError, Resolver};
#[cfg(test)]
pub(crate) use snapshot::valid_snapshot;
#[allow(
    unused_imports,
    reason = "RuntimeState integration is implemented by a separate module"
)]
pub(crate) use snapshot::{
    ApiKeyConfig, ApiKeyConfigWire, ApiKeyId, ApiKeySnapshot, ApiKeySnapshotWire, ApiKeyStatus,
    FallbackChain, FallbackChainWire, FallbackMode, Generation, IdentityStore, IdentityStoreError,
    ProviderCredential, QuotaLimits, REDIS_RATE_LIMIT_CONTRACT_VERSION, SnapshotValidationError,
    Spend, SpendLimits, SpendWire, SupplyRequestBudget,
};

pub(crate) struct Credential(Zeroizing<String>);

impl Credential {
    pub(crate) fn extract(headers: &HeaderMap, path: &str, query: Option<&str>) -> Option<Self> {
        if let Some(value) = header_value(headers, "authorization") {
            return nonempty(trim_bearer(value)).map(|value| Self(Zeroizing::new(value)));
        }
        if let Some(value) = header_value(headers, "x-api-key") {
            return nonempty(value).map(|value| Self(Zeroizing::new(value)));
        }
        if is_gemini_path(path) {
            if let Some(value) = header_value(headers, "x-goog-api-key") {
                return nonempty(value).map(|value| Self(Zeroizing::new(value)));
            }
            let key = query.and_then(|query| {
                url::form_urlencoded::parse(query.as_bytes())
                    .find_map(|(name, value)| (name == "key").then(|| value.into_owned()))
            });
            return nonempty(key.unwrap_or_default()).map(|value| Self(Zeroizing::new(value)));
        }
        None
    }

    pub(crate) fn sha256(&self) -> [u8; 32] {
        Sha256::digest(self.0.as_bytes()).into()
    }

    pub(crate) fn sha256_hex(&self) -> String {
        use std::fmt::Write as _;
        self.sha256()
            .iter()
            .fold(String::with_capacity(64), |mut encoded, byte| {
                write!(&mut encoded, "{byte:02x}").expect("writing to String cannot fail");
                encoded
            })
    }
}

impl std::fmt::Debug for Credential {
    fn fmt(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        formatter.write_str("Credential([REDACTED])")
    }
}

fn header_value<'a>(headers: &'a HeaderMap, name: &str) -> Option<&'a str> {
    headers
        .get(name)
        .and_then(|value| value.to_str().ok())
        .map(str::trim)
        .filter(|value| !value.is_empty())
}

fn trim_bearer(value: &str) -> &str {
    let trimmed = value.trim();
    if trimmed
        .get(..7)
        .is_some_and(|prefix| prefix.eq_ignore_ascii_case("bearer "))
    {
        trimmed.get(7..).unwrap_or_default().trim()
    } else {
        trimmed
    }
}

fn nonempty(value: impl AsRef<str>) -> Option<String> {
    let trimmed = value.as_ref().trim();
    (!trimmed.is_empty()).then(|| trimmed.to_owned())
}

pub(crate) fn is_gemini_path(path: &str) -> bool {
    path.starts_with("/v1beta/")
        || path.starts_with("/v1alpha/")
        || path.starts_with("/upload/v1/")
        || path.starts_with("/upload/v1beta/")
        || path.starts_with("/upload/v1alpha/")
        || path
            .strip_prefix("/v1/models/")
            .is_some_and(|model| !model.is_empty())
        || path == "/v1/files"
        || path.starts_with("/v1/files/")
        || path == "/v1/cachedContents"
        || path.starts_with("/v1/cachedContents/")
        || path == "/v1/tunedModels"
        || path.starts_with("/v1/tunedModels/")
}

#[cfg(test)]
pub(crate) fn is_gemini_stream_path(path: &str) -> bool {
    path.ends_with(":streamGenerateContent")
}

#[cfg(test)]
mod tests {
    use hyper::header::{AUTHORIZATION, HeaderValue};

    use super::*;

    #[test]
    fn extracts_credentials_in_go_precedence_order() {
        let mut headers = HeaderMap::new();
        headers.insert(AUTHORIZATION, HeaderValue::from_static("bEaReR  sk-auth "));
        headers.insert("x-api-key", HeaderValue::from_static("sk-header"));
        let credential = Credential::extract(
            &headers,
            "/v1beta/models/x:generateContent",
            Some("key=sk-query"),
        )
        .expect("credential");
        assert_eq!(credential.sha256_hex(), hex_sha256("sk-auth"));
        assert_eq!(format!("{credential:?}"), "Credential([REDACTED])");
    }

    #[test]
    fn accepts_query_key_only_for_gemini_paths() {
        let headers = HeaderMap::new();
        assert!(
            Credential::extract(&headers, "/v1/chat/completions", Some("key=secret")).is_none()
        );
        let credential = Credential::extract(
            &headers,
            "/v1beta/models/gemini:streamGenerateContent",
            Some("alt=sse&key=sk%2Dquery"),
        )
        .expect("credential");
        assert_eq!(credential.sha256_hex(), hex_sha256("sk-query"));
    }

    #[test]
    fn accepts_x_goog_api_key_only_for_gemini_paths() {
        let mut headers = HeaderMap::new();
        headers.insert(
            "x-goog-api-key",
            HeaderValue::from_static(" sk-gemini-cli "),
        );
        assert!(Credential::extract(&headers, "/v1/chat/completions", None).is_none());

        let credential = Credential::extract(
            &headers,
            "/v1beta/models/gemini:streamGenerateContent",
            Some("key=sk-query"),
        )
        .expect("Gemini CLI header credential");
        assert_eq!(credential.sha256_hex(), hex_sha256("sk-gemini-cli"));

        headers.insert("x-api-key", HeaderValue::from_static("sk-generic-header"));
        let credential = Credential::extract(
            &headers,
            "/v1beta/models/gemini:streamGenerateContent",
            Some("key=sk-query"),
        )
        .expect("generic header takes precedence");
        assert_eq!(credential.sha256_hex(), hex_sha256("sk-generic-header"));
    }

    #[test]
    fn gemini_path_taxonomy_matches_contract() {
        for path in [
            "/v1alpha/models/x:generateContent",
            "/upload/v1/files",
            "/v1/models/gemini",
            "/v1/files/one",
            "/v1/cachedContents",
            "/v1/tunedModels/x",
        ] {
            assert!(is_gemini_path(path), "{path}");
        }
        assert!(!is_gemini_path("/v1/models"));
        assert!(is_gemini_stream_path(
            "/v1beta/models/x:streamGenerateContent"
        ));
    }

    fn hex_sha256(value: &str) -> String {
        let digest: [u8; 32] = Sha256::digest(value.as_bytes()).into();
        digest.iter().map(|byte| format!("{byte:02x}")).collect()
    }
}
