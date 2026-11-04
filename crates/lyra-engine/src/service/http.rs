//! Explicitly configure the same header budget as Go and drain connections and background executions together.
use crate::{
    adapters::platform::Reporter,
    server::{DrainState, Options},
};
use axum::{
    Router,
    extract::Request,
    http::StatusCode,
    middleware::{self, Next},
    response::{IntoResponse, Response},
};
use hyper_util::{
    rt::{TokioExecutor, TokioIo, TokioTimer},
    server::conn::auto,
    service::TowerToHyperService,
};
use std::{
    io,
    net::{Ipv4Addr, Ipv6Addr, SocketAddr},
    time::Duration,
};
use tokio::{
    net::{TcpListener, TcpStream},
    task::JoinSet,
    time::{Instant, sleep, timeout_at},
};
use tokio_util::sync::CancellationToken;

/// Source: Go cmd/server.go ReadHeaderTimeout.
const HEADER_TIMEOUT: Duration = Duration::from_secs(5);
/// Source: Go cmd/server.go MaxHeaderBytes.
const MAX_HEADER_BYTES: usize = 320 << 10;
/// Go net/http initialReadLimitSize reserves an extra 4 KiB for parsing.
const HEADER_READ_SLOP: usize = 4 << 10;
/// The shortest valid header line has a one-byte name, colon, and CRLF; Go limits only total bytes.
const MIN_HEADER_FIELD_BYTES: usize = 4;
/// Spaces, HTTP version, and CRLF in the request line, plus the trailing header CRLF.
const REQUEST_LINE_OVERHEAD: usize = 14;
/// Source: Go runtime/supervisor.go drain-state polling interval.
const DRAIN_POLL: Duration = Duration::from_millis(200);

pub(super) async fn bind(addr: &str) -> io::Result<TcpListener> {
    let wildcard_port = addr
        .strip_prefix(':')
        .or_else(|| addr.strip_prefix("[::]:"));
    let Some(port) = wildcard_port else {
        return TcpListener::bind(addr).await;
    };
    let port = port
        .parse::<u16>()
        .map_err(|_| io::Error::new(io::ErrorKind::InvalidInput, "invalid listen port"))?;
    match dual_stack(port) {
        Ok(listener) => Ok(listener),
        Err(error) if ipv6_unavailable(&error) => {
            TcpListener::bind((Ipv4Addr::UNSPECIFIED, port)).await
        }
        Err(error) => Err(error),
    }
}

fn dual_stack(port: u16) -> io::Result<TcpListener> {
    let socket = socket2::Socket::new(
        socket2::Domain::IPV6,
        socket2::Type::STREAM,
        Some(socket2::Protocol::TCP),
    )?;
    socket.set_only_v6(false)?;
    socket.set_reuse_address(true)?;
    socket.set_nonblocking(true)?;
    socket.bind(&SocketAddr::from((Ipv6Addr::UNSPECIFIED, port)).into())?;
    // The kernel clamps the backlog to SOMAXCONN, preserving Go's intent to use the system's available maximum.
    socket.listen(i32::MAX)?;
    TcpListener::from_std(socket.into())
}

fn ipv6_unavailable(error: &io::Error) -> bool {
    [
        rustix::io::Errno::AFNOSUPPORT,
        rustix::io::Errno::PROTONOSUPPORT,
        rustix::io::Errno::ADDRNOTAVAIL,
    ]
    .iter()
    .any(|code| error.raw_os_error() == Some(code.raw_os_error()))
}

pub(super) async fn serve(
    listener: TcpListener,
    options: Options,
    stop: CancellationToken,
    shutdown: Duration,
) -> Result<(), String> {
    let drain = options.drain.clone();
    let reporter = options.reporter.clone();
    let router = crate::server::router(options).layer(middleware::from_fn(header_budget));
    let connections_stop = CancellationToken::new();
    let mut connections = JoinSet::new();
    let result = accept(
        &listener,
        &router,
        &mut connections,
        &stop,
        &connections_stop,
    )
    .await;
    drain.detach();
    connections_stop.cancel();
    let deadline = Instant::now() + shutdown;
    while !connections.is_empty() {
        if timeout_at(deadline, connections.join_next()).await.is_err() {
            drain.abort();
            connections.abort_all();
            while connections.join_next().await.is_some() {}
            return Err("HTTP shutdown deadline exceeded".into());
        }
    }
    wait_executions(&drain, reporter.as_deref(), deadline).await?;
    result
}

async fn accept(
    listener: &TcpListener,
    router: &Router,
    connections: &mut JoinSet<()>,
    stop: &CancellationToken,
    connections_stop: &CancellationToken,
) -> Result<(), String> {
    loop {
        tokio::select! {
            biased;
            () = stop.cancelled() => return Ok(()),
            accepted = listener.accept() => {
                let (socket, _) = accepted.map_err(|error| error.to_string())?;
                socket.set_nodelay(true).map_err(|error| error.to_string())?;
                connections.spawn(connection(socket, router.clone(), connections_stop.clone()));
            }
            Some(_) = connections.join_next(), if !connections.is_empty() => {},
        }
    }
}

async fn connection(socket: TcpStream, router: Router, stop: CancellationToken) {
    let mut builder = auto::Builder::new(TokioExecutor::new());
    builder
        .http1()
        .timer(TokioTimer::new())
        .header_read_timeout(HEADER_TIMEOUT)
        .max_headers(MAX_HEADER_BYTES / MIN_HEADER_FIELD_BYTES)
        .max_buf_size(MAX_HEADER_BYTES + HEADER_READ_SLOP);
    builder
        .http2()
        .max_header_list_size(MAX_HEADER_BYTES as u32);
    let connection = builder
        .serve_connection_with_upgrades(TokioIo::new(socket), TowerToHyperService::new(router));
    tokio::pin!(connection);
    tokio::select! {
        _ = &mut connection => {},
        () = stop.cancelled() => {
            connection.as_mut().graceful_shutdown();
            let _ = connection.await;
        }
    }
}

async fn header_budget(request: Request, next: Next) -> Response {
    // Hyper's read buffer limit only bounds unparsed data; a complete read also requires checking parsed header totals.
    let target_bytes = request
        .uri()
        .path_and_query()
        .map_or(1, |target| target.as_str().len());
    let bytes = request.headers().iter().fold(
        request.method().as_str().len() + target_bytes + REQUEST_LINE_OVERHEAD,
        |size, (name, value)| {
            size.saturating_add(name.as_str().len() + value.len() + MIN_HEADER_FIELD_BYTES)
        },
    );
    if bytes > MAX_HEADER_BYTES + HEADER_READ_SLOP {
        return (
            StatusCode::REQUEST_HEADER_FIELDS_TOO_LARGE,
            "431 Request Header Fields Too Large\n",
        )
            .into_response();
    }
    next.run(request).await
}

/// Disconnect ends only the HTTP body; the spawned Engine must still finish cancellation, usage, and reporting.
pub(super) async fn wait_executions(
    drain: &DrainState,
    reporter: Option<&Reporter>,
    deadline: Instant,
) -> Result<(), String> {
    loop {
        let state = drain.status(reporter);
        if state["active_executions"] == 0 && state["pending_reports"] == 0 {
            return Ok(());
        }
        if timeout_at(deadline, sleep(DRAIN_POLL)).await.is_err() {
            drain.abort();
            return Err("execution shutdown deadline exceeded".into());
        }
    }
}

#[cfg(test)]
mod tests;
