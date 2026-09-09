//! Shared, bounded HTTP transport for Gateway-to-Platform calls.

use std::time::Duration;

use bytes::{Bytes, BytesMut};
use http_body_util::{BodyExt, Full};
use hyper::{
    Method, Request, StatusCode, Uri,
    body::Incoming,
    header::{AUTHORIZATION, CONTENT_TYPE, HeaderName, HeaderValue},
};
use hyper_rustls::{HttpsConnector, HttpsConnectorBuilder};
use hyper_util::{
    client::legacy::{Client, connect::HttpConnector},
    rt::TokioExecutor,
};
use serde::Serialize;
use thiserror::Error;
use tokio::time::timeout;

const X_REQUEST_ID: HeaderName = HeaderName::from_static("x-request-id");

type PlatformConnector = HttpsConnector<HttpConnector>;
type HyperClient = Client<PlatformConnector, Full<Bytes>>;

/// A reusable connection-pooled client for Gateway-to-Platform POST calls.
#[derive(Clone)]
pub(crate) struct PlatformHttpClient {
    client: HyperClient,
    authorization: Option<HeaderValue>,
    request_timeout: Duration,
    max_response_bytes: usize,
}

#[derive(Debug)]
pub(crate) struct PlatformHttpResponse {
    pub(crate) status: StatusCode,
    pub(crate) body: Bytes,
}

#[derive(Debug, Error)]
pub(crate) enum PlatformHttpError {
    #[error("Platform HTTP client TLS configuration failed")]
    TlsConfiguration,
    #[error("Platform request URL is invalid")]
    InvalidUri,
    #[error("Platform request header is invalid")]
    InvalidHeader,
    #[error("Platform request JSON encoding failed")]
    JsonEncoding,
    #[error("Platform request construction failed")]
    RequestBuild,
    #[error("Platform request timed out")]
    Timeout,
    #[error("Platform request transport failed")]
    Transport,
    #[error("Platform response body read failed")]
    ResponseBody,
    #[error("Platform response exceeds configured size limit ({limit} bytes)")]
    ResponseTooLarge { limit: usize },
}

impl PlatformHttpClient {
    /// Builds a client that accepts both HTTP (for local Platform) and HTTPS.
    /// An empty token intentionally omits the authorization header, matching the
    /// Go Gateway's optional Platform bearer-token configuration.
    pub(crate) fn new(
        bearer_token: Option<&str>,
        request_timeout: Duration,
        max_response_bytes: usize,
    ) -> Result<Self, PlatformHttpError> {
        let connector = HttpsConnectorBuilder::new()
            .with_native_roots()
            .map_err(|_| PlatformHttpError::TlsConfiguration)?
            .https_or_http()
            .enable_http1()
            .enable_http2()
            .build();
        let client = Client::builder(TokioExecutor::new()).build(connector);

        let authorization = bearer_token
            .map(str::trim)
            .filter(|token| !token.is_empty())
            .map(|token| HeaderValue::from_str(&format!("Bearer {token}")))
            .transpose()
            .map_err(|_| PlatformHttpError::InvalidHeader)?;

        Ok(Self {
            client,
            authorization,
            request_timeout,
            max_response_bytes,
        })
    }

    /// Posts a JSON request and returns the Platform status unmodified,
    /// including non-2xx responses. Neither the bearer token nor either body is
    /// recorded in an error or log message by this adapter.
    pub(crate) async fn post_json<T: Serialize>(
        &self,
        url: &str,
        payload: &T,
        request_id: Option<&str>,
    ) -> Result<PlatformHttpResponse, PlatformHttpError> {
        let uri = url
            .parse::<Uri>()
            .map_err(|_| PlatformHttpError::InvalidUri)?;
        let payload = serde_json::to_vec(payload).map_err(|_| PlatformHttpError::JsonEncoding)?;
        let request = self.build_request(uri, payload, request_id, &[])?;

        timeout(self.request_timeout, self.send_and_collect(request))
            .await
            .map_err(|_| PlatformHttpError::Timeout)?
    }

    pub(crate) async fn post_json_with_headers<T: Serialize>(
        &self,
        url: &str,
        payload: &T,
        request_id: Option<&str>,
        headers: &[(&str, &str)],
    ) -> Result<PlatformHttpResponse, PlatformHttpError> {
        let uri = url
            .parse::<Uri>()
            .map_err(|_| PlatformHttpError::InvalidUri)?;
        let payload = serde_json::to_vec(payload).map_err(|_| PlatformHttpError::JsonEncoding)?;
        let request = self.build_request(uri, payload, request_id, headers)?;

        timeout(self.request_timeout, self.send_and_collect(request))
            .await
            .map_err(|_| PlatformHttpError::Timeout)?
    }

    fn build_request(
        &self,
        uri: Uri,
        payload: Vec<u8>,
        request_id: Option<&str>,
        headers: &[(&str, &str)],
    ) -> Result<Request<Full<Bytes>>, PlatformHttpError> {
        let mut builder = Request::builder()
            .method(Method::POST)
            .uri(uri)
            .header(CONTENT_TYPE, "application/json");
        if let Some(authorization) = &self.authorization {
            builder = builder.header(AUTHORIZATION, authorization);
        }
        if let Some(request_id) = request_id {
            let value =
                HeaderValue::from_str(request_id).map_err(|_| PlatformHttpError::InvalidHeader)?;
            builder = builder.header(X_REQUEST_ID, value);
        }
        for (name, value) in headers {
            let name = HeaderName::from_bytes(name.as_bytes())
                .map_err(|_| PlatformHttpError::InvalidHeader)?;
            let value =
                HeaderValue::from_str(value).map_err(|_| PlatformHttpError::InvalidHeader)?;
            builder = builder.header(name, value);
        }
        builder
            .body(Full::new(Bytes::from(payload)))
            .map_err(|_| PlatformHttpError::RequestBuild)
    }

    async fn send_and_collect(
        &self,
        request: Request<Full<Bytes>>,
    ) -> Result<PlatformHttpResponse, PlatformHttpError> {
        let response = self
            .client
            .request(request)
            .await
            .map_err(|_| PlatformHttpError::Transport)?;
        let status = response.status();
        let body = collect_bounded(response.into_body(), self.max_response_bytes).await?;
        Ok(PlatformHttpResponse { status, body })
    }
}

async fn collect_bounded(
    mut body: Incoming,
    max_response_bytes: usize,
) -> Result<Bytes, PlatformHttpError> {
    let mut collected = BytesMut::new();
    while let Some(frame) = body.frame().await {
        let frame = frame.map_err(|_| PlatformHttpError::ResponseBody)?;
        if let Ok(data) = frame.into_data() {
            let remaining = max_response_bytes.saturating_sub(collected.len());
            if data.len() > remaining {
                return Err(PlatformHttpError::ResponseTooLarge {
                    limit: max_response_bytes,
                });
            }
            collected.extend_from_slice(&data);
        }
    }
    Ok(collected.freeze())
}

#[cfg(test)]
mod tests {
    use std::{convert::Infallible, net::SocketAddr};

    use http_body_util::Full;
    use hyper::{Response, service::service_fn};
    use hyper_util::rt::TokioIo;
    use serde::Serialize;
    use tokio::{net::TcpListener, time::sleep};

    use super::*;

    #[derive(Serialize)]
    struct Payload {
        value: &'static str,
    }

    async fn listen() -> (TcpListener, SocketAddr) {
        let listener = TcpListener::bind("127.0.0.1:0")
            .await
            .expect("bind test server");
        let address = listener.local_addr().expect("test server address");
        (listener, address)
    }

    #[tokio::test]
    async fn posts_json_headers_and_preserves_non_success_status() {
        let (listener, address) = listen().await;
        let server = tokio::spawn(async move {
            let (stream, _) = listener.accept().await.expect("accept request");
            let service = service_fn(|request: Request<Incoming>| async move {
                assert_eq!(request.method(), Method::POST);
                assert_eq!(
                    request
                        .headers()
                        .get(CONTENT_TYPE)
                        .and_then(|value| value.to_str().ok()),
                    Some("application/json")
                );
                assert_eq!(
                    request
                        .headers()
                        .get(AUTHORIZATION)
                        .and_then(|value| value.to_str().ok()),
                    Some("Bearer gateway-token")
                );
                assert_eq!(
                    request
                        .headers()
                        .get(X_REQUEST_ID)
                        .and_then(|value| value.to_str().ok()),
                    Some("gateway-request-id")
                );
                let body = request
                    .into_body()
                    .collect()
                    .await
                    .expect("read request body")
                    .to_bytes();
                assert_eq!(body.as_ref(), br#"{"value":"test"}"#);
                Ok::<_, Infallible>(
                    Response::builder()
                        .status(StatusCode::TOO_MANY_REQUESTS)
                        .body(Full::new(Bytes::from_static(b"retry later")))
                        .expect("build response"),
                )
            });
            hyper::server::conn::http1::Builder::new()
                .serve_connection(TokioIo::new(stream), service)
                .await
                .expect("serve request");
        });

        let client = PlatformHttpClient::new(Some(" gateway-token "), Duration::from_secs(1), 1024)
            .expect("build client");
        let response = client
            .post_json(
                &format!("http://{address}/inner/api/v1/gateway/usage/report"),
                &Payload { value: "test" },
                Some("gateway-request-id"),
            )
            .await
            .expect("non-2xx is a valid transport response");

        assert_eq!(response.status, StatusCode::TOO_MANY_REQUESTS);
        assert_eq!(response.body.as_ref(), b"retry later");
        // The pooled client keeps this successful HTTP/1.1 connection alive.
        // The test server is no longer needed once the complete response is asserted.
        server.abort();
    }

    #[tokio::test]
    async fn times_out_each_call() {
        let (listener, address) = listen().await;
        let server = tokio::spawn(async move {
            let (stream, _) = listener.accept().await.expect("accept request");
            sleep(Duration::from_millis(200)).await;
            drop(stream);
        });

        let client =
            PlatformHttpClient::new(None, Duration::from_millis(20), 1024).expect("build client");
        let error = client
            .post_json(
                &format!("http://{address}/slow"),
                &Payload { value: "test" },
                None,
            )
            .await
            .expect_err("request must time out");

        assert!(matches!(error, PlatformHttpError::Timeout));
        server.await.expect("server task");
    }

    #[tokio::test]
    async fn rejects_response_larger_than_configured_bound() {
        let (listener, address) = listen().await;
        let server = tokio::spawn(async move {
            let (stream, _) = listener.accept().await.expect("accept request");
            let service = service_fn(|_: Request<Incoming>| async move {
                Ok::<_, Infallible>(Response::new(Full::new(Bytes::from_static(b"six-bytes"))))
            });
            hyper::server::conn::http1::Builder::new()
                .serve_connection(TokioIo::new(stream), service)
                .await
                .expect("serve request");
        });

        let client =
            PlatformHttpClient::new(None, Duration::from_secs(1), 3).expect("build client");
        let error = client
            .post_json(
                &format!("http://{address}/large"),
                &Payload { value: "test" },
                None,
            )
            .await
            .expect_err("response bound must be enforced");

        assert!(matches!(
            error,
            PlatformHttpError::ResponseTooLarge { limit: 3 }
        ));
        server.abort();
    }
}
