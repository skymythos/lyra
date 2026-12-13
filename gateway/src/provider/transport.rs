//! Shared provider HTTP transport and deterministic request rewriting.
//!
//! The request body is captured once in [`ReplayableRequest`]. Every provider
//! attempt is then rebuilt from that immutable snapshot, so a fallback cannot
//! inherit headers, URI changes, or a consumed body from an earlier attempt.
//! Transport errors are deliberately not retried: after a request has entered
//! Hyper the provider may already have accepted and billed it.

#![allow(
    dead_code,
    reason = "the provider execution pipeline integrates this transport in a later module step"
)]

use std::collections::{BTreeMap, VecDeque};
use std::future::poll_fn;
use std::pin::Pin;
use std::task::{Context, Poll};
use std::time::Duration;

use bytes::Bytes;
use http_body_util::{BodyExt, Full};
use hyper::body::{Body, Frame, Incoming, SizeHint};
use hyper::header::{
    AUTHORIZATION, CONTENT_LENGTH, HOST, HeaderName, HeaderValue, TRANSFER_ENCODING,
};
use hyper::http::request::Parts;
use hyper::{HeaderMap, Method, Request, Response, StatusCode, Uri, Version};
use hyper_rustls::{HttpsConnector, HttpsConnectorBuilder};
use hyper_util::client::legacy::Client;
use hyper_util::client::legacy::connect::HttpConnector;
use hyper_util::rt::TokioExecutor;
use serde_json::Value;
use thiserror::Error;
use tokio::time::{Instant as TokioInstant, sleep};
use url::{Position, Url};

/// Maximum response prefix inspected when deciding whether the first SSE data
/// frame is an explicit provider error.
pub(crate) const MAX_FALLBACK_PREREAD_BYTES: usize = 64 << 10;

const X_API_KEY: HeaderName = HeaderName::from_static("x-api-key");
const X_GOOG_API_KEY: HeaderName = HeaderName::from_static("x-goog-api-key");
const X_APIGO_USER_ID: HeaderName = HeaderName::from_static("x-apigo-userid");
const X_REQUEST_ID: HeaderName = HeaderName::from_static("x-request-id");

pub(crate) const PROVIDER_REQUEST_ID_HEADERS: [&str; 5] = [
    "x-apigo-request-id",
    "x-backend-request-id",
    "x-upstream-request-id",
    "x-request-id",
    "request-id",
];

type ProviderConnector = HttpsConnector<HttpConnector>;

/// One cloneable Hyper client owns the HTTP/1.1 and HTTP/2 connection pools.
/// Cloning this value shares those pools; it does not create a new connector.
#[derive(Clone)]
pub(crate) struct SharedTransport {
    client: Client<ProviderConnector, Full<Bytes>>,
}

impl SharedTransport {
    /// Builds a provider transport using native trust roots and rustls.
    pub(crate) fn new() -> Result<Self, TransportInitError> {
        let connector = HttpsConnectorBuilder::new()
            .with_native_roots()
            .map_err(TransportInitError::NativeRoots)?
            .https_or_http()
            .enable_all_versions()
            .build();
        let client = Client::builder(TokioExecutor::new()).build(connector);
        Ok(Self { client })
    }

    /// Sends one already-rewritten attempt. A returned error is ambiguous and
    /// must be surfaced without trying another model.
    pub(crate) async fn send(
        &self,
        request: Request<Full<Bytes>>,
    ) -> Result<Response<Incoming>, hyper_util::client::legacy::Error> {
        self.client.request(request).await
    }
}

#[derive(Debug, Error)]
pub(crate) enum TransportInitError {
    #[error("load native TLS roots: {0}")]
    NativeRoots(std::io::Error),
}

/// Provider authentication and rewrite dialect for one attempt.
#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub(crate) enum ProviderProtocol {
    OpenAi,
    Anthropic,
    Gemini,
    TypeSafe,
}

impl ProviderProtocol {
    /// Converts the stable Gateway protocol name into the provider auth
    /// dialect. The path fallback keeps direct callers compatible with Gemini
    /// endpoints that predate the explicit protocol field.
    pub(crate) fn classify(api_protocol: &str, request_path: &str) -> Self {
        if api_protocol == "typesafe_systemone" {
            Self::TypeSafe
        } else if api_protocol == "anthropic_messages" {
            Self::Anthropic
        } else if api_protocol.starts_with("gemini_") || is_gemini_path(request_path) {
            Self::Gemini
        } else {
            Self::OpenAi
        }
    }
}

/// Immutable provider facts applied independently to every upstream attempt.
#[derive(Clone, Copy)]
pub(crate) struct ProviderTarget<'a> {
    pub(crate) base_url: &'a str,
    pub(crate) credential: &'a str,
    pub(crate) user_id: &'a str,
    pub(crate) protocol: ProviderProtocol,
    pub(crate) request_id: Option<&'a str>,
}

/// An inbound request whose body and metadata can be reproduced byte-for-byte.
#[derive(Clone)]
pub(crate) struct ReplayableRequest {
    method: Method,
    uri: Uri,
    version: Version,
    headers: HeaderMap,
    body: Bytes,
}

impl ReplayableRequest {
    /// Captures an arbitrary request body before the first provider attempt.
    /// The caller should enforce its normal inbound request-size policy.
    pub(crate) async fn capture<B>(request: Request<B>) -> Result<Self, B::Error>
    where
        B: Body<Data = Bytes> + Unpin,
    {
        let (parts, body) = request.into_parts();
        let body = body.collect().await?.to_bytes();
        Ok(Self::from_parts(parts, body))
    }

    /// Captures already-buffered request bytes without another copy.
    pub(crate) fn from_parts(parts: Parts, body: Bytes) -> Self {
        Self {
            method: parts.method,
            uri: parts.uri,
            version: parts.version,
            headers: parts.headers,
            body,
        }
    }

    /// Returns the original request body snapshot.
    pub(crate) fn body(&self) -> &Bytes {
        &self.body
    }

    pub(crate) fn headers(&self) -> &HeaderMap {
        &self.headers
    }

    /// Only known Messages client markers may accompany a portable request.
    pub(crate) fn supports_text_conversion(&self) -> bool {
        let messages = self.uri.path() == "/v1/messages";
        self.method == Method::POST
            && self
                .uri
                .query()
                .is_none_or(|q| messages && q == "beta=true")
            && self.headers.get_all("anthropic-beta").iter().all(|v| {
                messages
                    && v.to_str().is_ok_and(|raw| {
                        raw.split(',').all(|s| {
                            matches!(
                                s.trim(),
                                "claude-code-20250219"
                                    | "interleaved-thinking-2025-05-14"
                                    | "effort-2025-11-24"
                            )
                        })
                    })
            })
            && ["openai-beta", "openai-organization", "openai-project"]
                .iter()
                .all(|name| !self.headers.contains_key(*name))
            && self
                .headers
                .get_all("anthropic-version")
                .iter()
                .all(|value| value.as_bytes() == b"2023-06-01")
            && self
                .headers
                .get_all("content-encoding")
                .iter()
                .all(|value| value.as_bytes().eq_ignore_ascii_case(b"identity"))
    }

    /// Rebuild a converted JSON request with a closed upstream header set.
    /// Authentication and the target host are applied by `attempt`; inbound
    /// cookies, query credentials, beta flags, and vendor headers never cross
    /// the protocol boundary.
    pub(crate) fn converted(
        &self,
        path: &'static str,
        body: Bytes,
        protocol: ProviderProtocol,
    ) -> Result<Self, RewriteError> {
        let mut converted = Self {
            method: Method::POST,
            uri: path.parse()?,
            version: self.version,
            headers: HeaderMap::new(),
            body: Bytes::new(),
        };
        converted
            .headers
            .insert("content-type", HeaderValue::from_static("application/json"));
        converted
            .headers
            .insert("accept", HeaderValue::from_static("application/json"));
        converted
            .headers
            .insert("accept-encoding", HeaderValue::from_static("identity"));
        if protocol == ProviderProtocol::Anthropic {
            converted
                .headers
                .insert("anthropic-version", HeaderValue::from_static("2023-06-01"));
        }
        converted.replace_body(body);
        Ok(converted)
    }

    /// Replaces the captured payload before the first attempt and keeps its
    /// framing headers consistent (used for OpenAI stream usage hints).
    pub(crate) fn replace_body(&mut self, body: Bytes) {
        self.body = body;
        self.headers.remove(TRANSFER_ENCODING);
        self.headers.insert(
            CONTENT_LENGTH,
            HeaderValue::from_str(&self.body.len().to_string())
                .expect("a decimal usize is always a valid header value"),
        );
    }

    /// Builds an isolated provider attempt.
    ///
    /// `model` is `None` for the primary attempt. A fallback model rewrites the
    /// Gemini model path or the top-level JSON `model` field. No attempt ever
    /// mutates this replayable source.
    pub(crate) fn attempt(
        &self,
        target: ProviderTarget<'_>,
        model: Option<&str>,
    ) -> Result<Request<Full<Bytes>>, RewriteError> {
        if target.protocol == ProviderProtocol::TypeSafe && self.uri.query().is_some() {
            return Err(RewriteError::UnsupportedTypeSafeQuery);
        }
        let mut uri = rewrite_uri(target.base_url, &self.uri)?;
        let mut body = self.body.clone();
        let mut headers = self.headers.clone();

        strip_client_credentials(&mut headers);
        if target.protocol == ProviderProtocol::TypeSafe {
            for name in [
                "openai-beta",
                "openai-organization",
                "openai-project",
                "anthropic-version",
                "anthropic-beta",
            ] {
                headers.remove(name);
            }
        }
        if let Some(user_id) = nonempty_header_value(target.user_id)? {
            headers.insert(&X_APIGO_USER_ID, user_id);
        }
        apply_provider_auth(&mut uri, &mut headers, target.protocol, target.credential)?;

        if let Some(model) = model {
            if target.protocol == ProviderProtocol::Gemini || is_gemini_path(self.uri.path()) {
                uri = rewrite_gemini_model(uri, model)?;
            } else if !body.is_empty() {
                body = rewrite_json_model(&body, model)?;
                headers.remove(TRANSFER_ENCODING);
                headers.insert(
                    CONTENT_LENGTH,
                    HeaderValue::from_str(&body.len().to_string())
                        .expect("a decimal usize is always a valid header value"),
                );
            }
        }

        match self.version {
            // HTTP/2 and HTTP/3 carry the authority in the `:authority`
            // pseudo-header. An explicit host header on those versions is
            // rejected by strict upstream edges (observed: api.kimi.com
            // answers 400), so only HTTP/1.x requests get the rewritten host.
            Version::HTTP_2 | Version::HTTP_3 => {
                headers.remove(HOST);
            }
            _ => {
                let authority = uri
                    .authority()
                    .ok_or(RewriteError::MissingBaseAuthority)?
                    .as_str();
                headers.insert(HOST, HeaderValue::from_str(authority)?);
            }
        }
        if let Some(request_id) = target
            .request_id
            .and_then(|id| HeaderValue::from_str(id).ok())
        {
            headers.insert(X_REQUEST_ID, request_id);
        }

        let mut request = Request::new(Full::new(body));
        *request.method_mut() = self.method.clone();
        *request.uri_mut() = uri;
        *request.version_mut() = self.version;
        *request.headers_mut() = headers;
        Ok(request)
    }
}

#[derive(Debug, Error)]
pub(crate) enum RewriteError {
    #[error("invalid upstream base URL: {0}")]
    InvalidBaseUrl(#[from] url::ParseError),
    #[error("upstream base URL must use http or https")]
    UnsupportedBaseScheme,
    #[error("upstream base URL must contain an authority")]
    MissingBaseAuthority,
    #[error("build upstream URI: {0}")]
    InvalidUri(#[from] hyper::http::Error),
    #[error("invalid upstream URI component: {0}")]
    InvalidUriComponent(#[from] hyper::http::uri::InvalidUri),
    #[error("invalid provider header: {0}")]
    InvalidHeader(#[from] hyper::header::InvalidHeaderValue),
    #[error("cannot rewrite Gemini model path {path:?}")]
    MissingGeminiModel { path: String },
    #[error("decode fallback request body: {0}")]
    InvalidJsonBody(#[from] serde_json::Error),
    #[error("fallback request body must be a JSON object")]
    JsonBodyNotObject,
    #[error("TypeSafe System One does not accept query parameters")]
    UnsupportedTypeSafeQuery,
    #[error("TypeSafe System One requires a provider credential")]
    MissingTypeSafeCredential,
}

fn strip_client_credentials(headers: &mut HeaderMap) {
    for name in PROVIDER_REQUEST_ID_HEADERS {
        headers.remove(name);
    }
    headers.remove(AUTHORIZATION);
    headers.remove(&X_API_KEY);
    headers.remove(&X_GOOG_API_KEY);
    headers.remove(&X_APIGO_USER_ID);
    headers.remove("x-platform-authorization");
    headers.remove("x-tidemind-quota-retry-managed");
    headers.remove("x-tidemind-quota-retry-terminal");
    let internal_headers: Vec<_> = headers
        .keys()
        .filter(|name| {
            name.as_str().starts_with("x-gateway-")
                || name.as_str().starts_with("x-lyra-")
                || name.as_str().starts_with("x-upstream-")
                || name.as_str().starts_with("x-tidemind-relay-")
        })
        .cloned()
        .collect();
    for name in internal_headers {
        headers.remove(name);
    }
}

fn nonempty_header_value(value: &str) -> Result<Option<HeaderValue>, RewriteError> {
    let value = value.trim();
    if value.is_empty() {
        Ok(None)
    } else {
        HeaderValue::from_str(value)
            .map(Some)
            .map_err(RewriteError::InvalidHeader)
    }
}

fn apply_provider_auth(
    uri: &mut Uri,
    headers: &mut HeaderMap,
    protocol: ProviderProtocol,
    credential: &str,
) -> Result<(), RewriteError> {
    let credential = credential.trim();
    if credential.is_empty() {
        return if protocol == ProviderProtocol::TypeSafe {
            Err(RewriteError::MissingTypeSafeCredential)
        } else {
            Ok(())
        };
    }
    let credential = if credential
        .get(..7)
        .is_some_and(|prefix| prefix.eq_ignore_ascii_case("bearer "))
    {
        credential.get(7..).unwrap_or_default().trim()
    } else {
        credential
    };
    if protocol == ProviderProtocol::TypeSafe
        && (credential.is_empty() || credential.eq_ignore_ascii_case("bearer"))
    {
        return Err(RewriteError::MissingTypeSafeCredential);
    }

    match protocol {
        ProviderProtocol::Anthropic => {
            headers.insert(&X_API_KEY, HeaderValue::from_str(credential)?);
        }
        ProviderProtocol::Gemini => {
            *uri = set_gemini_query(uri, credential)?;
        }
        ProviderProtocol::OpenAi | ProviderProtocol::TypeSafe => {
            let value = format!("Bearer {credential}");
            headers.insert(AUTHORIZATION, HeaderValue::from_str(&value)?);
        }
    }
    Ok(())
}

fn rewrite_uri(base_url: &str, original: &Uri) -> Result<Uri, RewriteError> {
    let base = Url::parse(base_url)?;
    if !matches!(base.scheme(), "http" | "https") {
        return Err(RewriteError::UnsupportedBaseScheme);
    }
    if base.host_str().is_none() {
        return Err(RewriteError::MissingBaseAuthority);
    }

    let authority = &base[Position::BeforeHost..Position::AfterPort];
    let path = join_path(base.path(), original.path());
    let path_and_query = match original.query() {
        Some(query) => format!("{path}?{query}"),
        None => path,
    };

    Ok(Uri::builder()
        .scheme(base.scheme())
        .authority(authority)
        .path_and_query(path_and_query)
        .build()?)
}

fn join_path(base_path: &str, request_path: &str) -> String {
    let base_path = base_path.trim_end_matches('/');
    let request_path = if request_path.is_empty() {
        "/"
    } else {
        request_path
    };
    if base_path.is_empty() {
        request_path.to_owned()
    } else if request_path == "/" {
        base_path.to_owned()
    } else {
        format!("{base_path}/{}", request_path.trim_start_matches('/'))
    }
}

fn set_gemini_query(uri: &Uri, credential: &str) -> Result<Uri, RewriteError> {
    let mut query: BTreeMap<String, Vec<String>> = BTreeMap::new();
    if let Some(raw_query) = uri.query() {
        for (key, value) in url::form_urlencoded::parse(raw_query.as_bytes()) {
            query
                .entry(key.into_owned())
                .or_default()
                .push(value.into_owned());
        }
    }
    query.insert("key".to_owned(), vec![credential.to_owned()]);
    if is_gemini_stream_path(uri.path()) {
        query.insert("alt".to_owned(), vec!["sse".to_owned()]);
    }

    let mut serializer = url::form_urlencoded::Serializer::new(String::new());
    for (key, values) in query {
        for value in values {
            serializer.append_pair(&key, &value);
        }
    }
    replace_path_and_query(uri, uri.path(), Some(&serializer.finish()))
}

fn rewrite_gemini_model(uri: Uri, model: &str) -> Result<Uri, RewriteError> {
    let path = uri.path();
    let marker = "/models/";
    let Some(marker_start) = path.find(marker) else {
        return Err(RewriteError::MissingGeminiModel {
            path: path.to_owned(),
        });
    };
    let model_start = marker_start + marker.len();
    let Some(colon_offset) = path[model_start..].find(':') else {
        return Err(RewriteError::MissingGeminiModel {
            path: path.to_owned(),
        });
    };
    let colon = model_start + colon_offset;
    let rewritten = format!("{}{model}{}", &path[..model_start], &path[colon..]);
    replace_path_and_query(&uri, &rewritten, uri.query())
}

fn replace_path_and_query(uri: &Uri, path: &str, query: Option<&str>) -> Result<Uri, RewriteError> {
    let path_and_query = match query {
        Some(query) if !query.is_empty() => format!("{path}?{query}"),
        _ => path.to_owned(),
    };
    Ok(Uri::builder()
        .scheme(
            uri.scheme()
                .cloned()
                .ok_or(RewriteError::UnsupportedBaseScheme)?,
        )
        .authority(
            uri.authority()
                .cloned()
                .ok_or(RewriteError::MissingBaseAuthority)?,
        )
        .path_and_query(path_and_query)
        .build()?)
}

fn rewrite_json_model(body: &[u8], model: &str) -> Result<Bytes, RewriteError> {
    let mut payload: Value = serde_json::from_slice(body)?;
    let object = payload
        .as_object_mut()
        .ok_or(RewriteError::JsonBodyNotObject)?;
    object.insert("model".to_owned(), Value::String(model.to_owned()));
    Ok(Bytes::from(serde_json::to_vec(&payload)?))
}

fn is_gemini_path(path: &str) -> bool {
    path.starts_with("/v1beta/")
        || path.starts_with("/v1alpha/")
        || path.starts_with("/upload/v1/")
        || path.starts_with("/upload/v1beta/")
        || path.starts_with("/upload/v1alpha/")
        || path
            .strip_prefix("/v1/models/")
            .is_some_and(|suffix| !suffix.is_empty())
        || path == "/v1/files"
        || path.starts_with("/v1/files/")
        || path == "/v1/cachedContents"
        || path.starts_with("/v1/cachedContents/")
        || path == "/v1/tunedModels"
        || path.starts_with("/v1/tunedModels/")
}

fn is_gemini_stream_path(path: &str) -> bool {
    path.ends_with(":streamGenerateContent")
}

/// All fallback decisions are explicit. In particular, a transport error is
/// never treated as a retryable model failure.
#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub(crate) enum AttemptSignal {
    HttpStatus(StatusCode),
    FirstSseData { explicit_error: bool },
    AmbiguousTransportError,
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub(crate) enum FallbackDecision {
    ReturnAttempt,
    RetryNextModel,
}

pub(crate) fn classify_fallback(signal: AttemptSignal) -> FallbackDecision {
    let retry = match signal {
        AttemptSignal::HttpStatus(status) => {
            matches!(status.as_u16(), 404 | 408 | 429) || status.is_server_error()
        }
        AttemptSignal::FirstSseData { explicit_error } => explicit_error,
        AttemptSignal::AmbiguousTransportError => false,
    };
    if retry {
        FallbackDecision::RetryNextModel
    } else {
        FallbackDecision::ReturnAttempt
    }
}

/// A body whose inspected prefix is yielded before polling the untouched
/// remainder. The resulting byte stream is identical to the upstream stream.
#[derive(Debug)]
pub(crate) struct ReplayBody<B> {
    prefix: Option<Bytes>,
    deferred: Option<Bytes>,
    trailers: VecDeque<HeaderMap>,
    inner: B,
}

impl<B> ReplayBody<B> {
    fn new(
        prefix: Bytes,
        deferred: Option<Bytes>,
        trailers: VecDeque<HeaderMap>,
        inner: B,
    ) -> Self {
        Self {
            prefix: (!prefix.is_empty()).then_some(prefix),
            deferred: deferred.filter(|bytes| !bytes.is_empty()),
            trailers,
            inner,
        }
    }
}

impl<B> Body for ReplayBody<B>
where
    B: Body<Data = Bytes> + Unpin,
{
    type Data = Bytes;
    type Error = B::Error;

    fn poll_frame(
        self: Pin<&mut Self>,
        context: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Self::Data>, Self::Error>>> {
        let this = self.get_mut();
        if let Some(prefix) = this.prefix.take() {
            return Poll::Ready(Some(Ok(Frame::data(prefix))));
        }
        if let Some(deferred) = this.deferred.take() {
            return Poll::Ready(Some(Ok(Frame::data(deferred))));
        }
        if let Some(trailers) = this.trailers.pop_front() {
            return Poll::Ready(Some(Ok(Frame::trailers(trailers))));
        }
        Pin::new(&mut this.inner).poll_frame(context)
    }

    fn is_end_stream(&self) -> bool {
        self.prefix.is_none()
            && self.deferred.is_none()
            && self.trailers.is_empty()
            && self.inner.is_end_stream()
    }

    fn size_hint(&self) -> SizeHint {
        let queued = self
            .prefix
            .as_ref()
            .map_or(0, |bytes| bytes.len() as u64)
            .saturating_add(self.deferred.as_ref().map_or(0, |bytes| bytes.len() as u64));
        let inner = self.inner.size_hint();
        let lower = queued.saturating_add(inner.lower());
        let mut hint = SizeHint::new();
        hint.set_lower(lower);
        if let Some(upper) = inner.upper().and_then(|upper| queued.checked_add(upper)) {
            hint.set_upper(upper);
        }
        hint
    }
}

/// Inspects no more than 64 KiB for the first complete SSE `data:` line and
/// returns a replay body that reproduces every consumed byte.
///
/// A body read error is an ambiguous transport failure. The caller must return
/// it and must not retry on a fallback model.
#[derive(Debug)]
pub(crate) enum SsePrereadError<E> {
    Upstream(E),
    IdleTimeout,
}

pub(crate) async fn inspect_first_sse_data<B>(
    mut body: B,
    idle_timeout: Duration,
) -> Result<(FallbackDecision, ReplayBody<B>), SsePrereadError<B::Error>>
where
    B: Body<Data = Bytes> + Unpin,
{
    let mut prefix = Vec::new();
    let mut deferred = None;
    let mut trailers = VecDeque::new();
    let mut decision = FallbackDecision::ReturnAttempt;
    let idle = sleep(idle_timeout);
    tokio::pin!(idle);

    while prefix.len() < MAX_FALLBACK_PREREAD_BYTES {
        let frame = tokio::select! {
            biased;
            frame = poll_fn(|context| Pin::new(&mut body).poll_frame(context)) => frame,
            () = &mut idle => return Err(SsePrereadError::IdleTimeout),
        };
        let Some(frame) = frame else {
            break;
        };
        let frame = frame.map_err(SsePrereadError::Upstream)?;
        match frame.into_data() {
            Ok(data) => {
                if !data.is_empty() {
                    idle.as_mut().reset(TokioInstant::now() + idle_timeout);
                }
                let remaining = MAX_FALLBACK_PREREAD_BYTES - prefix.len();
                let inspected = data.len().min(remaining);
                prefix.extend_from_slice(&data[..inspected]);
                if inspected < data.len() {
                    deferred = Some(data.slice(inspected..));
                }

                if let Some(explicit_error) = first_sse_data_is_error(&prefix) {
                    decision = classify_fallback(AttemptSignal::FirstSseData { explicit_error });
                    break;
                }
                if deferred.is_some() {
                    break;
                }
            }
            Err(frame) => {
                if let Ok(frame_trailers) = frame.into_trailers() {
                    trailers.push_back(frame_trailers);
                }
            }
        }
    }

    Ok((
        decision,
        ReplayBody::new(Bytes::from(prefix), deferred, trailers, body),
    ))
}

fn first_sse_data_is_error(prefix: &[u8]) -> Option<bool> {
    for line in prefix.split_inclusive(|byte| *byte == b'\n') {
        if !line.ends_with(b"\n") {
            return None;
        }
        let line = trim_ascii_bytes(line);
        let Some(payload) = line.strip_prefix(b"data:") else {
            continue;
        };
        return Some(stream_payload_is_error(trim_ascii_bytes(payload)));
    }
    None
}

/// A supplier retry requires a complete, bounded error response without any
/// usage or generated content. Every consumed frame is preserved for delivery
/// when a retry is unavailable; transport uncertainty never becomes zero usage.
pub(crate) async fn inspect_supply_rejection<B>(
    mut body: B,
    idle_timeout: Duration,
) -> Result<(bool, ReplayBody<B>), SsePrereadError<B::Error>>
where
    B: Body<Data = Bytes> + Unpin,
{
    let mut prefix = Vec::new();
    let mut deferred = None;
    let mut trailers = VecDeque::new();
    let mut complete = false;
    loop {
        let frame = tokio::time::timeout(idle_timeout, body.frame())
            .await
            .map_err(|_| SsePrereadError::IdleTimeout)?;
        let Some(frame) = frame else {
            complete = true;
            break;
        };
        let frame = frame.map_err(SsePrereadError::Upstream)?;
        match frame.into_data() {
            Ok(data) => {
                let remaining = MAX_FALLBACK_PREREAD_BYTES - prefix.len();
                let inspected = data.len().min(remaining);
                prefix.extend_from_slice(&data[..inspected]);
                if inspected < data.len() {
                    deferred = Some(data.slice(inspected..));
                    break;
                }
                if prefix.len() == MAX_FALLBACK_PREREAD_BYTES {
                    break;
                }
            }
            Err(frame) => {
                if let Ok(trailer) = frame.into_trailers() {
                    trailers.push_back(trailer);
                    // Arbitrary trailer streams must not bypass the prefix bound.
                    if trailers.len() >= 8 {
                        break;
                    }
                }
            }
        }
    }
    let safe = complete && explicit_supply_rejection(&prefix);
    Ok((
        safe,
        ReplayBody::new(Bytes::from(prefix), deferred, trailers, body),
    ))
}

/// A complete body proves a definite rejection only in the supported error
/// envelope. Unknown top-level fields may carry generated output or usage.
pub(crate) fn explicit_supply_rejection(bytes: &[u8]) -> bool {
    bytes.len() <= MAX_FALLBACK_PREREAD_BYTES
        && serde_json::from_slice::<Value>(bytes)
            .ok()
            .is_some_and(|value| {
                value.as_object().is_some_and(|fields| {
                    fields
                        .keys()
                        .all(|key| matches!(key.as_str(), "error" | "type" | "request_id" | "id"))
                }) && value.get("error").is_some_and(|error| !error.is_null())
                    && !has_usage_or_output(&value)
            })
}

fn has_usage_or_output(value: &Value) -> bool {
    match value {
        Value::Object(fields) => fields.iter().any(|(key, value)| {
            matches!(
                key.as_str(),
                "usage"
                    | "usageMetadata"
                    | "usage_metadata"
                    | "choices"
                    | "output"
                    | "candidates"
                    | "content"
                    | "completion"
                    | "delta"
            ) || has_usage_or_output(value)
        }),
        Value::Array(values) => values.iter().any(has_usage_or_output),
        _ => false,
    }
}

fn stream_payload_is_error(payload: &[u8]) -> bool {
    if payload.is_empty() || payload == b"[DONE]" {
        return false;
    }
    let Ok(frame) = serde_json::from_slice::<Value>(payload) else {
        return false;
    };
    let Some(frame) = frame.as_object() else {
        return false;
    };
    if frame.get("error").is_some_and(|error| !error.is_null()) {
        return true;
    }
    frame
        .get("type")
        .and_then(Value::as_str)
        .is_some_and(|kind| kind.trim().eq_ignore_ascii_case("error"))
}

fn trim_ascii_bytes(value: &[u8]) -> &[u8] {
    let start = value
        .iter()
        .position(|byte| !byte.is_ascii_whitespace())
        .unwrap_or(value.len());
    let end = value
        .iter()
        .rposition(|byte| !byte.is_ascii_whitespace())
        .map_or(start, |index| index + 1);
    &value[start..end]
}

#[cfg(test)]
mod tests {

    #[test]
    fn strips_untrusted_delegation_headers_before_provider_forwarding() {
        let mut headers = hyper::HeaderMap::new();
        headers.insert("x-gateway-delegation", "forged".parse().unwrap());
        headers.insert("x-gateway-provider-context", "forged".parse().unwrap());
        headers.insert("x-lyra-delegation", "forged".parse().unwrap());
        headers.insert("accept", "application/json".parse().unwrap());
        super::strip_client_credentials(&mut headers);
        assert!(!headers.contains_key("x-gateway-delegation"));
        assert!(!headers.contains_key("x-gateway-provider-context"));
        assert!(!headers.contains_key("x-lyra-delegation"));
        assert!(headers.contains_key("accept"));
    }
    use std::convert::Infallible;

    use super::*;
    use http_body_util::BodyExt;
    use tokio::{sync::mpsc, time};

    #[tokio::test]
    async fn supplier_rejection_preread_preserves_bytes_and_requires_complete_error_without_usage()
    {
        for (bytes, expected) in [
            (Bytes::from_static(br#"{"error":{"message":"busy"}}"#), true),
            (
                Bytes::from_static(br#"{"error":{"message":"busy"},"usage":{"input_tokens":1}}"#),
                false,
            ),
            (Bytes::from_static(br#"{"error":null}"#), false),
            (Bytes::from_static(br#"{"message":"busy"}"#), false),
            (
                Bytes::from_static(br#"{"error":{"message":"busy"},"output":[]}"#),
                false,
            ),
            (
                Bytes::from(vec![b'x'; MAX_FALLBACK_PREREAD_BYTES + 1024]),
                false,
            ),
        ] {
            let (retry, replay) =
                inspect_supply_rejection(Full::new(bytes.clone()), Duration::from_secs(1))
                    .await
                    .unwrap();
            assert_eq!(retry, expected);
            assert_eq!(replay.collect().await.unwrap().to_bytes(), bytes);
        }
    }

    fn replayable(uri: &str, body: &'static [u8]) -> ReplayableRequest {
        replayable_with_version(uri, body, Version::HTTP_11)
    }

    #[test]
    fn text_conversion_preserves_native_only_protocol_extensions() {
        let ordinary = replayable("/v1/responses", br#"{"model":"m","input":"hello"}"#);
        assert!(ordinary.supports_text_conversion());
        for (name, value) in [
            ("anthropic-beta", "future-feature"),
            ("openai-beta", "future-feature"),
            ("anthropic-version", "2099-01-01"),
            ("openai-organization", "org-example"),
            ("openai-project", "project-example"),
            ("content-encoding", "gzip"),
        ] {
            let mut request = ordinary.clone();
            request.headers.insert(
                HeaderName::from_static(name),
                HeaderValue::from_static(value),
            );
            assert!(!request.supports_text_conversion(), "{name}");
        }
        assert!(!replayable("/v1/responses?beta=true", b"{}").supports_text_conversion());
        let mut messages = replayable("/v1/messages?beta=true", b"{}");
        assert!(messages.supports_text_conversion());
        for (name, valid, invalid) in [
            ("content-encoding", "identity", "gzip"),
            ("anthropic-version", "2023-06-01", "2099-01-01"),
        ] {
            let mut duplicate = messages.clone();
            duplicate
                .headers
                .append(name, HeaderValue::from_static(valid));
            duplicate
                .headers
                .append(name, HeaderValue::from_static(invalid));
            assert!(!duplicate.supports_text_conversion());
        }
        messages.headers.insert(
            "anthropic-beta",
            HeaderValue::from_static(
                "claude-code-20250219,interleaved-thinking-2025-05-14,effort-2025-11-24",
            ),
        );
        assert!(messages.supports_text_conversion());
        messages
            .headers
            .append("anthropic-beta", HeaderValue::from_static("other-feature"));
        assert!(!messages.supports_text_conversion());
        assert!(!replayable("/v1/messages?beta=true&extra=1", b"{}").supports_text_conversion());
    }

    #[test]
    fn generated_content_or_unknown_error_fields_do_not_prove_safe_rejection() {
        for raw in [
            br#"{"error":{"message":"retry"},"content":[{"type":"text","text":"generated"}]}"#
                .as_slice(),
            br#"{"error":{"message":"retry"},"future_output":"generated"}"#.as_slice(),
            br#"{"error":{"message":"retry"},"usage":null}"#.as_slice(),
        ] {
            assert!(!explicit_supply_rejection(raw));
        }
        assert!(explicit_supply_rejection(
            br#"{"type":"error","error":{"message":"retry"}}"#
        ));
    }

    fn replayable_with_version(
        uri: &str,
        body: &'static [u8],
        version: Version,
    ) -> ReplayableRequest {
        let mut request = Request::builder()
            .method(Method::POST)
            .uri(uri)
            .header(AUTHORIZATION, "Bearer sk-apg-client")
            .header(&X_API_KEY, "sk-apg-client")
            .header("x-goog-api-key", "sk-gemini-cli-client")
            .header("x-upstream-authorization", "must-not-leak")
            .header("x-upstream-custom", "must-not-leak")
            .header("x-tidemind-relay-preview", "must-not-leak")
            .header(&X_APIGO_USER_ID, "client-forged-user")
            .header("x-platform-authorization", "Bearer platform-secret")
            .header("x-tidemind-quota-retry-managed", "1")
            .header("x-tidemind-quota-retry-terminal", "terminal")
            .body(())
            .expect("request");
        *request.version_mut() = version;
        let (parts, ()) = request.into_parts();
        ReplayableRequest::from_parts(parts, Bytes::from_static(body))
    }

    async fn request_body(request: Request<Full<Bytes>>) -> Bytes {
        request
            .into_body()
            .collect()
            .await
            .expect("infallible body")
            .to_bytes()
    }

    #[test]
    fn supply_attempts_leave_identity_to_the_provider() {
        let mut source = replayable("/v1/chat/completions", br#"{"model":"primary"}"#);
        for name in PROVIDER_REQUEST_ID_HEADERS {
            source
                .headers
                .append(name, HeaderValue::from_static("client"));
            source
                .headers
                .append(name, HeaderValue::from_static("duplicate"));
        }
        let target = ProviderTarget {
            base_url: "https://provider.example",
            credential: "provider",
            user_id: "user",
            protocol: ProviderProtocol::OpenAi,
            request_id: None,
        };
        for model in [None, Some("fallback")] {
            let request = source.attempt(target, model).expect("supply attempt");
            for name in PROVIDER_REQUEST_ID_HEADERS {
                assert!(!request.headers().contains_key(name));
                assert_eq!(source.headers.get_all(name).iter().count(), 2);
            }
        }
    }

    #[tokio::test]
    async fn rewrites_openai_target_auth_model_and_internal_headers() {
        let source = replayable(
            "/v1/chat/completions?region=us%2Deast&repeat=1&repeat=2",
            br#"{"model":"primary","messages":[]}"#,
        );
        let request = source
            .attempt(
                ProviderTarget {
                    base_url: "https://provider.example/root/",
                    credential: "provider-secret",
                    user_id: " trusted-user ",
                    protocol: ProviderProtocol::OpenAi,
                    request_id: Some("request-1"),
                },
                Some("fallback"),
            )
            .expect("rewrite");

        assert_eq!(
            request.uri(),
            "https://provider.example/root/v1/chat/completions?region=us%2Deast&repeat=1&repeat=2"
        );
        assert_eq!(request.headers()[HOST], "provider.example");
        assert_eq!(request.headers()[AUTHORIZATION], "Bearer provider-secret");
        assert_eq!(request.headers()[X_REQUEST_ID], "request-1");
        assert_eq!(request.headers()[X_APIGO_USER_ID], "trusted-user");
        assert!(!request.headers().contains_key(&X_API_KEY));
        assert!(!request.headers().contains_key("x-goog-api-key"));
        assert!(!request.headers().contains_key("x-platform-authorization"));
        assert!(!request.headers().contains_key("x-tidemind-relay-preview"));
        assert!(
            !request
                .headers()
                .contains_key("x-tidemind-quota-retry-managed")
        );
        assert!(
            !request
                .headers()
                .contains_key("x-tidemind-quota-retry-terminal")
        );
        assert!(
            request
                .headers()
                .keys()
                .all(|name| !name.as_str().starts_with("x-upstream-"))
        );
        assert_eq!(
            serde_json::from_slice::<Value>(&request_body(request).await).expect("JSON"),
            serde_json::json!({"model":"fallback","messages":[]})
        );
    }

    #[test]
    fn typesafe_uses_independent_bearer_target_and_systemone_path() {
        assert_eq!(
            ProviderProtocol::classify("typesafe_systemone", "/v1/systemone"),
            ProviderProtocol::TypeSafe
        );
        let mut source = replayable(
            "/v1/systemone",
            br#"{"model":"jev-latest","state":"ticket","questions":{}}"#,
        );
        source.headers.insert(
            "openai-organization",
            HeaderValue::from_static("client-org"),
        );
        source
            .headers
            .insert("anthropic-version", HeaderValue::from_static("2099-01-01"));
        let request = source
            .attempt(
                ProviderTarget {
                    base_url: "https://api.typesafe.ai",
                    credential: "Bearer typesafe-secret",
                    user_id: "",
                    protocol: ProviderProtocol::TypeSafe,
                    request_id: Some("decision-1"),
                },
                None,
            )
            .expect("TypeSafe request rewrite");
        assert_eq!(request.uri(), "https://api.typesafe.ai/v1/systemone");
        assert_eq!(request.headers()[AUTHORIZATION], "Bearer typesafe-secret");
        assert_eq!(request.headers()[X_REQUEST_ID], "decision-1");
        assert!(!request.headers().contains_key(&X_API_KEY));
        assert!(!request.headers().contains_key("openai-organization"));
        assert!(!request.headers().contains_key("anthropic-version"));
        assert!(
            replayable("/v1/systemone?stream=true", b"{}")
                .attempt(
                    ProviderTarget {
                        base_url: "https://api.typesafe.ai",
                        credential: "typesafe-secret",
                        user_id: "",
                        protocol: ProviderProtocol::TypeSafe,
                        request_id: Some("decision-1"),
                    },
                    None,
                )
                .is_err()
        );
        assert!(
            replayable("/v1/systemone", b"{}")
                .attempt(
                    ProviderTarget {
                        base_url: "https://api.typesafe.ai",
                        credential: "Bearer ",
                        user_id: "",
                        protocol: ProviderProtocol::TypeSafe,
                        request_id: Some("decision-1"),
                    },
                    None,
                )
                .is_err()
        );
    }

    #[test]
    fn http2_attempt_drops_explicit_host_header() {
        let request = replayable_with_version(
            "/v1/chat/completions",
            br#"{"model":"primary"}"#,
            Version::HTTP_2,
        )
        .attempt(
            ProviderTarget {
                base_url: "https://provider.example",
                credential: "provider-secret",
                user_id: "",
                protocol: ProviderProtocol::OpenAi,
                request_id: Some("request-h2"),
            },
            None,
        )
        .expect("rewrite");

        assert_eq!(request.version(), Version::HTTP_2);
        assert!(!request.headers().contains_key(HOST));
        assert_eq!(
            request.uri().authority().expect("authority").as_str(),
            "provider.example"
        );
    }

    #[test]
    fn anthropic_uses_api_key_without_bearer_prefix() {
        let request = replayable("/v1/messages", br#"{"model":"claude"}"#)
            .attempt(
                ProviderTarget {
                    base_url: "https://anthropic.example",
                    credential: "Bearer provider-secret",
                    user_id: "",
                    protocol: ProviderProtocol::Anthropic,
                    request_id: Some("request-2"),
                },
                None,
            )
            .expect("rewrite");

        assert_eq!(request.headers()[X_API_KEY], "provider-secret");
        assert!(!request.headers().contains_key(AUTHORIZATION));
        assert!(!request.headers().contains_key(&X_APIGO_USER_ID));
    }

    #[test]
    fn gemini_preserves_query_but_replaces_credentials_stream_mode_and_model() {
        let request = replayable(
            "/v1beta/models/gemini-primary:streamGenerateContent?z=last&key=client&alt=json",
            br#"{"contents":[]}"#,
        )
        .attempt(
            ProviderTarget {
                base_url: "https://[2001:db8::1]:9443/proxy/",
                credential: "provider secret",
                user_id: "user-3",
                protocol: ProviderProtocol::Gemini,
                request_id: Some("request-3"),
            },
            Some("gemini-fallback"),
        )
        .expect("rewrite");

        assert_eq!(
            request.uri(),
            "https://[2001:db8::1]:9443/proxy/v1beta/models/gemini-fallback:streamGenerateContent?alt=sse&key=provider+secret&z=last"
        );
        assert_eq!(request.headers()[HOST], "[2001:db8::1]:9443");
        assert!(!request.headers().contains_key(AUTHORIZATION));
        assert!(!request.headers().contains_key(&X_API_KEY));
        assert!(!request.headers().contains_key("x-goog-api-key"));
    }

    #[tokio::test]
    async fn replayed_attempts_are_independent_and_primary_body_is_exact() {
        let bytes = br#"{ "model" : "primary", "messages" : [] }"#;
        let source = replayable("/v1/chat/completions", bytes);
        let target = ProviderTarget {
            base_url: "http://127.0.0.1:8080/base",
            credential: "provider-secret",
            user_id: "user-id",
            protocol: ProviderProtocol::OpenAi,
            request_id: Some("same-id"),
        };
        let mut first = source.attempt(target, None).expect("first");
        first.headers_mut().insert(
            HeaderName::from_static("x-attempt"),
            HeaderValue::from_static("one"),
        );
        let second = source.attempt(target, None).expect("second");

        assert!(!second.headers().contains_key("x-attempt"));
        assert_eq!(request_body(first).await, Bytes::from_static(bytes));
        assert_eq!(request_body(second).await, Bytes::from_static(bytes));
        assert_eq!(source.body().as_ref(), &bytes[..]);
    }

    #[test]
    fn rejects_invalid_rewrite_inputs() {
        let source = replayable("/v1/chat/completions", b"[]");
        let target = ProviderTarget {
            base_url: "file:///tmp/provider",
            credential: "secret",
            user_id: "user-id",
            protocol: ProviderProtocol::OpenAi,
            request_id: Some("request"),
        };
        assert!(matches!(
            source.attempt(target, None),
            Err(RewriteError::UnsupportedBaseScheme)
        ));

        let target = ProviderTarget {
            base_url: "https://provider.example",
            ..target
        };
        assert!(matches!(
            source.attempt(target, Some("fallback")),
            Err(RewriteError::JsonBodyNotObject)
        ));
    }

    #[test]
    fn fallback_classifier_requires_an_explicit_safe_failure() {
        for status in [404, 408, 429, 500, 503] {
            assert_eq!(
                classify_fallback(AttemptSignal::HttpStatus(
                    StatusCode::from_u16(status).expect("status")
                )),
                FallbackDecision::RetryNextModel
            );
        }
        for status in [200, 400, 401, 403, 409] {
            assert_eq!(
                classify_fallback(AttemptSignal::HttpStatus(
                    StatusCode::from_u16(status).expect("status")
                )),
                FallbackDecision::ReturnAttempt
            );
        }
        assert_eq!(
            classify_fallback(AttemptSignal::AmbiguousTransportError),
            FallbackDecision::ReturnAttempt
        );
        assert_eq!(
            classify_fallback(AttemptSignal::FirstSseData {
                explicit_error: true
            }),
            FallbackDecision::RetryNextModel
        );
    }

    #[derive(Debug, Default)]
    struct ChunkBody {
        frames: VecDeque<Result<Frame<Bytes>, Infallible>>,
    }

    struct ChannelBody(mpsc::UnboundedReceiver<Bytes>);

    impl ChunkBody {
        fn from_chunks(chunks: impl IntoIterator<Item = Bytes>) -> Self {
            Self {
                frames: chunks
                    .into_iter()
                    .map(|chunk| Ok(Frame::data(chunk)))
                    .collect(),
            }
        }
    }

    impl Body for ChunkBody {
        type Data = Bytes;
        type Error = Infallible;

        fn poll_frame(
            mut self: Pin<&mut Self>,
            _context: &mut Context<'_>,
        ) -> Poll<Option<Result<Frame<Self::Data>, Self::Error>>> {
            Poll::Ready(self.frames.pop_front())
        }

        fn is_end_stream(&self) -> bool {
            self.frames.is_empty()
        }
    }

    impl Body for ChannelBody {
        type Data = Bytes;
        type Error = Infallible;

        fn poll_frame(
            mut self: Pin<&mut Self>,
            context: &mut Context<'_>,
        ) -> Poll<Option<Result<Frame<Self::Data>, Self::Error>>> {
            self.0
                .poll_recv(context)
                .map(|data| data.map(Frame::data).map(Ok))
        }
    }

    #[tokio::test(start_paused = true)]
    async fn preread_uses_a_resettable_idle_window_not_a_total_deadline() {
        let (sender, receiver) = mpsc::unbounded_channel();
        let preread = tokio::spawn(inspect_first_sse_data(
            ChannelBody(receiver),
            Duration::from_secs(10),
        ));
        tokio::task::yield_now().await;

        time::advance(Duration::from_secs(9)).await;
        sender
            .send(Bytes::from_static(b": keepalive\n\n"))
            .expect("preread remains connected before the idle deadline");
        tokio::task::yield_now().await;
        time::advance(Duration::from_secs(9)).await;
        sender
            .send(Bytes::from_static(b"data: {\"choices\":[]}\n\n"))
            .expect("nonempty data reset the idle deadline");
        drop(sender);

        let (decision, body) = preread.await.unwrap().unwrap();
        assert_eq!(decision, FallbackDecision::ReturnAttempt);
        assert_eq!(
            body.collect().await.unwrap().to_bytes(),
            Bytes::from_static(b": keepalive\n\ndata: {\"choices\":[]}\n\n")
        );
    }

    #[tokio::test]
    async fn preread_retries_only_first_explicit_sse_error_and_replays_exact_bytes() {
        let chunks = [
            Bytes::from_static(b": keepalive\n\n"),
            Bytes::from_static(b"data: {\"error\":{\"message\":\"no model\"}}\n\n"),
            Bytes::from_static(b"data: should-remain-unread\n\n"),
        ];
        let expected = chunks.concat();
        let (decision, body) =
            inspect_first_sse_data(ChunkBody::from_chunks(chunks), Duration::from_secs(1))
                .await
                .expect("infallible");
        assert_eq!(decision, FallbackDecision::RetryNextModel);
        assert_eq!(
            body.collect().await.expect("infallible").to_bytes(),
            expected
        );

        let chunks = [
            Bytes::from_static(b"data: {\"choices\":[]}\n\n"),
            Bytes::from_static(b"data: {\"type\":\"error\"}\n\n"),
        ];
        let (decision, _) =
            inspect_first_sse_data(ChunkBody::from_chunks(chunks), Duration::from_secs(1))
                .await
                .expect("infallible");
        assert_eq!(decision, FallbackDecision::ReturnAttempt);
    }

    #[tokio::test]
    async fn preread_is_capped_at_64k_and_still_replays_one_large_chunk() {
        let mut upstream = vec![b' '; MAX_FALLBACK_PREREAD_BYTES + 128];
        upstream.extend_from_slice(b"data: {\"type\":\"error\"}\n\n");
        let upstream = Bytes::from(upstream);
        let (decision, body) = inspect_first_sse_data(
            ChunkBody::from_chunks([upstream.clone()]),
            Duration::from_secs(1),
        )
        .await
        .expect("infallible");

        assert_eq!(decision, FallbackDecision::ReturnAttempt);
        assert_eq!(
            body.collect().await.expect("infallible").to_bytes(),
            upstream
        );
    }
}
