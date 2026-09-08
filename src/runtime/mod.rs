use std::{error::Error, sync::Arc, time::Duration};

use bytes::Bytes;
use prometheus_client::{encoding::text::encode, registry::Registry};
use tokio::{task::JoinSet, time};
use tokio_util::sync::CancellationToken;
use uuid::Uuid;

use crate::{
    adapters::{
        RuntimeIdentityStore, platform_http::PlatformHttpClient,
        redis_identity::RedisIdentityStore, redis_quota::RedisQuotaCoordinator, runtime_secret,
    },
    config::Config,
    drain::{DrainController, Transition},
    gateway::{GatewayEngine, GatewayEngineConfig},
    identity::{L1Ttls, Resolver, ShardedL1},
    metrics::{GatewayMetrics, TokenMetricsConfig, TokenMetricsPool},
    provider::transport::SharedTransport,
    quota::{Manager, ManagerConfig},
    server,
    usage::{BackfillQueue, DurableUsageOutbox, UsageReportUploader},
    web_search::RedisWebSearchBackend,
};

mod invalidation;
mod quota_sync;
mod supervisor;
mod usage_capability;
pub(crate) mod usage_reporter;

use invalidation::InvalidationSubscriber;
use quota_sync::QuotaSyncActor;
use usage_reporter::UsageReporterConfig;
use usage_reporter::{PlatformUsageUploader, UsageReporter};

/// Assemble all production adapters and run until a signal or listener failure.
pub async fn run() -> Result<(), Box<dyn Error + Send + Sync>> {
    let tracer_provider = crate::logging::init()?;
    let mut config = Config::from_process()?;
    runtime_secret::apply(&mut config).await?;
    config.validate()?;

    let platform = PlatformHttpClient::new(
        Some(&config.platform_gateway_token),
        Duration::from_secs(3),
        1 << 20,
    )?;
    let redis = RedisIdentityStore::connect(
        config.redis_addr.as_deref().unwrap_or_default(),
        &config.redis_password,
        config.redis_db,
        config.redis_tls,
    )
    .await?;
    let search_redis = redis.clone();
    let quota_redis = redis.clone();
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

    let instance_id = format!(
        "{}/{}",
        config
            .quota_instance_id
            .as_deref()
            .unwrap_or_default()
            .trim(),
        Uuid::now_v7()
    );
    let mut quota_config = ManagerConfig::new(instance_id);
    quota_config.window_ms =
        i64::try_from(config.rate_limit_window.as_millis()).unwrap_or(i64::MAX);
    quota_config.admission_wait_timeout = config.quota_admission_wait_timeout;
    let quota = Arc::new(Manager::new(quota_config));

    let mut registry = Registry::default();
    let gateway_metrics = Arc::new(GatewayMetrics::register(&mut registry));
    let backfill = BackfillQueue::new(config.backfill_dir.clone());
    let usage_outbox = DurableUsageOutbox::open(config.usage_outbox_dir.clone())?;
    let usage_batch_url = match usage_capability::resolve_batch_report_url(
        config.usage_report_url.as_deref().unwrap_or_default(),
        &config.usage_batch_report_url,
    ) {
        Ok(candidate) => match tokio::time::timeout(
            Duration::from_secs(1),
            usage_capability::probe_batch_report_capability(&platform, &candidate),
        )
        .await
        {
            Ok(Ok(true)) => {
                tracing::info!(batch_url = %candidate, "usage batchreport capability detected");
                candidate
            }
            Ok(Ok(false)) => {
                tracing::info!(batch_url = %candidate, "usage batchreport endpoint unavailable; using single reports");
                String::new()
            }
            Ok(Err(_)) | Err(_) => {
                tracing::warn!(batch_url = %candidate, "usage batchreport capability probe inconclusive; using single reports");
                String::new()
            }
        },
        Err(_) => {
            tracing::warn!("usage batchreport capability discovery skipped");
            String::new()
        }
    };
    let usage_batch_enabled = !usage_batch_url.is_empty();
    let effective_usage_batch_size = if usage_batch_enabled {
        config.usage_report_batch_size
    } else {
        1
    };
    let usage_uploader = PlatformUsageUploader::new(
        platform.clone(),
        config.usage_report_url.clone().unwrap_or_default(),
    )
    .with_batch_url(usage_batch_url);
    let reporter = UsageReporter::start_batched_observed(
        usage_uploader.clone(),
        usage_outbox.clone(),
        UsageReporterConfig {
            capacity: config.usage_report_queue_size,
            workers: config.usage_report_workers,
            batch_enabled: usage_batch_enabled,
            batch_size: effective_usage_batch_size,
            batch_wait: config.usage_report_batch_wait,
            batch_max_bytes: config.usage_report_batch_max_bytes,
        },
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
    let engine = Arc::new(
        GatewayEngine::new(
            resolver,
            quota.clone(),
            provider,
            reporter.clone(),
            GatewayEngineConfig {
                stream_idle_timeout: config.stream_idle_timeout,
                trusted_xff_hops: config.trusted_xff_hops as usize,
                platform_callback_token: Arc::from(config.platform_gateway_token.clone()),
                web_search: Some(web_search),
            },
            gateway_metrics.clone(),
            token_metrics.clone(),
        )
        .with_supply(crate::gateway::supply::SupplyClient::from_report_url(
            platform.clone(),
            config.usage_report_url.as_deref().unwrap_or_default(),
        ))
        .with_drain(drain.clone()),
    );
    let application = server::handler(move |request| {
        let engine = engine.clone();
        async move { engine.handle(request).await }
    });
    let proxy_routes = server::proxy_routes(application, drain.clone());
    let metrics_routes = server::metrics_routes(
        metrics_handler(registry),
        drain_handler(drain.clone(), reporter.clone()),
    );

    let shutdown = CancellationToken::new();
    let invalidation = InvalidationSubscriber::new(
        config.redis_addr.as_deref().unwrap_or_default(),
        &config.redis_password,
        config.redis_db,
        config.redis_tls,
        l1,
    )?;
    let invalidation_task = tokio::spawn(supervisor::supervise_actor(
        "invalidation",
        shutdown.clone(),
        supervisor::DEFAULT_RESTART_DELAY,
        Some(gateway_metrics.clone()),
        move |cancel| invalidation.clone().run(cancel),
    ));
    let quota_transport = RedisQuotaCoordinator::new(quota_redis);
    let quota_interval = config.quota_sync_interval;
    let quota_metrics = gateway_metrics.clone();
    let quota_task = tokio::spawn(supervisor::supervise_actor(
        "quota_sync",
        shutdown.clone(),
        supervisor::DEFAULT_RESTART_DELAY,
        Some(gateway_metrics.clone()),
        move |cancel| {
            QuotaSyncActor::new(quota.clone(), quota_transport.clone(), quota_interval)
                .with_metrics(quota_metrics.clone())
                .run(cancel)
        },
    ));
    let backfill_config = LegacyBackfillImportConfig {
        interval: config.backfill_interval,
        batch_size: effective_usage_batch_size,
        batch_max_bytes: config.usage_report_batch_max_bytes,
    };
    let backfill_metrics = gateway_metrics.clone();
    let backfill_task = tokio::spawn(supervisor::supervise_actor(
        "legacy_backfill",
        shutdown.clone(),
        supervisor::DEFAULT_RESTART_DELAY,
        Some(gateway_metrics.clone()),
        move |cancel| {
            run_backfill_sweeper(
                backfill.clone(),
                usage_outbox.clone(),
                backfill_config,
                backfill_metrics.clone(),
                cancel,
            )
        },
    ));
    let signal_task = tokio::spawn(wait_for_shutdown_signal(shutdown.clone()));
    #[derive(Clone, Copy, Debug)]
    enum ListenerKind {
        Proxy,
        Metrics,
    }

    let mut servers = JoinSet::new();
    let proxy_config = server::ServerConfig::proxy(config.addr.clone(), config.shutdown_timeout);
    let metrics_config =
        server::ServerConfig::metrics(config.metrics_addr.clone(), config.shutdown_timeout);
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
    if !config.metrics_addr.trim().is_empty() {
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
            Ok((ListenerKind::Proxy, Ok(()))) if drain.is_quiescing() => {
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
    for (actor, task) in [
        ("quota_sync", quota_task),
        ("invalidation", invalidation_task),
        ("legacy_backfill", backfill_task),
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
    signal_task.abort();
    if let Err(error) = reporter.shutdown(config.shutdown_timeout).await {
        tracing::error!(
            target: "gateway.runtime.supervisor",
            actor = "usage_reporter",
            "usage reporter supervisor task failed"
        );
        if run_error.is_none() {
            run_error = Some(Box::new(error));
        }
    }
    tracing::debug!(
        queued = token_metrics.queue_depth(),
        "draining token metrics"
    );
    token_metrics.shutdown();
    drop(gateway_metrics);

    if let Some(provider) = tracer_provider
        && provider.shutdown().is_err()
    {
        tracing::warn!(
            error_kind = "exporter_shutdown_failed",
            "OTel trace shutdown failed"
        );
    }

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

#[derive(Clone, Copy)]
struct LegacyBackfillImportConfig {
    interval: Duration,
    batch_size: usize,
    batch_max_bytes: usize,
}

async fn run_backfill_sweeper(
    queue: BackfillQueue,
    outbox: DurableUsageOutbox,
    config: LegacyBackfillImportConfig,
    metrics: Arc<GatewayMetrics>,
    shutdown: CancellationToken,
) {
    let mut ticker = backfill_sweep_ticker(config.interval);
    loop {
        tokio::select! {
            _ = shutdown.cancelled() => return,
            _ = ticker.tick() => {
                let queue = queue.clone();
                let importer = OutboxImporter { outbox: outbox.clone() };
                let directory = queue.directory().to_path_buf();
                match tokio::task::spawn_blocking(move || {
                    let depth = backfill_depth(&directory);
                    let replay = queue.replay_once_batched(
                        &importer,
                        config.batch_size,
                        config.batch_max_bytes,
                    )?;
                    Ok::<_, crate::usage::BackfillError>((replay, depth))
                }).await {
                    Ok(Ok((_, depth))) => {
                        metrics.set_backfill_depth(depth);
                    }
                    Ok(Err(error)) => tracing::warn!(
                        target: "gateway.runtime.legacy_backfill",
                        error = %error,
                        "legacy usage backfill import failed"
                    ),
                    Err(error) if error.is_panic() => std::panic::resume_unwind(error.into_panic()),
                    Err(error) => tracing::error!(
                        target: "gateway.runtime.legacy_backfill",
                        cancelled = error.is_cancelled(),
                        "legacy usage backfill task failed"
                    ),
                }
            }
        }
    }
}

fn backfill_sweep_ticker(interval: Duration) -> time::Interval {
    let interval = interval.max(Duration::from_secs(1));
    let mut ticker = time::interval_at(time::Instant::now() + interval, interval);
    ticker.set_missed_tick_behavior(time::MissedTickBehavior::Skip);
    ticker
}

fn backfill_depth(directory: &std::path::Path) -> usize {
    let Ok(entries) = std::fs::read_dir(directory) else {
        return 0;
    };
    entries.filter_map(Result::ok).count()
}

struct OutboxImporter {
    outbox: DurableUsageOutbox,
}

impl UsageReportUploader for OutboxImporter {
    fn upload(&self, body: &[u8]) -> Result<(), Box<dyn Error + Send + Sync>> {
        let mut report: crate::usage::UsageReport = serde_json::from_slice(body)?;
        report.normalize_legacy_backfill_status();
        self.outbox.append(&report)?;
        Ok(())
    }
}

async fn wait_for_shutdown_signal(shutdown: CancellationToken) {
    #[cfg(unix)]
    {
        let mut terminate =
            tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate())
                .expect("install SIGTERM handler");
        tokio::select! {
            _ = tokio::signal::ctrl_c() => {}
            _ = terminate.recv() => {}
        }
    }
    #[cfg(not(unix))]
    let _ = tokio::signal::ctrl_c().await;
    shutdown.cancel();
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test(start_paused = true)]
    async fn backfill_sweeper_waits_one_full_interval_before_first_tick() {
        let mut ticker = backfill_sweep_ticker(Duration::from_secs(60));

        assert!(time::timeout(Duration::ZERO, ticker.tick()).await.is_err());
        time::advance(Duration::from_secs(59)).await;
        assert!(time::timeout(Duration::ZERO, ticker.tick()).await.is_err());
        time::advance(Duration::from_secs(1)).await;
        time::timeout(Duration::ZERO, ticker.tick())
            .await
            .expect("first sweep should become ready after one full interval");
    }
}
