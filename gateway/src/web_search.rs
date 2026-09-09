use std::{net::IpAddr, time::Duration};

use async_trait::async_trait;
use bytes::{Bytes, BytesMut};
use http_body_util::{BodyExt, Full};
use hyper::{
    Method, Request, Uri,
    body::Body,
    header::{AUTHORIZATION, CONTENT_TYPE, HeaderValue},
};
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value, json};
use thiserror::Error;
use url::Url;
use zeroize::Zeroizing;

use crate::{
    adapters::redis_identity::RedisIdentityStore, identity::IdentityStoreError,
    provider::transport::SharedTransport,
};

const MAX_QUERY_CHARS: usize = 500;
const MAX_RESULTS: usize = 5;
const MAX_RESPONSE_BYTES: usize = 2 << 20;
const MAX_TITLE_BYTES: usize = 512;
const MAX_SNIPPET_BYTES: usize = 8 << 10;
const MAX_SCENE_DETAIL_BYTES: usize = 8 << 10;

#[derive(Clone, Eq, PartialEq)]
pub(crate) struct SearchRequest {
    pub(crate) query: String,
}

#[derive(Clone, Eq, PartialEq, Serialize)]
pub(crate) struct SearchResult {
    pub(crate) title: String,
    pub(crate) url: String,
    pub(crate) excerpt: String,
}

#[derive(Clone, Eq, PartialEq, Serialize)]
pub(crate) struct SearchScene {
    #[serde(rename = "type")]
    pub(crate) kind: String,
    pub(crate) detail: String,
}

#[derive(Clone, PartialEq)]
pub(crate) struct SearchResponse {
    pub(crate) provider: ProviderKind,
    pub(crate) request_id: String,
    pub(crate) results: Vec<SearchResult>,
    pub(crate) scenes: Vec<SearchScene>,
    pub(crate) usage: Map<String, Value>,
}

pub(crate) struct SearchAttempt {
    pub(crate) provider: Option<ProviderKind>,
    pub(crate) attempted: bool,
    pub(crate) result: Result<SearchResponse, SearchError>,
}

#[derive(Clone, Copy, Debug, Deserialize, Eq, PartialEq)]
#[serde(rename_all = "snake_case")]
pub(crate) enum ProviderKind {
    Firecrawl,
    Exa,
    Perplexity,
    AliyunWebsearch,
}

#[derive(Clone, Copy, Debug, Deserialize, Eq, PartialEq)]
enum AliyunEngineType {
    Generic,
    LiteAdvanced,
}

impl AliyunEngineType {
    fn as_str(self) -> &'static str {
        match self {
            Self::Generic => "Generic",
            Self::LiteAdvanced => "LiteAdvanced",
        }
    }
}

impl ProviderKind {
    pub(crate) fn as_str(self) -> &'static str {
        match self {
            Self::Firecrawl => "firecrawl",
            Self::Exa => "exa",
            Self::Perplexity => "perplexity",
            Self::AliyunWebsearch => "aliyun_websearch",
        }
    }
}

#[derive(Clone, Copy, Debug, Error, Eq, PartialEq)]
pub(crate) enum SearchError {
    #[error("web search is not configured")]
    Unavailable,
    #[error("web search request is invalid")]
    InvalidRequest,
    #[error("web search provider failed")]
    Provider,
}

impl SearchError {
    pub(crate) fn code(self) -> &'static str {
        match self {
            Self::Unavailable => "unavailable",
            Self::InvalidRequest => "invalid_request",
            Self::Provider => "provider_error",
        }
    }
}

#[async_trait]
pub(crate) trait SearchBackend: Send + Sync {
    async fn available(&self) -> bool;
    async fn search(&self, request: SearchRequest) -> Result<SearchResponse, SearchError>;

    async fn search_attempt(&self, request: SearchRequest) -> SearchAttempt {
        let result = self.search(request).await;
        SearchAttempt {
            provider: result.as_ref().ok().map(|response| response.provider),
            attempted: true,
            result,
        }
    }
}

#[derive(Clone)]
pub(crate) struct RedisWebSearchBackend {
    redis: RedisIdentityStore,
    transport: SharedTransport,
}

impl RedisWebSearchBackend {
    pub(crate) fn new(redis: RedisIdentityStore, transport: SharedTransport) -> Self {
        Self { redis, transport }
    }

    async fn registry(&self) -> Result<Registry, SearchError> {
        let (_, raw) = self
            .redis
            .load_web_search_registry()
            .await
            .map_err(map_store_error)?
            .ok_or(SearchError::Unavailable)?;
        let raw = Zeroizing::new(raw);
        Registry::parse(raw.as_str())
    }

    async fn execute(
        &self,
        provider: &Provider,
        request: &SearchRequest,
    ) -> Result<SearchResponse, SearchError> {
        let endpoint = provider.endpoint()?;
        let body = provider.request_body(&request.query)?;
        let mut outbound = Request::builder()
            .method(Method::POST)
            .uri(endpoint)
            .header(CONTENT_TYPE, "application/json")
            .body(Full::new(Bytes::from(
                serde_json::to_vec(&body).map_err(|_| SearchError::InvalidRequest)?,
            )))
            .map_err(|_| SearchError::InvalidRequest)?;
        provider.authorize(outbound.headers_mut())?;
        let response = tokio::time::timeout(provider.timeout, self.transport.send(outbound))
            .await
            .map_err(|_| SearchError::Provider)?
            .map_err(|_| SearchError::Provider)?;
        let status = response.status();
        let body = collect_body(response.into_body()).await?;
        if !status.is_success() {
            return Err(SearchError::Provider);
        }
        provider.parse_response(&body)
    }
}

#[async_trait]
impl SearchBackend for RedisWebSearchBackend {
    async fn available(&self) -> bool {
        self.registry()
            .await
            .is_ok_and(|registry| registry.providers.iter().any(|provider| provider.enabled))
    }

    async fn search(&self, request: SearchRequest) -> Result<SearchResponse, SearchError> {
        self.search_attempt(request).await.result
    }

    async fn search_attempt(&self, request: SearchRequest) -> SearchAttempt {
        if request.query.trim().is_empty()
            || request.query != request.query.trim()
            || request.query.chars().count() > MAX_QUERY_CHARS
        {
            return SearchAttempt {
                provider: None,
                attempted: false,
                result: Err(SearchError::InvalidRequest),
            };
        }
        let registry = match self.registry().await {
            Ok(registry) => registry,
            Err(error) => {
                return SearchAttempt {
                    provider: None,
                    attempted: false,
                    result: Err(error),
                };
            }
        };
        let Some(provider) = registry.providers.iter().find(|provider| provider.enabled) else {
            return SearchAttempt {
                provider: None,
                attempted: false,
                result: Err(SearchError::Unavailable),
            };
        };
        if !provider.query_allowed(&request.query) {
            return SearchAttempt {
                provider: Some(provider.kind),
                attempted: false,
                result: Err(SearchError::InvalidRequest),
            };
        }
        SearchAttempt {
            provider: Some(provider.kind),
            attempted: true,
            result: self.execute(provider, &request).await,
        }
    }
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct ProviderWire {
    kind: ProviderKind,
    enabled: bool,
    base_url: String,
    api_key: String,
    timeout_ms: u64,
    priority: u32,
    #[serde(default, rename = "engine_type")]
    engine_type: Option<AliyunEngineType>,
}

struct Provider {
    kind: ProviderKind,
    enabled: bool,
    base_url: Url,
    api_key: Zeroizing<String>,
    timeout: Duration,
    aliyun_engine_type: Option<AliyunEngineType>,
}

struct Registry {
    providers: Vec<Provider>,
}

impl Registry {
    fn parse(raw: &str) -> Result<Self, SearchError> {
        let wires: Vec<ProviderWire> =
            serde_json::from_str(raw).map_err(|_| SearchError::Unavailable)?;
        if wires.is_empty() || wires.len() > 4 {
            return Err(SearchError::Unavailable);
        }
        let mut seen = Vec::with_capacity(wires.len());
        let mut providers = Vec::with_capacity(wires.len());
        let mut previous_priority = 0_u32;
        for wire in wires {
            if seen.contains(&wire.kind) {
                return Err(SearchError::Unavailable);
            }
            seen.push(wire.kind);
            let base_url =
                Url::parse(wire.base_url.trim()).map_err(|_| SearchError::Unavailable)?;
            if !provider_url_allowed(wire.kind, &base_url)
                || (wire.enabled && wire.api_key.trim().is_empty())
                || !(1_000..=60_000).contains(&wire.timeout_ms)
                || wire.priority <= previous_priority
            {
                return Err(SearchError::Unavailable);
            }
            let aliyun_engine_type = match (wire.kind, wire.engine_type) {
                (ProviderKind::AliyunWebsearch, Some(engine_type)) => Some(engine_type),
                (ProviderKind::AliyunWebsearch, None) => return Err(SearchError::Unavailable),
                (_, None) => None,
                (_, Some(_)) => return Err(SearchError::Unavailable),
            };
            previous_priority = wire.priority;
            providers.push(Provider {
                kind: wire.kind,
                enabled: wire.enabled,
                base_url,
                api_key: Zeroizing::new(wire.api_key),
                timeout: Duration::from_millis(wire.timeout_ms),
                aliyun_engine_type,
            });
        }
        Ok(Self { providers })
    }
}

impl Provider {
    fn endpoint(&self) -> Result<Uri, SearchError> {
        let mut url = self.base_url.clone();
        if !provider_url_allowed(self.kind, &url) {
            return Err(SearchError::Unavailable);
        }
        match self.kind {
            ProviderKind::Firecrawl => url.set_path("/v2/search"),
            ProviderKind::Exa | ProviderKind::Perplexity => url.set_path("/search"),
            ProviderKind::AliyunWebsearch => url.set_path("/search/unified"),
        }
        url.set_query(None);
        url.set_fragment(None);
        url.as_str().parse().map_err(|_| SearchError::Unavailable)
    }

    fn authorize(&self, headers: &mut hyper::HeaderMap) -> Result<(), SearchError> {
        let value = match self.kind {
            ProviderKind::Exa => {
                let value = HeaderValue::from_str(self.api_key.trim())
                    .map_err(|_| SearchError::Unavailable)?;
                headers.insert("x-api-key", value);
                return Ok(());
            }
            _ => HeaderValue::from_str(&format!("Bearer {}", self.api_key.trim()))
                .map_err(|_| SearchError::Unavailable)?,
        };
        headers.insert(AUTHORIZATION, value);
        Ok(())
    }

    fn request_body(&self, query: &str) -> Result<Value, SearchError> {
        Ok(match self.kind {
            ProviderKind::Firecrawl => json!({"query": query, "limit": MAX_RESULTS}),
            ProviderKind::Exa => json!({"query": query, "numResults": MAX_RESULTS}),
            ProviderKind::Perplexity => json!({"query": query, "max_results": MAX_RESULTS}),
            ProviderKind::AliyunWebsearch => {
                let engine_type = self.aliyun_engine_type.ok_or(SearchError::Unavailable)?;
                json!({
                    "query": query,
                    "engineType": engine_type.as_str(),
                    "contents": {
                        "mainText": true,
                        "markdownText": false,
                        "summary": false,
                        "rerankScore": engine_type == AliyunEngineType::LiteAdvanced
                    },
                    "advancedParams": {"numResults": MAX_RESULTS.to_string()}
                })
            }
        })
    }

    fn query_allowed(&self, query: &str) -> bool {
        if self.kind != ProviderKind::AliyunWebsearch {
            return true;
        }
        (1..=MAX_QUERY_CHARS).contains(&query.chars().count())
    }

    fn parse_response(&self, raw: &[u8]) -> Result<SearchResponse, SearchError> {
        let value: Value = serde_json::from_slice(raw).map_err(|_| SearchError::Provider)?;
        let (request_id, items, usage) = match self.kind {
            ProviderKind::Firecrawl => (
                text_at(&value, &["id"]),
                value.pointer("/data/web").and_then(Value::as_array),
                numeric_usage([("credits_used", value.get("creditsUsed"))]),
            ),
            ProviderKind::Exa => (
                text_at(&value, &["requestId"]),
                value.get("results").and_then(Value::as_array),
                object_usage("cost_dollars", value.get("costDollars")),
            ),
            ProviderKind::Perplexity => (
                text_at(&value, &["request_id"]),
                value.get("results").and_then(Value::as_array),
                Map::new(),
            ),
            ProviderKind::AliyunWebsearch => (
                text_at(&value, &["requestId"]),
                value.get("pageItems").and_then(Value::as_array),
                object_usage("costCredits", value.get("costCredits")),
            ),
        };
        let mut results = Vec::with_capacity(items.map_or(0, |items| items.len().min(MAX_RESULTS)));
        for item in items.into_iter().flatten().take(MAX_RESULTS) {
            let raw_url = match self.kind {
                ProviderKind::AliyunWebsearch => text_at(item, &["link"]),
                _ => text_at(item, &["url"]),
            };
            if !safe_public_result_url(&raw_url) {
                continue;
            }
            let title = bounded_text(text_at(item, &["title"]), MAX_TITLE_BYTES);
            let excerpt = match self.kind {
                ProviderKind::Firecrawl => text_at(item, &["description"]),
                ProviderKind::Exa => text_at(item, &["text"]),
                ProviderKind::Perplexity => text_at(item, &["snippet"]),
                ProviderKind::AliyunWebsearch => {
                    let summary = text_at(item, &["summary"]);
                    if summary.is_empty() {
                        let snippet = text_at(item, &["snippet"]);
                        if snippet.is_empty() {
                            text_at(item, &["mainText"])
                        } else {
                            snippet
                        }
                    } else {
                        summary
                    }
                }
            };
            results.push(SearchResult {
                title,
                url: raw_url,
                excerpt: bounded_text(excerpt, MAX_SNIPPET_BYTES),
            });
        }
        let scenes = if self.kind == ProviderKind::AliyunWebsearch {
            value
                .get("sceneItems")
                .and_then(Value::as_array)
                .into_iter()
                .flatten()
                .filter_map(|item| {
                    let kind = text_at(item, &["type"]);
                    let detail = bounded_text(text_at(item, &["detail"]), MAX_SCENE_DETAIL_BYTES);
                    (matches!(kind.as_str(), "weather" | "time" | "rili") && !detail.is_empty())
                        .then_some(SearchScene { kind, detail })
                })
                .take(MAX_RESULTS)
                .collect()
        } else {
            Vec::new()
        };
        if results.is_empty() && scenes.is_empty() {
            return Err(SearchError::Provider);
        }
        Ok(SearchResponse {
            provider: self.kind,
            request_id: bounded_text(request_id, 128),
            results,
            scenes,
            usage: sanitize_usage(usage, 0),
        })
    }
}

fn provider_url_allowed(kind: ProviderKind, url: &Url) -> bool {
    if url.scheme() != "https"
        || !url.username().is_empty()
        || url.password().is_some()
        || url.port().is_some()
        || url.query().is_some()
        || url.fragment().is_some()
    {
        return false;
    }
    let Some(host) = url.host_str().map(|host| host.to_ascii_lowercase()) else {
        return false;
    };
    match kind {
        ProviderKind::Firecrawl => host == "api.firecrawl.dev" && url.path() == "/",
        ProviderKind::Exa => host == "api.exa.ai" && url.path() == "/",
        ProviderKind::Perplexity => host == "api.perplexity.ai" && url.path() == "/",
        ProviderKind::AliyunWebsearch => host == "cloud-iqs.aliyuncs.com" && url.path() == "/",
    }
}

fn safe_public_result_url(raw: &str) -> bool {
    let Ok(url) = Url::parse(raw) else {
        return false;
    };
    if !matches!(url.scheme(), "http" | "https")
        || !url.username().is_empty()
        || url.password().is_some()
    {
        return false;
    }
    let Some(host) = url.host() else {
        return false;
    };
    match host {
        url::Host::Domain(domain) => {
            let domain = domain.to_ascii_lowercase();
            domain != "localhost" && !domain.ends_with(".localhost") && !domain.ends_with(".local")
        }
        url::Host::Ipv4(address) => public_ip(IpAddr::V4(address)),
        url::Host::Ipv6(address) => public_ip(IpAddr::V6(address)),
    }
}

fn public_ip(address: IpAddr) -> bool {
    match address {
        IpAddr::V4(address) => {
            !address.is_private()
                && !address.is_loopback()
                && !address.is_link_local()
                && !address.is_broadcast()
                && !address.is_unspecified()
        }
        IpAddr::V6(address) => {
            !address.is_loopback() && !address.is_unspecified() && !address.is_unique_local()
        }
    }
}

fn text_at(value: &Value, path: &[&str]) -> String {
    path.iter()
        .try_fold(value, |current, key| current.get(*key))
        .and_then(Value::as_str)
        .unwrap_or_default()
        .trim()
        .to_owned()
}

fn bounded_text(mut value: String, maximum: usize) -> String {
    if value.len() <= maximum {
        return value;
    }
    let mut end = maximum;
    while !value.is_char_boundary(end) {
        end -= 1;
    }
    value.truncate(end);
    value
}

fn numeric_usage<const N: usize>(items: [(&str, Option<&Value>); N]) -> Map<String, Value> {
    items
        .into_iter()
        .filter_map(|(key, value)| {
            value
                .filter(|value| value.is_number())
                .map(|value| (key.into(), value.clone()))
        })
        .collect()
}

fn object_usage(key: &str, value: Option<&Value>) -> Map<String, Value> {
    value
        .filter(|value| value.is_number() || value.is_object())
        .map(|value| Map::from_iter([(key.to_owned(), value.clone())]))
        .unwrap_or_default()
}

fn sanitize_usage(usage: Map<String, Value>, depth: usize) -> Map<String, Value> {
    if depth >= 8 {
        return Map::new();
    }
    usage
        .into_iter()
        .filter_map(|(key, value)| match value {
            Value::Number(_) => Some((key, value)),
            Value::Object(object) => {
                let object = sanitize_usage(object, depth + 1);
                (!object.is_empty()).then_some((key, Value::Object(object)))
            }
            _ => None,
        })
        .collect()
}

async fn collect_body<B>(body: B) -> Result<Bytes, SearchError>
where
    B: Body<Data = Bytes> + Unpin,
{
    let mut body = body;
    let mut output = BytesMut::new();
    while let Some(frame) = body.frame().await {
        let frame = frame.map_err(|_| SearchError::Provider)?;
        if let Ok(data) = frame.into_data() {
            if output.len().saturating_add(data.len()) > MAX_RESPONSE_BYTES {
                return Err(SearchError::Provider);
            }
            output.extend_from_slice(&data);
        }
    }
    Ok(output.freeze())
}

fn map_store_error(_: IdentityStoreError) -> SearchError {
    SearchError::Unavailable
}

#[cfg(test)]
mod tests {
    use super::*;

    fn provider(kind: ProviderKind, base_url: &str) -> Provider {
        Provider {
            kind,
            enabled: true,
            base_url: Url::parse(base_url).expect("test URL"),
            api_key: Zeroizing::new("secret".into()),
            timeout: Duration::from_secs(15),
            aliyun_engine_type: (kind == ProviderKind::AliyunWebsearch)
                .then_some(AliyunEngineType::Generic),
        }
    }

    #[test]
    fn registry_is_fixed_and_secret_safe() {
        let registry = Registry::parse(
            r#"[{"kind":"firecrawl","enabled":true,"base_url":"https://api.firecrawl.dev","api_key":"secret","timeout_ms":15000,"priority":1}]"#,
        )
        .expect("registry");
        assert_eq!(registry.providers.len(), 1);
        assert_eq!(registry.providers[0].kind, ProviderKind::Firecrawl);
        assert!(Registry::parse(
            r#"[{"kind":"firecrawl","enabled":true,"base_url":"https://evil.example","api_key":"secret","timeout_ms":15000,"priority":1}]"#
        )
        .is_err());
        assert!(Registry::parse(
            r#"[{"kind":"aliyun_websearch","enabled":true,"base_url":"https://cloud-iqs.aliyuncs.com","api_key":"secret","timeout_ms":15000,"priority":1}]"#,
        )
        .is_err());
        assert!(Registry::parse(
            r#"[{"kind":"aliyun_websearch","enabled":true,"base_url":"https://cloud-iqs.aliyuncs.com","api_key":"secret","timeout_ms":15000,"priority":1,"engine_type":"Deep"}]"#
        )
        .is_err());
        assert!(Registry::parse(
            r#"[{"kind":"exa","enabled":true,"base_url":"https://api.exa.ai","api_key":"secret","timeout_ms":15000,"priority":1,"engine_type":"Generic"}]"#
        )
        .is_err());
    }

    #[test]
    fn parses_all_provider_result_shapes_and_filters_private_urls() {
        let cases = [
            (
                provider(ProviderKind::Firecrawl, "https://api.firecrawl.dev"),
                br#"{"id":"fc-1","creditsUsed":2,"data":{"web":[{"title":"One","url":"https://example.com/1","description":"A"}]}}"#.as_slice(),
            ),
            (
                provider(ProviderKind::Exa, "https://api.exa.ai"),
                br#"{"requestId":"exa-1","costDollars":{"total":0.01},"results":[{"title":"Two","url":"https://example.com/2","text":"B"}]}"#.as_slice(),
            ),
            (
                provider(ProviderKind::Perplexity, "https://api.perplexity.ai"),
                br#"{"results":[{"title":"Three","url":"https://example.com/3","snippet":"C"}]}"#.as_slice(),
            ),
            (
                provider(ProviderKind::AliyunWebsearch, "https://cloud-iqs.aliyuncs.com"),
                br#"{"requestId":"ali-1","pageItems":[{"title":"Four","link":"https://example.com/4","summary":"D"},{"title":"Private","link":"http://127.0.0.1/secret","summary":"no"}],"sceneItems":[]}"#.as_slice(),
            ),
        ];
        for (provider, raw) in cases {
            let response = provider.parse_response(raw).expect("provider response");
            assert_eq!(response.results.len(), 1);
            assert!(response.results[0].url.starts_with("https://example.com/"));
        }
    }

    #[test]
    fn aliyun_uses_the_fixed_iqs_contract() {
        let valid = provider(
            ProviderKind::AliyunWebsearch,
            "https://cloud-iqs.aliyuncs.com",
        );
        assert_eq!(
            valid.endpoint().expect("IQS endpoint").to_string(),
            "https://cloud-iqs.aliyuncs.com/search/unified"
        );
        assert_eq!(
            valid.request_body("Alibaba").expect("IQS request"),
            json!({
                "query": "Alibaba",
                "engineType": "Generic",
                "contents": {
                    "mainText": true,
                    "markdownText": false,
                    "summary": false,
                    "rerankScore": false
                },
                "advancedParams": {"numResults": "5"}
            })
        );
        let lite = Provider {
            aliyun_engine_type: Some(AliyunEngineType::LiteAdvanced),
            ..provider(
                ProviderKind::AliyunWebsearch,
                "https://cloud-iqs.aliyuncs.com",
            )
        };
        let lite_request = lite.request_body("Alibaba").expect("lite IQS request");
        assert_eq!(lite_request["engineType"], "LiteAdvanced");
        assert_eq!(lite_request["contents"]["rerankScore"], true);
        let mut headers = hyper::HeaderMap::new();
        valid.authorize(&mut headers).expect("IQS authorization");
        assert_eq!(
            headers.get(AUTHORIZATION).expect("authorization"),
            "Bearer secret"
        );
        assert!(valid.query_allowed("A"));
        assert!(valid.query_allowed("阿里"));
        assert!(valid.query_allowed(&"a".repeat(500)));
        assert!(!valid.query_allowed(&"a".repeat(501)));
        let response = valid
            .parse_response(br#"{"requestId":"iqs-1","pageItems":[{"title":"One","link":"https://example.com/one","snippet":"snippet","summary":null,"mainText":"main"},{"title":"Two","link":"https://example.com/two","snippet":"","summary":null,"mainText":"fallback"}],"sceneItems":[{"type":"weather","detail":"Hangzhou: sunny"}],"costCredits":{"search":{"genericTextSearch":1},"valueAdded":{"summary":0,"advanced":0}}}"#)
            .expect("IQS response");
        assert_eq!(response.request_id, "iqs-1");
        assert_eq!(response.results[0].excerpt, "snippet");
        assert_eq!(response.results[1].excerpt, "fallback");
        assert_eq!(
            response.usage["costCredits"]["search"]["genericTextSearch"],
            1
        );
        assert_eq!(response.scenes[0].kind, "weather");
        assert_eq!(response.scenes[0].detail, "Hangzhou: sunny");
        let scene_only = valid
            .parse_response(br#"{"requestId":"iqs-2","pageItems":[],"sceneItems":[{"type":"time","detail":"10:00"}]}"#)
            .expect("IQS scene-only response");
        assert!(scene_only.results.is_empty());
        assert_eq!(scene_only.scenes.len(), 1);
        let invalid = provider(
            ProviderKind::AliyunWebsearch,
            "https://tenant.opensearch.aliyuncs.com",
        );
        assert!(invalid.endpoint().is_err());
    }

    #[test]
    fn result_url_policy_rejects_local_and_credentials() {
        assert!(safe_public_result_url("https://example.com/page"));
        assert!(!safe_public_result_url("http://127.0.0.1/page"));
        assert!(!safe_public_result_url(
            "https://user:pass@example.com/page"
        ));
        assert!(!safe_public_result_url("file:///etc/passwd"));
    }
}
