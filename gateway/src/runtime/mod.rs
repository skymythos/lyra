use std::{error::Error, sync::Arc, time::Duration};

use bytes::Bytes;
use prometheus_client::{encoding::text::encode, registry::Registry};
use tokio::task::JoinSet;
use tokio_util::sync::CancellationToken;
use uuid::Uuid;

use crate::{
    adapters::{
        RuntimeIdentityStore, platform_http::PlatformHttpClient,
        redis_identity::RedisIdentityStore, redis_quota::RedisQuotaCoordinator,
    },
    config::{Config, Remote},
    drain::{DrainController, Transition},
    gateway::{GatewayEngine, GatewayEngineConfig},
    identity::{L1Ttls, Resolver, ShardedL1},
    metrics::{GatewayMetrics, TokenMetricsConfig, TokenMetricsPool},
    provider::transport::SharedTransport,
    quota::{Manager, ManagerConfig},
    server,
    web_search::RedisWebSearchBackend,
};

mod invalidation;
mod quota_sync;
mod supervisor;
pub(crate) mod usage_reporter;

use invalidation::InvalidationSubscriber;
use quota_sync::QuotaSyncActor;
use usage_reporter::{PlatformUsageUploader, UsageReporter};

pub(crate) enum Orchestration {
    Disabled,
    Remote(Remote),
    Local(lyra_engine::config::Config),
}

pub(crate) async fn run(
    config: Config,
    orchestration: Orchestration,
    metrics_addr: Option<String>,
    shutdown: CancellationToken,
) -> Result<(), Box<dyn Error + Send + Sync>> {
    let platform = PlatformHttpClient::new(
        Some(&config.platform_gateway_token),
        Duration::from_secs(3),
        1 << 20,
    )?;
    let redis = RedisIdentityStore::connect(
        &config.redis_addr,
        &config.redis_password,
        config.redis_db,
        config.redis_tls,
    )
    .await?;
    let search_redis = redis.clone();
    let quota_redis = redis.clone();
    let internal_redis = redis.clone();
    let identity_store = Arc::new(RuntimeIdentityStore::new(
        redis,
        platform.clone(),
        config.hydrate_url.clone(),
    ));
    let l1 = Arc::new(ShardedL1::new(L1Ttls::uniform(config.l1_ttl)));
    let resolver = Arc::new(Resolver::new(
        identity_store,
        l1.clone(),
        config.hydrate_cooldown,
    ));

    let instance_id = format!("{}/{}", config.quota_instance_prefix, Uuid::now_v7());
    let mut quota_config = ManagerConfig::new(instance_id);
    quota_config.window_ms =
        i64::try_from(config.rate_limit_window.as_millis()).unwrap_or(i64::MAX);
    quota_config.admission_wait_timeout = config.quota_admission_wait_timeout;
    let quota = Arc::new(Manager::new(quota_config));

    let mut registry = Registry::default();
    let gateway_metrics = Arc::new(GatewayMetrics::register(&mut registry));
    let reporter = UsageReporter::new_observed(
        PlatformUsageUploader::new(platform.clone(), config.usage_report_url.clone()),
        gateway_metrics.clone(),
    );
    let token_metrics = Arc::new(TokenMetricsPool::register(
        &mut registry,
        TokenMetricsConfig {
            workers: config.token_metric_workers,
            queue_size: config.token_metric_queue_size,
            max_observation_bytes: config.token_metric_max_observation_bytes,
        },
    ));
    let registry = Arc::new(registry);

    let drain = DrainController::new();
    let provider = SharedTransport::new()?;
    let web_search = Arc::new(RedisWebSearchBackend::new(search_redis, provider.clone()));
    let mut engine = GatewayEngine::new(
        resolver,
        quota.clone(),
        provider,
        reporter.clone(),
        GatewayEngineConfig {
            stream_idle_timeout: config.stream_idle_timeout,
            text_stream_conversion_enabled: config.text_stream_conversion_enabled,
            decision_routing_enabled: config.decision_routing_enabled,
            trusted_xff_hops: config.trusted_xff_hops,
            platform_callback_token: Arc::from(config.platform_gateway_token.clone()),
            web_search: Some(web_search),
        },
        gateway_metrics.clone(),
        token_metrics.clone(),
    )
    .with_supply(
        crate::gateway::supply::SupplyClient::from_report_url(
            platform.clone(),
            &config.usage_report_url,
        )
        .or_else(|| {
            crate::gateway::supply::SupplyClient::from_report_url(
                platform,
                &config.supply_default_report_url,
            )
        }),
    )
    .with_drain(drain.clone());
    let mut internal_listener = None;
    let mut local_engine = None;
    let engine_background = CancellationToken::new();
    match orchestration {
        Orchestration::Disabled => {}
        Orchestration::Remote(remote) => {
            engine.lyra = Some(Arc::new(crate::lyra::LyraProxy::new(
                &remote.engine_url,
                &remote.engine_token,
                config.lyra_delegation_key.as_bytes(),
                config.lyra_max_executions,
            )?));
            internal_listener = Some((
                remote.callback_listen,
                Arc::new(crate::gateway::internal::InternalRuntime {
                    service_token: Arc::from(remote.gateway_token),
                    delegation_key: Arc::from(config.lyra_delegation_key.as_bytes()),
                    redis: internal_redis,
                }),
            ));
        }
        Orchestration::Local(cfg) => {
            let invoker = crate::gateway::local_invoker::invoker(
                Arc::new(engine.clone()),
                Arc::new(crate::gateway::internal::InternalRuntime {
                    service_token: Arc::from(""),
                    delegation_key: Arc::from(config.lyra_delegation_key.as_bytes()),
                    redis: internal_redis,
                }),
            );
            let options = Arc::new(
                lyra_engine::service::assemble(&cfg, invoker, engine_background.clone()).await?,
            );
            engine.lyra = Some(Arc::new(crate::lyra::LyraProxy::local(
                options.clone(),
                config.lyra_delegation_key.as_bytes(),
                config.lyra_max_executions,
            )));
            local_engine = Some(options);
        }
    }
    let engine = Arc::new(engine);
    let internal_engine = engine.clone();
    let application = server::handler(move |request| {
        let engine = engine.clone();
        async move { engine.handle(request).await }
    });
    let proxy_routes = server::proxy_routes(application, drain.clone());
    let metrics_routes = server::metrics_routes(
        metrics_handler(registry),
        drain_handler(drain.clone(), reporter.clone()),
    );

    let invalidation = InvalidationSubscriber::new(
        &config.redis_addr,
        &config.redis_password,
        config.redis_db,
        config.redis_tls,
        l1,
    )?;
    let actors_stop = CancellationToken::new();
    let invalidation_task = tokio::spawn(supervisor::supervise_actor(
        "invalidation",
        actors_stop.clone(),
        supervisor::DEFAULT_RESTART_DELAY,
        Some(gateway_metrics.clone()),
        move |cancel| invalidation.clone().run(cancel),
    ));
    let quota_transport = RedisQuotaCoordinator::new(quota_redis);
    let quota_interval = config.quota_sync_interval;
    let quota_metrics = gateway_metrics.clone();
    let quota_task = tokio::spawn(supervisor::supervise_actor(
        "quota_sync",
        actors_stop.clone(),
        supervisor::DEFAULT_RESTART_DELAY,
        Some(gateway_metrics.clone()),
        move |cancel| {
            QuotaSyncActor::new(quota.clone(), quota_transport.clone(), quota_interval)
                .with_metrics(quota_metrics.clone())
                .run(cancel)
        },
    ));
    #[derive(Clone, Copy, Debug)]
    enum ListenerKind {
        Proxy,
        Metrics,
        Internal,
    }

    let mut servers = JoinSet::new();
    let proxy_config = server::ServerConfig::proxy(config.addr.clone(), config.shutdown_timeout);
    let proxy_shutdown = shutdown.clone();
    let proxy_drain = drain.clone();
    servers.spawn(async move {
        (
            ListenerKind::Proxy,
            server::listen_and_serve(
                proxy_config,
                proxy_routes,
                proxy_shutdown,
                Some(proxy_drain),
            )
            .await,
        )
    });
    if let Some((internal_addr, internal_runtime)) = internal_listener {
        let internal_handler = server::handler(move |request| {
            let engine = internal_engine.clone();
            let runtime = internal_runtime.clone();
            async move { engine.handle_internal(request, runtime).await }
        });
        let internal_config = server::ServerConfig::proxy(internal_addr, config.shutdown_timeout);
        let internal_shutdown = shutdown.clone();
        let internal_drain = drain.clone();
        let internal_routes = server::internal_routes(internal_handler, drain.clone());
        servers.spawn(async move {
            (
                ListenerKind::Internal,
                server::listen_and_serve(
                    internal_config,
                    internal_routes,
                    internal_shutdown,
                    Some(internal_drain),
                )
                .await,
            )
        });
    }
    if let Some(metrics_addr) = metrics_addr {
        let metrics_config = server::ServerConfig::metrics(metrics_addr, config.shutdown_timeout);
        let metrics_shutdown = shutdown.clone();
        servers.spawn(async move {
            (
                ListenerKind::Metrics,
                server::listen_and_serve(metrics_config, metrics_routes, metrics_shutdown, None)
                    .await,
            )
        });
    }

    let mut run_error: Option<Box<dyn Error + Send + Sync>> = None;
    while let Some(result) = servers.join_next().await {
        match result {
            Ok((ListenerKind::Proxy | ListenerKind::Internal, Ok(()))) if drain.is_quiescing() => {
                tracing::info!(
                    target: "gateway.runtime.drain",
                    "proxy listener completed planned drain; awaiting Pod deletion"
                );
            }
            Ok((_, Ok(()))) => {
                if !shutdown.is_cancelled() {
                    shutdown.cancel();
                }
            }
            Ok((kind, Err(error))) if run_error.is_none() => {
                tracing::error!(
                    target: "gateway.runtime.supervisor",
                    listener = ?kind,
                    %error,
                    "HTTP listener failed"
                );
                run_error = Some(Box::new(error));
                shutdown.cancel();
            }
            Err(error) if run_error.is_none() => {
                run_error = Some(Box::new(error));
                shutdown.cancel();
            }
            _ => {}
        }
    }
    if let Some(options) = local_engine
        && let Err(error) =
            lyra_engine::service::shutdown_local(&options, config.shutdown_timeout).await
        && run_error.is_none()
    {
        run_error = Some(error.into());
    }
    engine_background.cancel();
    actors_stop.cancel();
    for (actor, task) in [
        ("quota_sync", quota_task),
        ("invalidation", invalidation_task),
    ] {
        if let Err(error) = task.await {
            tracing::error!(
                target: "gateway.runtime.supervisor",
                actor,
                cancelled = error.is_cancelled(),
                panic = error.is_panic(),
                "background actor supervisor task failed"
            );
            if run_error.is_none() {
                run_error = Some(Box::new(error));
            }
        }
    }
    // A disconnected client's upstream drain may not have reached submit yet.
    // Wait for those request-owned tasks before observing reporter quiescence.
    let usage_completed = tokio::time::timeout(config.shutdown_timeout, async {
        loop {
            let status = drain.status(reporter.pending());
            if status.upstream_body_drains == 0 && status.inflight_streams == 0 {
                break;
            }
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
        reporter.shutdown(config.shutdown_timeout).await
    })
    .await;
    if !matches!(usage_completed, Ok(result) if !result.deadline_reached) {
        let status = drain.status(reporter.pending());
        tracing::error!(
            pending = status.usage_reports_inflight,
            upstream_body_drains = status.upstream_body_drains,
            "synchronous usage reports did not finish before shutdown"
        );
        if run_error.is_none() {
            run_error = Some("synchronous usage report shutdown deadline exceeded".into());
        }
    }
    tracing::debug!(
        queued = token_metrics.queue_depth(),
        "draining token metrics"
    );
    token_metrics.shutdown();
    drop(gateway_metrics);

    match run_error {
        Some(error) => Err(error),
        None => Ok(()),
    }
}

fn metrics_handler(registry: Arc<Registry>) -> server::RequestHandler {
    server::handler(move |_| {
        let registry = registry.clone();
        async move {
            let mut text = String::new();
            let response = match encode(&mut text, registry.as_ref()) {
                Ok(()) => hyper::Response::builder()
                    .status(hyper::StatusCode::OK)
                    .header("content-type", "text/plain; version=0.0.4; charset=utf-8")
                    .body(server::full_body(Bytes::from(text))),
                Err(_) => hyper::Response::builder()
                    .status(hyper::StatusCode::INTERNAL_SERVER_ERROR)
                    .body(server::full_body(Bytes::from_static(
                        b"metrics encoding failed\n",
                    ))),
            };
            response.expect("fixed metrics response is valid")
        }
    })
}

fn drain_handler(drain: DrainController, reporter: UsageReporter) -> server::RequestHandler {
    server::handler(move |request| {
        let drain = drain.clone();
        let reporter = reporter.clone();
        async move {
            let loopback = request
                .extensions()
                .get::<server::PeerAddr>()
                .is_some_and(|peer| peer.0.ip().is_loopback());
            if !loopback {
                return plain_response(
                    hyper::StatusCode::FORBIDDEN,
                    "text/plain; charset=utf-8",
                    Bytes::from_static(b"loopback access required\n"),
                );
            }

            let transition = match (request.method(), request.uri().path()) {
                (&hyper::Method::GET, "/internal/drain/status") => None,
                (&hyper::Method::POST, "/internal/drain/detach") => Some(drain.begin_detach()),
                (&hyper::Method::POST, "/internal/drain/quiesce") => Some(drain.begin_quiesce()),
                _ => {
                    return plain_response(
                        hyper::StatusCode::NOT_FOUND,
                        "text/plain; charset=utf-8",
                        Bytes::from_static(b"404 page not found\n"),
                    );
                }
            };
            if transition == Some(Transition::DetachRequired) {
                return plain_response(
                    hyper::StatusCode::CONFLICT,
                    "text/plain; charset=utf-8",
                    Bytes::from_static(b"detach must be started before quiesce\n"),
                );
            }

            let status = drain.status(reporter.pending());
            match serde_json::to_vec(&status) {
                Ok(body) => {
                    plain_response(hyper::StatusCode::OK, "application/json", Bytes::from(body))
                }
                Err(_) => plain_response(
                    hyper::StatusCode::INTERNAL_SERVER_ERROR,
                    "text/plain; charset=utf-8",
                    Bytes::from_static(b"drain status encoding failed\n"),
                ),
            }
        }
    })
}

fn plain_response(
    status: hyper::StatusCode,
    content_type: &'static str,
    body: Bytes,
) -> hyper::Response<server::GatewayBody> {
    hyper::Response::builder()
        .status(status)
        .header("content-type", content_type)
        .body(server::full_body(body))
        .expect("fixed runtime response is valid")
}
