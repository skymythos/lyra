//! HTTP listeners, protocol negotiation and controlled shutdown.
//!
//! This module owns connection lifecycles and two fixed route groups, without
//! authentication, quota or provider knowledge. Cloneable handlers inject business
//! logic and create one Hyper service per connection without coupling the engine.

use std::convert::Infallible;
use std::error::Error;
use std::future::Future;
use std::net::SocketAddr;
use std::pin::Pin;
use std::sync::Arc;
use std::time::Duration;

use bytes::Bytes;
use http_body_util::combinators::UnsyncBoxBody;
use http_body_util::{BodyExt, Full};
use hyper::body::Incoming;
use hyper::service::service_fn;
use hyper::{Request, Response, StatusCode};
use hyper_util::rt::{TokioExecutor, TokioIo, TokioTimer};
use hyper_util::server::conn::auto;
use thiserror::Error;
use tokio::net::TcpListener;
use tokio::task::JoinSet;
use tokio::time::timeout;
use tokio_util::sync::CancellationToken;

use crate::drain::{ActivityGuard, DrainController};

/// Shared response body type for server and application handlers.
///
/// Applications map upstream streams to this type. The server does not buffer or
/// prefetch bodies, preserving SSE backpressure and lifecycle semantics.
pub type GatewayBody = UnsyncBoxBody<Bytes, Box<dyn Error + Send + Sync>>;

/// Output of a request handler. Expected application errors must be converted
/// to compatible HTTP JSON responses instead of being propagated to Hyper.
pub type HandlerFuture = Pin<Box<dyn Future<Output = Response<GatewayBody>> + Send + 'static>>;

/// A request handler reusable across connections.
pub type RequestHandler = Arc<dyn Fn(Request<Incoming>) -> HandlerFuture + Send + Sync + 'static>;

/// Remote TCP peer made available to the request pipeline for trusted-XFF
/// resolution. It contains no headers or credentials.
#[derive(Clone, Copy, Debug)]
pub struct PeerAddr(pub SocketAddr);

/// Listener configuration; `addr` accepts Go-style addresses such as `:8080`.
#[derive(Clone, Debug)]
pub struct ServerConfig {
    pub addr: String,
    pub read_header_timeout: Duration,
    pub shutdown_timeout: Duration,
}

impl ServerConfig {
    /// Go-compatible defaults for the proxy listener.
    #[must_use]
    pub fn proxy(addr: impl Into<String>, shutdown_timeout: Duration) -> Self {
        Self {
            addr: addr.into(),
            read_header_timeout: Duration::from_secs(10),
            shutdown_timeout,
        }
    }

    /// Go-compatible defaults for the separate metrics listener.
    #[must_use]
    pub fn metrics(addr: impl Into<String>, shutdown_timeout: Duration) -> Self {
        Self::proxy(addr, shutdown_timeout)
    }

    /// Normalize listener addresses; `:8080` binds all IPv4 interfaces.
    pub fn normalized_addr(&self) -> Result<SocketAddr, ServerError> {
        normalize_listen_addr(&self.addr)
    }
}

/// Server errors without request contents, credentials or upstream responses.
#[derive(Debug, Error)]
pub enum ServerError {
    #[error("监听地址不能为空")]
    EmptyAddress,
    #[error("无效监听地址 {address:?}: {source}")]
    InvalidAddress {
        address: String,
        #[source]
        source: std::net::AddrParseError,
    },
    #[error("绑定监听地址 {address} 失败: {source}")]
    Bind {
        address: SocketAddr,
        #[source]
        source: std::io::Error,
    },
    #[error("接受连接失败: {0}")]
    Accept(std::io::Error),
    #[error("服务任务异常: {0}")]
    TaskJoin(tokio::task::JoinError),
    #[error("服务关闭在 {timeout:?} 内未完成，已中止剩余连接")]
    ShutdownTimedOut { timeout: Duration },
}

/// Wrap an asynchronous closure as an injectable [`RequestHandler`].
pub fn handler<F, Fut>(function: F) -> RequestHandler
where
    F: Fn(Request<Incoming>) -> Fut + Send + Sync + 'static,
    Fut: Future<Output = Response<GatewayBody>> + Send + 'static,
{
    Arc::new(move |request| Box::pin(function(request)))
}

/// Wrap bytes in the shared gateway body type.
#[must_use]
pub fn full_body(bytes: impl Into<Bytes>) -> GatewayBody {
    Full::new(bytes.into())
        .map_err(|never: Infallible| -> Box<dyn Error + Send + Sync> { match never {} })
        .boxed_unsync()
}

/// Proxy routes handle health locally and never expose metrics.
#[must_use]
pub fn proxy_routes(application: RequestHandler, drain: DrainController) -> RequestHandler {
    handler(move |request| {
        let application = Arc::clone(&application);
        let drain = drain.clone();
        async move {
            match request.uri().path() {
                "/health" => health_response(),
                "/ready" => readiness_response(&drain),
                "/metrics" | "/metrics/" => not_found_response(),
                _ => {
                    let Some(activity) = drain.admit_request() else {
                        return unavailable_response();
                    };
                    let response = application(request).await;
                    let (parts, body) = response.into_parts();
                    let body = TrackedBody {
                        inner: body,
                        _activity: activity,
                    }
                    .boxed_unsync();
                    Response::from_parts(parts, body)
                }
            }
        }
    })
}

/// Internal model calls use the same drain accounting without public routes.
#[must_use]
pub fn internal_routes(application: RequestHandler, drain: DrainController) -> RequestHandler {
    handler(move |request| {
        let application = Arc::clone(&application);
        let drain = drain.clone();
        async move {
            let Some(activity) = drain.admit_request() else {
                return unavailable_response();
            };
            let response = application(request).await;
            let (parts, body) = response.into_parts();
            let body = TrackedBody {
                inner: body,
                _activity: activity,
            }
            .boxed_unsync();
            Response::from_parts(parts, body)
        }
    })
}

/// Separate metrics routes. The caller injects collection so this layer does
/// not own the global Prometheus registry.
#[must_use]
pub fn metrics_routes(metrics: RequestHandler, internal: RequestHandler) -> RequestHandler {
    handler(move |request| {
        let metrics = Arc::clone(&metrics);
        let internal = Arc::clone(&internal);
        async move {
            match request.uri().path() {
                "/health" => health_response(),
                "/metrics" => metrics(request).await,
                path if path.starts_with("/internal/drain") => internal(request).await,
                _ => not_found_response(),
            }
        }
    })
}

#[derive(Clone, Copy, Debug)]
pub enum ListenerKind {
    Proxy,
    Metrics,
    Internal,
}

/// Run a listener. Before returning, stop accepting and request graceful
/// shutdown of all accepted Hyper connections within the configured deadline.
pub async fn listen_and_serve(
    kind: ListenerKind,
    config: ServerConfig,
    request_handler: RequestHandler,
    shutdown: CancellationToken,
    planned_drain: Option<DrainController>,
) -> Result<(), ServerError> {
    let address = config.normalized_addr()?;
    let listener = TcpListener::bind(address)
        .await
        .map_err(|source| ServerError::Bind { address, source })?;
    if address.port() == 0 {
        let bound = listener
            .local_addr()
            .map_err(|source| ServerError::Bind { address, source })?;
        tracing::info!(listener = ?kind, bound_addr = %bound, "HTTP listener bound");
    }
    serve_listener(listener, config, request_handler, shutdown, planned_drain).await
}

/// Serve a bound listener so the runtime can obtain the actual port for
/// readiness probes and tests.
pub async fn serve_listener(
    listener: TcpListener,
    config: ServerConfig,
    request_handler: RequestHandler,
    shutdown: CancellationToken,
    planned_drain: Option<DrainController>,
) -> Result<(), ServerError> {
    let mut tasks = JoinSet::new();
    let connections_shutdown = CancellationToken::new();
    let builder = connection_builder(config.read_header_timeout);
    let mut accept_error = None;
    let planned_shutdown = planned_drain
        .as_ref()
        .map_or_else(CancellationToken::new, DrainController::quiesce_token);
    let mut planned = false;

    loop {
        tokio::select! {
            biased;
            _ = shutdown.cancelled() => break,
            _ = planned_shutdown.cancelled(), if planned_drain.is_some() => {
                planned = true;
                break;
            },
            accepted = listener.accept() => match accepted {
                Ok((stream, peer)) => {
                    if let Err(error) = stream.set_nodelay(true) {
                        tracing::debug!(%peer, %error, "无法为客户端连接启用 TCP_NODELAY");
                    }
                    let service_handler = Arc::clone(&request_handler);
                    let service = service_fn(move |mut request| {
                        request.extensions_mut().insert(PeerAddr(peer));
                        let request_handler = Arc::clone(&service_handler);
                        async move { Ok::<_, Infallible>((request_handler)(request).await) }
                    });
                    let connection = builder
                        .serve_connection_with_upgrades(TokioIo::new(stream), service)
                        .into_owned();
                    let task_shutdown = connections_shutdown.clone();
                    let external_shutdown = shutdown.clone();
                    let connection_activity = planned_drain
                        .as_ref()
                        .map(DrainController::track_connection);
                    tasks.spawn(async move {
                        let _connection_activity = connection_activity;
                        drive_connection(connection, external_shutdown, task_shutdown, peer).await;
                    });
                }
                Err(error) => {
                    accept_error = Some(error);
                    break;
                }
            },
            joined = tasks.join_next(), if !tasks.is_empty() => {
                if let Some(Err(error)) = joined {
                    tracing::error!(
                        target: "gateway.runtime.supervisor",
                        actor = "http_connection",
                        cancelled = error.is_cancelled(),
                        panic = error.is_panic(),
                        "HTTP connection task failed"
                    );
                }
            }
        }
    }

    // First stop protocol admission on each open connection. Hyper continues
    // servicing in-flight HTTP/1 requests and active HTTP/2 streams while the
    // connection future is still polled below.
    connections_shutdown.cancel();
    let drain_result = if planned {
        drain_connections_without_deadline(&mut tasks).await
    } else {
        drain_connections(&mut tasks, config.shutdown_timeout).await
    };

    if let Some(error) = accept_error {
        // Do not hide a listener failure behind an otherwise successful drain.
        drain_result?;
        return Err(ServerError::Accept(error));
    }
    drain_result
}

async fn drain_connections_without_deadline(tasks: &mut JoinSet<()>) -> Result<(), ServerError> {
    while let Some(result) = tasks.join_next().await {
        result.map_err(ServerError::TaskJoin)?;
    }
    Ok(())
}

async fn drive_connection<S>(
    connection: auto::UpgradeableConnection<
        'static,
        TokioIo<tokio::net::TcpStream>,
        S,
        TokioExecutor,
    >,
    external_shutdown: CancellationToken,
    connections_shutdown: CancellationToken,
    peer: SocketAddr,
) where
    S: hyper::service::Service<
            Request<Incoming>,
            Response = Response<GatewayBody>,
            Error = Infallible,
        > + Send
        + 'static,
    S::Future: Send + 'static,
{
    tokio::pin!(connection);
    tokio::select! {
        result = &mut connection => {
            if let Err(error) = result {
                tracing::debug!(%peer, %error, "HTTP 连接结束");
            }
        }
        _ = external_shutdown.cancelled() => {
            connection.as_mut().graceful_shutdown();
            if let Err(error) = connection.await {
                tracing::debug!(%peer, %error, "HTTP 连接优雅关闭失败");
            }
        }
        _ = connections_shutdown.cancelled() => {
            connection.as_mut().graceful_shutdown();
            if let Err(error) = connection.await {
                tracing::debug!(%peer, %error, "HTTP 连接优雅关闭失败");
            }
        }
    }
}

async fn drain_connections(
    tasks: &mut JoinSet<()>,
    shutdown_timeout: Duration,
) -> Result<(), ServerError> {
    let drain = async {
        while let Some(result) = tasks.join_next().await {
            result.map_err(ServerError::TaskJoin)?;
        }
        Ok(())
    };

    match timeout(shutdown_timeout, drain).await {
        Ok(result) => result,
        Err(_) => {
            tasks.abort_all();
            while tasks.join_next().await.is_some() {}
            Err(ServerError::ShutdownTimedOut {
                timeout: shutdown_timeout,
            })
        }
    }
}

fn connection_builder(read_header_timeout: Duration) -> auto::Builder<TokioExecutor> {
    let mut builder = auto::Builder::new(TokioExecutor::new());
    builder
        .http1()
        .timer(TokioTimer::new())
        .header_read_timeout(Some(read_header_timeout));
    builder
        .http2()
        .timer(TokioTimer::new())
        .max_concurrent_streams(Some(u32::MAX));
    builder
}

fn normalize_listen_addr(address: &str) -> Result<SocketAddr, ServerError> {
    let trimmed = address.trim();
    if trimmed.is_empty() {
        return Err(ServerError::EmptyAddress);
    }
    let normalized = if trimmed.starts_with(':') {
        format!("0.0.0.0{trimmed}")
    } else {
        trimmed.to_owned()
    };
    normalized
        .parse()
        .map_err(|source| ServerError::InvalidAddress {
            address: trimmed.to_owned(),
            source,
        })
}

fn health_response() -> Response<GatewayBody> {
    Response::builder()
        .status(StatusCode::OK)
        .header("content-type", "text/plain; charset=utf-8")
        .body(full_body(Bytes::from_static(b"ok")))
        .expect("fixed health response is valid")
}

fn readiness_response(drain: &DrainController) -> Response<GatewayBody> {
    if drain.is_ready() {
        health_response()
    } else {
        Response::builder()
            .status(StatusCode::SERVICE_UNAVAILABLE)
            .header("content-type", "text/plain; charset=utf-8")
            .body(full_body(Bytes::from_static(b"draining\n")))
            .expect("fixed readiness response is valid")
    }
}

fn unavailable_response() -> Response<GatewayBody> {
    Response::builder()
        .status(StatusCode::SERVICE_UNAVAILABLE)
        .header("content-type", "text/plain; charset=utf-8")
        .body(full_body(Bytes::from_static(b"gateway is quiescing\n")))
        .expect("fixed unavailable response is valid")
}

struct TrackedBody {
    inner: GatewayBody,
    _activity: ActivityGuard,
}

impl hyper::body::Body for TrackedBody {
    type Data = Bytes;
    type Error = Box<dyn Error + Send + Sync>;

    fn poll_frame(
        self: Pin<&mut Self>,
        context: &mut std::task::Context<'_>,
    ) -> std::task::Poll<Option<Result<hyper::body::Frame<Self::Data>, Self::Error>>> {
        let this = self.get_mut();
        Pin::new(&mut this.inner).poll_frame(context)
    }

    fn is_end_stream(&self) -> bool {
        self.inner.is_end_stream()
    }

    fn size_hint(&self) -> hyper::body::SizeHint {
        self.inner.size_hint()
    }
}

fn not_found_response() -> Response<GatewayBody> {
    Response::builder()
        .status(StatusCode::NOT_FOUND)
        .body(full_body(Bytes::from_static(b"404 page not found\n")))
        .expect("fixed not-found response is valid")
}

#[cfg(test)]
mod tests {
    use std::net::{IpAddr, Ipv4Addr};
    use std::sync::atomic::{AtomicUsize, Ordering};

    use futures_util::stream;
    use http_body_util::BodyExt;
    use hyper::client::conn::http1;
    use hyper_util::rt::TokioIo;

    use super::*;

    fn test_handler(status: StatusCode, body: &'static [u8]) -> RequestHandler {
        handler(move |_| async move {
            Response::builder()
                .status(status)
                .body(full_body(Bytes::from_static(body)))
                .expect("test response")
        })
    }

    async fn start(
        routes: RequestHandler,
    ) -> (
        SocketAddr,
        CancellationToken,
        tokio::task::JoinHandle<Result<(), ServerError>>,
    ) {
        let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0))
            .await
            .expect("bind loopback listener");
        let address = listener.local_addr().expect("read bound address");
        let shutdown = CancellationToken::new();
        let server_shutdown = shutdown.clone();
        let task = tokio::spawn(async move {
            serve_listener(
                listener,
                ServerConfig::proxy(":0", Duration::from_secs(1)),
                routes,
                server_shutdown,
                None,
            )
            .await
        });
        (address, shutdown, task)
    }

    async fn request(address: SocketAddr, path: &str) -> (StatusCode, Bytes) {
        request_result(address, path)
            .await
            .expect("request loopback server")
    }

    async fn request_result(
        address: SocketAddr,
        path: &str,
    ) -> Result<(StatusCode, Bytes), Box<dyn Error + Send + Sync>> {
        let stream = tokio::net::TcpStream::connect(address).await?;
        let (mut sender, connection) = http1::handshake(TokioIo::new(stream)).await?;
        let driver = tokio::spawn(async move {
            let _ = connection.await;
        });
        let response = sender
            .send_request(
                Request::builder()
                    .uri(path)
                    .body(http_body_util::Empty::<Bytes>::new())
                    .expect("request"),
            )
            .await?;
        let status = response.status();
        let body = response.into_body().collect().await?.to_bytes();
        driver.abort();
        Ok((status, body))
    }

    async fn request_h2c(address: SocketAddr, path: &str) -> (StatusCode, Bytes) {
        let stream = tokio::net::TcpStream::connect(address)
            .await
            .expect("connect loopback server");
        let (mut sender, connection) =
            hyper::client::conn::http2::handshake(TokioExecutor::new(), TokioIo::new(stream))
                .await
                .expect("HTTP/2 prior-knowledge handshake");
        let driver = tokio::spawn(async move {
            let _ = connection.await;
        });
        let response = sender
            .send_request(
                Request::builder()
                    .uri(path)
                    .body(http_body_util::Empty::<Bytes>::new())
                    .expect("request"),
            )
            .await
            .expect("request loopback server over h2c");
        let status = response.status();
        let body = response
            .into_body()
            .collect()
            .await
            .expect("read response")
            .to_bytes();
        driver.abort();
        (status, body)
    }

    #[test]
    fn normalizes_go_wildcard_address() {
        let address = normalize_listen_addr(":8080").expect("normalize address");
        assert_eq!(address.ip(), IpAddr::V4(Ipv4Addr::UNSPECIFIED));
        assert_eq!(address.port(), 8080);
    }

    #[tokio::test]
    async fn proxy_port_has_health_but_not_metrics() {
        let drain = DrainController::new();
        let (address, shutdown, task) = start(proxy_routes(
            test_handler(StatusCode::ACCEPTED, b"application"),
            drain,
        ))
        .await;

        let (status, body) = request(address, "/health").await;
        assert_eq!(status, StatusCode::OK);
        assert_eq!(body.as_ref(), b"ok");

        let (status, body) = request(address, "/metrics").await;
        assert_eq!(status, StatusCode::NOT_FOUND);
        assert_eq!(body.as_ref(), b"404 page not found\n");

        let (status, body) = request(address, "/v1/chat/completions").await;
        assert_eq!(status, StatusCode::ACCEPTED);
        assert_eq!(body.as_ref(), b"application");

        shutdown.cancel();
        task.await.expect("server task").expect("graceful shutdown");
    }

    #[tokio::test]
    async fn metrics_listener_only_exposes_its_own_endpoint() {
        let (address, shutdown, task) = start(metrics_routes(
            test_handler(StatusCode::OK, b"# HELP test"),
            test_handler(StatusCode::NOT_FOUND, b"internal"),
        ))
        .await;

        let (status, body) = request(address, "/metrics").await;
        assert_eq!(status, StatusCode::OK);
        assert_eq!(body.as_ref(), b"# HELP test");

        let (status, _) = request(address, "/v1/chat/completions").await;
        assert_eq!(status, StatusCode::NOT_FOUND);

        shutdown.cancel();
        task.await.expect("server task").expect("graceful shutdown");
    }

    #[tokio::test]
    async fn accepts_http2_cleartext_prior_knowledge() {
        let (address, shutdown, task) = start(proxy_routes(
            test_handler(StatusCode::OK, b"h2c"),
            DrainController::new(),
        ))
        .await;

        let (status, body) = request_h2c(address, "/health").await;
        assert_eq!(status, StatusCode::OK);
        assert_eq!(body.as_ref(), b"ok");

        shutdown.cancel();
        task.await.expect("server task").expect("graceful shutdown");
    }

    #[tokio::test]
    async fn detach_fails_readiness_but_continues_residual_requests() {
        let drain = DrainController::new();
        let (address, shutdown, task) = start(proxy_routes(
            test_handler(StatusCode::ACCEPTED, b"application"),
            drain.clone(),
        ))
        .await;

        let (status, _) = request(address, "/ready").await;
        assert_eq!(status, StatusCode::OK);
        assert_eq!(drain.begin_detach(), crate::drain::Transition::Started);
        let (status, _) = request(address, "/ready").await;
        assert_eq!(status, StatusCode::SERVICE_UNAVAILABLE);
        let (status, body) = request(address, "/v1/responses").await;
        assert_eq!(status, StatusCode::ACCEPTED);
        assert_eq!(body.as_ref(), b"application");

        shutdown.cancel();
        task.await.expect("server task").expect("graceful shutdown");
    }

    #[tokio::test]
    async fn planned_drain_never_aborts_an_active_response_at_shutdown_timeout() {
        let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0))
            .await
            .expect("bind loopback listener");
        let address = listener.local_addr().expect("read bound address");
        let drain = DrainController::new();
        let shutdown = CancellationToken::new();
        let routes = proxy_routes(
            handler(|_| async {
                let body = http_body_util::StreamBody::new(stream::pending::<
                    Result<hyper::body::Frame<Bytes>, Infallible>,
                >())
                .map_err(|never| -> Box<dyn Error + Send + Sync> { match never {} })
                .boxed_unsync();
                Response::builder()
                    .status(StatusCode::OK)
                    .body(body)
                    .expect("pending response")
            }),
            drain.clone(),
        );
        let server_drain = drain.clone();
        let server = tokio::spawn(async move {
            serve_listener(
                listener,
                ServerConfig::proxy(":0", Duration::from_millis(1)),
                routes,
                shutdown,
                Some(server_drain),
            )
            .await
        });

        let stream = tokio::net::TcpStream::connect(address)
            .await
            .expect("connect loopback server");
        let (mut sender, connection) = http1::handshake(TokioIo::new(stream))
            .await
            .expect("HTTP/1 handshake");
        let driver = tokio::spawn(async move {
            let _ = connection.await;
        });
        let response = sender
            .send_request(
                Request::builder()
                    .uri("/v1/responses")
                    .body(http_body_util::Empty::<Bytes>::new())
                    .expect("request"),
            )
            .await
            .expect("receive response headers");
        assert_eq!(drain.status(0).active_connections, 1);
        assert_eq!(drain.status(0).inflight_requests, 1);

        assert_eq!(drain.begin_detach(), crate::drain::Transition::Started);
        assert_eq!(drain.begin_quiesce(), crate::drain::Transition::Started);
        tokio::time::sleep(Duration::from_millis(20)).await;
        assert!(
            !server.is_finished(),
            "planned drain must ignore shutdown timeout"
        );

        drop(response);
        drop(sender);
        driver.abort();
        server
            .await
            .expect("server task")
            .expect("planned drain completes after the connection closes");
        assert_eq!(drain.status(0).state, "quiescent");
    }

    #[tokio::test]
    async fn connection_panic_does_not_stop_listener() {
        let calls = Arc::new(AtomicUsize::new(0));
        let routes = handler({
            let calls = Arc::clone(&calls);
            move |_| {
                let calls = Arc::clone(&calls);
                async move {
                    if calls.fetch_add(1, Ordering::SeqCst) == 0 {
                        panic!("injected connection handler panic");
                    }
                    Response::builder()
                        .status(StatusCode::OK)
                        .body(full_body(Bytes::from_static(b"still serving")))
                        .expect("test response")
                }
            }
        });
        let (address, shutdown, task) = start(routes).await;

        assert!(request_result(address, "/panic").await.is_err());
        let (status, body) = request(address, "/after-panic").await;
        assert_eq!(status, StatusCode::OK);
        assert_eq!(body.as_ref(), b"still serving");

        shutdown.cancel();
        task.await.expect("server task").expect("graceful shutdown");
    }
}
