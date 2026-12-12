#![forbid(unsafe_code)]

#[cfg(unix)]
#[path = "usage_lifecycle/mod.rs"]
mod usage_lifecycle;

use std::{
    convert::Infallible,
    fs,
    io::Write,
    net::TcpListener as StdTcpListener,
    path::{Path, PathBuf},
    sync::{
        Arc,
        atomic::{AtomicUsize, Ordering},
    },
    time::Duration,
};

use bytes::Bytes;
use http_body_util::{BodyExt, Full};
use hyper::{Request, Response, StatusCode, body::Incoming, service::service_fn};
use hyper_util::rt::TokioIo;

use mock_llm_provider::ProviderConfig;
use redis::AsyncCommands as _;
use sha2::{Digest as _, Sha256};
use testcontainers::{
    GenericImage,
    core::{IntoContainerPort, WaitFor},
    runners::AsyncRunner,
};
use tokio::{
    io::{AsyncReadExt as _, AsyncWriteExt as _},
    net::{TcpListener, TcpStream},
    process::{Child, Command},
    sync::oneshot,
    task::{JoinHandle, JoinSet},
    time::timeout,
};

#[allow(dead_code)]
#[path = "../src/usage/report.rs"]
mod usage_report;

const REDIS_PORT: u16 = 6379;
static E2E_LOCK: tokio::sync::Mutex<()> = tokio::sync::Mutex::const_new(());

struct IdentitySeed<'a> {
    credential: &'a str,
    apikey_id: i64,
    user_id: i64,
    status: &'a str,
    authorized_models: &'a str,
    apikey_limits: (i64, i64, i64),
    spend_limits: (i64, i64, i64),
    spent_today_cents: i64,
}

impl<'a> IdentitySeed<'a> {
    fn active(credential: &'a str, apikey_id: i64) -> Self {
        Self {
            credential,
            apikey_id,
            user_id: 9,
            status: "active",
            authorized_models: "mock-model",
            apikey_limits: (100, 2_000_000, 10),
            spend_limits: (0, 0, 0),
            spent_today_cents: 0,
        }
    }
}

struct GatewayProcess {
    child: Child,
    platform_task: JoinHandle<()>,
    reports: Arc<AtomicUsize>,
    _config_dir: tempfile::TempDir,
}

impl Drop for GatewayProcess {
    fn drop(&mut self) {
        let _ = self.child.start_kill();
        self.platform_task.abort();
    }
}

#[tokio::test]
async fn gateway_starts_without_platform_quota_sync() {
    let _serial = E2E_LOCK.lock().await;
    let redis = GenericImage::new("redis", "7-alpine")
        .with_exposed_port(REDIS_PORT.tcp())
        .with_wait_for(WaitFor::message_on_stdout("Ready to accept connections"))
        .start()
        .await
        .expect("start Redis Testcontainer");
    let host = redis.get_host().await.expect("Redis host");
    let redis_port = redis
        .get_host_port_ipv4(REDIS_PORT)
        .await
        .expect("Redis mapped port");
    let gateway_port = free_port();
    let metrics_port = free_port();
    let mut gateway = spawn_gateway(
        gateway_port,
        metrics_port,
        &format!("{host}:{redis_port}"),
        "quota-v4-e2e/one",
    );

    wait_for_health(gateway_port, &mut gateway.child).await;
}

#[tokio::test]
async fn real_http_request_is_coordinated_directly_through_redis() {
    let _serial = E2E_LOCK.lock().await;
    let redis = GenericImage::new("redis", "7-alpine")
        .with_exposed_port(REDIS_PORT.tcp())
        .with_wait_for(WaitFor::message_on_stdout("Ready to accept connections"))
        .start()
        .await
        .expect("start Redis Testcontainer");
    let host = redis.get_host().await.expect("Redis host");
    let redis_port = redis
        .get_host_port_ipv4(REDIS_PORT)
        .await
        .expect("Redis mapped port");
    let redis_addr = format!("{host}:{redis_port}");
    let provider_port = free_port();
    let provider_shutdown = spawn_provider(provider_port).await;
    let credential = "e2e-api-key";
    seed_identity(&redis_addr, credential, provider_port, 100, 2_000_000, 10).await;

    let gateway_port = free_port();
    let metrics_port = free_port();
    let mut gateway = spawn_gateway(
        gateway_port,
        metrics_port,
        &redis_addr,
        "quota-v4-e2e/direct-redis",
    );
    wait_for_health(gateway_port, &mut gateway.child).await;

    let status = post_chat(gateway_port, credential, 1).await;
    assert_eq!(
        status, 200,
        "real Gateway HTTP request must reach mock provider"
    );
    assert_eq!(
        gateway.reports.load(Ordering::SeqCst),
        1,
        "response must follow Platform acknowledgement"
    );

    timeout(Duration::from_secs(2), async {
        loop {
            let mut connection = redis::Client::open(format!("redis://{redis_addr}"))
                .expect("Redis client")
                .get_multiplexed_async_connection()
                .await
                .expect("Redis connection");
            let exists: bool = connection
                .exists("rl:quota:apikey:42")
                .await
                .expect("quota ledger existence");
            if exists {
                return;
            }
            tokio::time::sleep(Duration::from_millis(20)).await;
        }
    })
    .await
    .expect("Gateway direct Redis quota ledger was not created");
    let _ = provider_shutdown.send(());
}

#[tokio::test]
async fn two_gateways_use_input_fallback_when_total_tpm_is_tight() {
    let _serial = E2E_LOCK.lock().await;
    let redis = GenericImage::new("redis", "7-alpine")
        .with_exposed_port(REDIS_PORT.tcp())
        .with_wait_for(WaitFor::message_on_stdout("Ready to accept connections"))
        .start()
        .await
        .expect("start Redis Testcontainer");
    let host = redis.get_host().await.expect("Redis host");
    let redis_port = redis
        .get_host_port_ipv4(REDIS_PORT)
        .await
        .expect("Redis mapped port");
    let redis_addr = format!("{host}:{redis_port}");
    let provider_port = free_port();
    let provider_shutdown = spawn_provider(provider_port).await;
    let credential = "incident-api-key";
    seed_identity(&redis_addr, credential, provider_port, 100, 2_000_000, 10).await;
    seed_tpm_pressure(&redis_addr, 1_900_000, 100_000, 70_000).await;

    let port_one = free_port();
    let port_two = free_port();
    let metrics_one = free_port();
    let metrics_two = free_port();
    let mut one = spawn_gateway(port_one, metrics_one, &redis_addr, "quota-v4-e2e/one");
    let mut two = spawn_gateway(port_two, metrics_two, &redis_addr, "quota-v4-e2e/two");
    wait_for_health(port_one, &mut one.child).await;
    wait_for_health(port_two, &mut two.child).await;

    let content = "x".repeat(179_000);
    let (first, second) = tokio::join!(
        post_chat_with_content(port_one, credential, 70_000, &content),
        post_chat_with_content(port_two, credential, 70_000, &content),
    );
    assert_eq!(first, 200, "first instance must use the shared input guard");
    assert_eq!(
        second, 200,
        "second instance must use the shared input guard"
    );
    assert!(
        metrics_text(metrics_one)
            .await
            .contains("mode=\"input_fallback\"")
    );
    assert!(
        metrics_text(metrics_two)
            .await
            .contains("mode=\"input_fallback\"")
    );
    let _ = provider_shutdown.send(());
}

#[tokio::test]
async fn hard_tpm_exhaustion_rejects_new_requests_on_both_instances() {
    let _serial = E2E_LOCK.lock().await;
    let redis = GenericImage::new("redis", "7-alpine")
        .with_exposed_port(REDIS_PORT.tcp())
        .with_wait_for(WaitFor::message_on_stdout("Ready to accept connections"))
        .start()
        .await
        .expect("start Redis Testcontainer");
    let host = redis.get_host().await.expect("Redis host");
    let redis_port = redis
        .get_host_port_ipv4(REDIS_PORT)
        .await
        .expect("Redis mapped port");
    let redis_addr = format!("{host}:{redis_port}");
    let provider_port = free_port();
    let provider_shutdown = spawn_provider(provider_port).await;
    let credential = "hard-limit-api-key";
    seed_identity(&redis_addr, credential, provider_port, 100, 2_000_000, 10).await;
    seed_tpm_pressure(&redis_addr, 2_000_000, 2_100_000, 0).await;

    let port_one = free_port();
    let port_two = free_port();
    let mut one = spawn_gateway(port_one, free_port(), &redis_addr, "quota-v4-hard/one");
    let mut two = spawn_gateway(port_two, free_port(), &redis_addr, "quota-v4-hard/two");
    wait_for_health(port_one, &mut one.child).await;
    wait_for_health(port_two, &mut two.child).await;

    let (first, second) = tokio::join!(
        post_chat(port_one, credential, 1),
        post_chat(port_two, credential, 1),
    );
    assert_eq!(first, 429);
    assert_eq!(second, 429);
    assert_eq!(provider_requests(provider_port).await, 0);
    let _ = provider_shutdown.send(());
}

#[tokio::test]
async fn concurrency_rejection_does_not_interrupt_inflight_request() {
    let _serial = E2E_LOCK.lock().await;
    let redis = GenericImage::new("redis", "7-alpine")
        .with_exposed_port(REDIS_PORT.tcp())
        .with_wait_for(WaitFor::message_on_stdout("Ready to accept connections"))
        .start()
        .await
        .expect("start Redis Testcontainer");
    let host = redis.get_host().await.expect("Redis host");
    let redis_port = redis
        .get_host_port_ipv4(REDIS_PORT)
        .await
        .expect("Redis mapped port");
    let redis_addr = format!("{host}:{redis_port}");
    let provider_port = free_port();
    let provider_shutdown = spawn_provider_with_config(
        provider_port,
        ProviderConfig {
            first_token_delay: Duration::from_secs(2),
            token_interval: Duration::from_millis(20),
            output_tokens: 2,
        },
    )
    .await;
    let credential = "concurrency-api-key";
    seed_identity(&redis_addr, credential, provider_port, 100, 2_000_000, 1).await;

    let port_one = free_port();
    let port_two = free_port();
    let mut one = spawn_gateway(
        port_one,
        free_port(),
        &redis_addr,
        "quota-v4-concurrency/one",
    );
    let mut two = spawn_gateway(
        port_two,
        free_port(),
        &redis_addr,
        "quota-v4-concurrency/two",
    );
    wait_for_health(port_one, &mut one.child).await;
    wait_for_health(port_two, &mut two.child).await;

    let first_credential = credential.to_owned();
    let first = tokio::spawn(async move { post_chat_stream(port_one, &first_credential).await });
    wait_for_provider_active(provider_port, 1).await;
    let rejected = post_chat(port_two, credential, 1).await;
    assert_eq!(rejected, 429, "only the new request may be rejected");
    assert_eq!(first.await.expect("inflight request task"), 200);
    assert_eq!(provider_requests(provider_port).await, 1);
    let _ = provider_shutdown.send(());
}

#[tokio::test]
async fn rpm_is_globally_exact_across_two_instances() {
    let _serial = E2E_LOCK.lock().await;
    let redis = GenericImage::new("redis", "7-alpine")
        .with_exposed_port(REDIS_PORT.tcp())
        .with_wait_for(WaitFor::message_on_stdout("Ready to accept connections"))
        .start()
        .await
        .expect("start Redis Testcontainer");
    let host = redis.get_host().await.expect("Redis host");
    let redis_port = redis
        .get_host_port_ipv4(REDIS_PORT)
        .await
        .expect("Redis mapped port");
    let redis_addr = format!("{host}:{redis_port}");
    let provider_port = free_port();
    let provider_shutdown = spawn_provider(provider_port).await;
    let credential = "rpm-api-key";
    seed_identity(&redis_addr, credential, provider_port, 2, 2_000_000, 10).await;

    let port_one = free_port();
    let port_two = free_port();
    let mut one = spawn_gateway(port_one, free_port(), &redis_addr, "quota-v4-rpm/one");
    let mut two = spawn_gateway(port_two, free_port(), &redis_addr, "quota-v4-rpm/two");
    wait_for_health(port_one, &mut one.child).await;
    wait_for_health(port_two, &mut two.child).await;

    let (first, second) = tokio::join!(
        post_chat(port_one, credential, 1),
        post_chat(port_two, credential, 1),
    );
    assert_eq!((first, second), (200, 200));
    wait_for_provider_requests(provider_port, 2).await;
    tokio::time::sleep(Duration::from_millis(50)).await;
    assert_eq!(post_chat(port_one, credential, 1).await, 429);
    assert_eq!(provider_requests(provider_port).await, 2);
    let _ = provider_shutdown.send(());
}

#[tokio::test]
async fn api_key_limit_constrains_only_its_api_key() {
    let _serial = E2E_LOCK.lock().await;
    let redis = GenericImage::new("redis", "7-alpine")
        .with_exposed_port(REDIS_PORT.tcp())
        .with_wait_for(WaitFor::message_on_stdout("Ready to accept connections"))
        .start()
        .await
        .expect("start Redis Testcontainer");
    let host = redis.get_host().await.expect("Redis host");
    let redis_port = redis
        .get_host_port_ipv4(REDIS_PORT)
        .await
        .expect("Redis mapped port");
    let redis_addr = format!("{host}:{redis_port}");
    let provider_port = free_port();
    let provider_shutdown = spawn_provider(provider_port).await;
    let credential = "user-rpm-api-key";
    seed_identity_limits(&redis_addr, credential, provider_port, (100, 2_000_000, 10)).await;

    let port_one = free_port();
    let port_two = free_port();
    let mut one = spawn_gateway(port_one, free_port(), &redis_addr, "quota-v4-user/one");
    let mut two = spawn_gateway(port_two, free_port(), &redis_addr, "quota-v4-user/two");
    wait_for_health(port_one, &mut one.child).await;
    wait_for_health(port_two, &mut two.child).await;

    assert_eq!(post_chat(port_one, credential, 1).await, 200);
    wait_for_provider_requests(provider_port, 1).await;
    assert_eq!(post_chat(port_two, credential, 1).await, 200);
    wait_for_provider_requests(provider_port, 2).await;
    let _ = provider_shutdown.send(());
}

#[tokio::test]
async fn different_api_keys_keep_independent_rpm_ledgers_across_two_instances() {
    let _serial = E2E_LOCK.lock().await;
    let redis = GenericImage::new("redis", "7-alpine")
        .with_exposed_port(REDIS_PORT.tcp())
        .with_wait_for(WaitFor::message_on_stdout("Ready to accept connections"))
        .start()
        .await
        .expect("start Redis Testcontainer");
    let host = redis.get_host().await.expect("Redis host");
    let redis_port = redis
        .get_host_port_ipv4(REDIS_PORT)
        .await
        .expect("Redis mapped port");
    let redis_addr = format!("{host}:{redis_port}");
    let provider_port = free_port();
    let provider_shutdown = spawn_provider(provider_port).await;
    let mut first_seed = IdentitySeed::active("independent-key-one", 101);
    first_seed.apikey_limits.0 = 1;
    let mut second_seed = IdentitySeed::active("independent-key-two", 102);
    second_seed.apikey_limits.0 = 1;
    seed_identity_config(&redis_addr, provider_port, &first_seed).await;
    seed_identity_config(&redis_addr, provider_port, &second_seed).await;

    let port_one = free_port();
    let port_two = free_port();
    let mut one = spawn_gateway(port_one, free_port(), &redis_addr, "quota-v4-multi-key/one");
    let mut two = spawn_gateway(port_two, free_port(), &redis_addr, "quota-v4-multi-key/two");
    wait_for_health(port_one, &mut one.child).await;
    wait_for_health(port_two, &mut two.child).await;

    let (first, second) = tokio::join!(
        post_chat(port_one, first_seed.credential, 1),
        post_chat(port_two, second_seed.credential, 1),
    );
    assert_eq!((first, second), (200, 200));
    wait_for_provider_requests(provider_port, 2).await;

    let rejected = post_chat_response(port_two, first_seed.credential, 1).await;
    assert_eq!(
        response_status(&rejected),
        Some(429),
        "{}",
        String::from_utf8_lossy(&rejected)
    );
    assert_eq!(
        response_json(&rejected)["error"]["code"],
        "api_key_rpm_exceeded"
    );
    assert_eq!(provider_requests(provider_port).await, 2);
    let _ = provider_shutdown.send(());
}

#[tokio::test]
async fn different_api_keys_hold_independent_rpm_across_two_instances() {
    let _serial = E2E_LOCK.lock().await;
    let redis = GenericImage::new("redis", "7-alpine")
        .with_exposed_port(REDIS_PORT.tcp())
        .with_wait_for(WaitFor::message_on_stdout("Ready to accept connections"))
        .start()
        .await
        .expect("start Redis Testcontainer");
    let host = redis.get_host().await.expect("Redis host");
    let redis_port = redis
        .get_host_port_ipv4(REDIS_PORT)
        .await
        .expect("Redis mapped port");
    let redis_addr = format!("{host}:{redis_port}");
    let provider_port = free_port();
    let provider_shutdown = spawn_provider(provider_port).await;
    let mut first_seed = IdentitySeed::active("shared-rpm-key-one", 106);
    first_seed.apikey_limits.0 = 1;
    let mut second_seed = IdentitySeed::active("shared-rpm-key-two", 107);
    second_seed.apikey_limits.0 = 1;
    seed_identity_config(&redis_addr, provider_port, &first_seed).await;
    seed_identity_config(&redis_addr, provider_port, &second_seed).await;

    let port_one = free_port();
    let port_two = free_port();
    let mut one = spawn_gateway(
        port_one,
        free_port(),
        &redis_addr,
        "quota-v4-shared-rpm/one",
    );
    let mut two = spawn_gateway(
        port_two,
        free_port(),
        &redis_addr,
        "quota-v4-shared-rpm/two",
    );
    wait_for_health(port_one, &mut one.child).await;
    wait_for_health(port_two, &mut two.child).await;

    let (first, second) = tokio::join!(
        post_chat_response(port_one, first_seed.credential, 1),
        post_chat_response(port_two, second_seed.credential, 1),
    );
    assert_eq!(
        [response_status(&first), response_status(&second)],
        [Some(200), Some(200)]
    );
    wait_for_provider_requests(provider_port, 2).await;
    let _ = provider_shutdown.send(());
}

#[tokio::test]
async fn different_api_keys_hold_independent_concurrency_across_two_instances() {
    let _serial = E2E_LOCK.lock().await;
    let redis = GenericImage::new("redis", "7-alpine")
        .with_exposed_port(REDIS_PORT.tcp())
        .with_wait_for(WaitFor::message_on_stdout("Ready to accept connections"))
        .start()
        .await
        .expect("start Redis Testcontainer");
    let host = redis.get_host().await.expect("Redis host");
    let redis_port = redis
        .get_host_port_ipv4(REDIS_PORT)
        .await
        .expect("Redis mapped port");
    let redis_addr = format!("{host}:{redis_port}");
    let provider_port = free_port();
    let provider_shutdown = spawn_provider_with_config(
        provider_port,
        ProviderConfig {
            first_token_delay: Duration::from_secs(2),
            token_interval: Duration::from_millis(20),
            output_tokens: 2,
        },
    )
    .await;
    let mut first_seed = IdentitySeed::active("shared-user-key-one", 111);
    first_seed.apikey_limits.2 = 1;
    let mut second_seed = IdentitySeed::active("shared-user-key-two", 112);
    second_seed.apikey_limits.2 = 1;
    seed_identity_config(&redis_addr, provider_port, &first_seed).await;
    seed_identity_config(&redis_addr, provider_port, &second_seed).await;

    let port_one = free_port();
    let port_two = free_port();
    let mut one = spawn_gateway(
        port_one,
        free_port(),
        &redis_addr,
        "quota-v4-shared-user/one",
    );
    let mut two = spawn_gateway(
        port_two,
        free_port(),
        &redis_addr,
        "quota-v4-shared-user/two",
    );
    wait_for_health(port_one, &mut one.child).await;
    wait_for_health(port_two, &mut two.child).await;

    let first_credential = first_seed.credential.to_owned();
    let inflight = tokio::spawn(async move { post_chat_stream(port_one, &first_credential).await });
    wait_for_provider_active(provider_port, 1).await;
    assert_eq!(post_chat(port_two, second_seed.credential, 1).await, 200);
    assert_eq!(inflight.await.expect("inflight request task"), 200);
    assert_eq!(provider_requests(provider_port).await, 2);
    let _ = provider_shutdown.send(());
}

#[tokio::test]
async fn financial_limits_return_precise_402_without_calling_provider() {
    let _serial = E2E_LOCK.lock().await;
    let redis = GenericImage::new("redis", "7-alpine")
        .with_exposed_port(REDIS_PORT.tcp())
        .with_wait_for(WaitFor::message_on_stdout("Ready to accept connections"))
        .start()
        .await
        .expect("start Redis Testcontainer");
    let host = redis.get_host().await.expect("Redis host");
    let redis_port = redis
        .get_host_port_ipv4(REDIS_PORT)
        .await
        .expect("Redis mapped port");
    let redis_addr = format!("{host}:{redis_port}");
    let provider_port = free_port();
    let provider_shutdown = spawn_provider(provider_port).await;

    let mut quota = IdentitySeed::active("finance-quota-key", 201);
    quota.status = "quota_exceeded";
    let mut day = IdentitySeed::active("finance-day-key", 203);
    day.spend_limits.0 = 100;
    day.spent_today_cents = 100;
    let mut d7 = IdentitySeed::active("finance-d7-key", 204);
    d7.spend_limits.1 = 700;
    d7.spent_today_cents = 700;
    let mut d30 = IdentitySeed::active("finance-d30-key", 205);
    d30.spend_limits.2 = 3_000;
    d30.spent_today_cents = 3_000;
    let cases = [
        (
            quota,
            "quota_exceeded",
            "API key quota is exhausted; review or increase the API key quota before retrying",
        ),
        (
            day,
            "day_limit_reached",
            "API key daily spend limit reached; increase the limit or retry after it resets",
        ),
        (
            d7,
            "d7_limit_reached",
            "API key rolling 7-day spend limit reached; increase the limit or retry after usage falls below it",
        ),
        (
            d30,
            "d30_limit_reached",
            "API key rolling 30-day spend limit reached; increase the limit or retry after usage falls below it",
        ),
    ];
    for (seed, _, _) in &cases {
        seed_identity_config(&redis_addr, provider_port, seed).await;
    }

    let gateway_port = free_port();
    let mut gateway = spawn_gateway(
        gateway_port,
        free_port(),
        &redis_addr,
        "quota-v4-finance/all",
    );
    wait_for_health(gateway_port, &mut gateway.child).await;

    for (seed, code, message) in &cases {
        let response = post_chat_response(gateway_port, seed.credential, 1).await;
        assert_eq!(response_status(&response), Some(402), "case {code}");
        assert_eq!(
            response_json(&response),
            serde_json::json!({"error": {"message": message, "code": code}}),
            "case {code} must explain the exhausted financial resource precisely",
        );
    }
    assert_eq!(provider_requests(provider_port).await, 0);
    let _ = provider_shutdown.send(());
}

#[tokio::test]
async fn elastic_rpm_is_bounded_once_globally_not_per_instance() {
    let _serial = E2E_LOCK.lock().await;
    let redis = GenericImage::new("redis", "7-alpine")
        .with_exposed_port(REDIS_PORT.tcp())
        .with_wait_for(WaitFor::message_on_stdout("Ready to accept connections"))
        .start()
        .await
        .expect("start Redis Testcontainer");
    let host = redis.get_host().await.expect("Redis host");
    let redis_port = redis
        .get_host_port_ipv4(REDIS_PORT)
        .await
        .expect("Redis mapped port");
    let redis_addr = format!("{host}:{redis_port}");
    let provider_port = free_port();
    let provider_shutdown = spawn_provider(provider_port).await;
    let credential = "elastic-rpm-api-key";
    seed_identity(&redis_addr, credential, provider_port, 20, 2_000_000, 10).await;
    seed_rpm_pressure(&redis_addr, 20).await;

    let port_one = free_port();
    let port_two = free_port();
    let mut one = spawn_gateway(port_one, free_port(), &redis_addr, "quota-v4-elastic/one");
    let mut two = spawn_gateway(port_two, free_port(), &redis_addr, "quota-v4-elastic/two");
    wait_for_health(port_one, &mut one.child).await;
    wait_for_health(port_two, &mut two.child).await;

    assert_eq!(post_chat(port_one, credential, 1).await, 200);
    wait_for_provider_requests(provider_port, 1).await;
    assert_eq!(post_chat(port_two, credential, 1).await, 429);
    assert_eq!(provider_requests(provider_port).await, 1);
    let _ = provider_shutdown.send(());
}

#[tokio::test]
async fn redis_uncertainty_is_503_and_never_calls_provider() {
    let _serial = E2E_LOCK.lock().await;
    let redis = GenericImage::new("redis", "7-alpine")
        .with_exposed_port(REDIS_PORT.tcp())
        .with_wait_for(WaitFor::message_on_stdout("Ready to accept connections"))
        .start()
        .await
        .expect("start Redis Testcontainer");
    let host = redis.get_host().await.expect("Redis host");
    let redis_port = redis
        .get_host_port_ipv4(REDIS_PORT)
        .await
        .expect("Redis mapped port");
    let redis_addr = format!("{host}:{redis_port}");
    let provider_port = free_port();
    let provider_shutdown = spawn_provider(provider_port).await;
    let credential = "redis-fault-api-key";
    seed_identity(&redis_addr, credential, provider_port, 1, 2_000_000, 10).await;

    let gateway_port = free_port();
    let mut gateway = spawn_gateway(gateway_port, free_port(), &redis_addr, "quota-v4-fault/one");
    wait_for_health(gateway_port, &mut gateway.child).await;
    assert_eq!(post_chat(gateway_port, credential, 1).await, 200);
    wait_for_provider_requests(provider_port, 1).await;
    redis.stop().await.expect("stop Redis Testcontainer");

    let unavailable = post_chat_response(gateway_port, credential, 1).await;
    assert_eq!(response_status(&unavailable), Some(503));
    assert!(
        String::from_utf8_lossy(&unavailable).contains("quota_unavailable"),
        "coordination uncertainty must not be reported as business quota exhaustion"
    );
    assert_eq!(provider_requests(provider_port).await, 1);
    let _ = provider_shutdown.send(());
}

#[tokio::test]
async fn projected_limit_change_preserves_pending_usage_without_platform_sync() {
    let _serial = E2E_LOCK.lock().await;
    let redis = GenericImage::new("redis", "7-alpine")
        .with_exposed_port(REDIS_PORT.tcp())
        .with_wait_for(WaitFor::message_on_stdout("Ready to accept connections"))
        .start()
        .await
        .expect("start Redis Testcontainer");
    let host = redis.get_host().await.expect("Redis host");
    let redis_port = redis
        .get_host_port_ipv4(REDIS_PORT)
        .await
        .expect("Redis mapped port");
    let redis_addr = format!("{host}:{redis_port}");
    let provider_port = free_port();
    let provider_shutdown = spawn_provider(provider_port).await;
    let credential = "config-change-api-key";
    seed_identity(&redis_addr, credential, provider_port, 1, 2_000_000, 10).await;

    let gateway_port = free_port();
    let mut gateway = spawn_gateway(
        gateway_port,
        free_port(),
        &redis_addr,
        "quota-v4-config/one",
    );
    wait_for_health(gateway_port, &mut gateway.child).await;
    assert_eq!(post_chat(gateway_port, credential, 1).await, 200);
    wait_for_provider_requests(provider_port, 1).await;

    update_rpm_projection(&redis_addr, 2).await;
    tokio::time::sleep(Duration::from_millis(50)).await;
    assert_eq!(post_chat(gateway_port, credential, 1).await, 200);
    wait_for_quota_observed_requests(&redis_addr, 2).await;
    assert_eq!(post_chat(gateway_port, credential, 1).await, 429);
    assert_eq!(provider_requests(provider_port).await, 2);
    let _ = provider_shutdown.send(());
}

fn spawn_gateway(
    gateway_port: u16,
    metrics_port: u16,
    redis_addr: &str,
    instance_id: &str,
) -> GatewayProcess {
    let (platform_url, platform_task, reports) = spawn_platform_ack();
    let config_dir = tempfile::tempdir().expect("create Gateway fixture config directory");
    let config = GatewayFixtureConfig {
        gateway_port,
        metrics_port,
        redis_addr,
        instance_prefix: &instance_id.replace('/', "-"),
        usage_report_url: &platform_url,
        quota_sync_interval: "10ms",
        shutdown_timeout: "10s",
    }
    .write(config_dir.path());
    let child = Command::new(env!("CARGO_BIN_EXE_tclaw-gateway"))
        .kill_on_drop(true)
        .env_clear()
        .arg("--config")
        .arg(config)
        .spawn()
        .expect("spawn Gateway");
    GatewayProcess {
        child,
        platform_task,
        reports,
        _config_dir: config_dir,
    }
}

struct GatewayFixtureConfig<'a> {
    gateway_port: u16,
    metrics_port: u16,
    redis_addr: &'a str,
    instance_prefix: &'a str,
    usage_report_url: &'a str,
    quota_sync_interval: &'a str,
    shutdown_timeout: &'a str,
}

impl GatewayFixtureConfig<'_> {
    fn write(&self, directory: &Path) -> PathBuf {
        let mut options = fs::OpenOptions::new();
        options.write(true).create_new(true);
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            options.mode(0o600);
        }
        let callback_file = "callback-token";
        options
            .open(directory.join(callback_file))
            .expect("create callback token file")
            .write_all(b"quota-e2e-callback")
            .expect("write callback token");
        let config = serde_json::json!({
            "version": 1,
            "mode": "ai-gateway",
            "gateway": {
                "listen": format!("127.0.0.1:{}", self.gateway_port),
                "instance_prefix": self.instance_prefix,
                "quota_sync_interval": self.quota_sync_interval,
                "shutdown_timeout": self.shutdown_timeout,
            },
            "redis": {"addr": self.redis_addr},
            "control_plane": {
                "base_url": self.usage_report_url.strip_suffix("/usage/report").expect("fixture usage report URL"),
                "callback_token_file": callback_file,
                "usage_report_url": self.usage_report_url,
                "hydrate_enabled": false,
            },
            "log": {"level": "error"},
            "observability": {"metrics_listen": format!("127.0.0.1:{}", self.metrics_port)},
        });
        let path = directory.join("gateway.yaml");
        fs::write(&path, config.to_string()).expect("write Gateway fixture config");
        path
    }
}

// This fixture only acknowledges receipt. It does not model Platform settlement.
fn spawn_platform_ack() -> (String, JoinHandle<()>, Arc<AtomicUsize>) {
    let listener = StdTcpListener::bind("127.0.0.1:0").expect("bind Platform fixture");
    listener
        .set_nonblocking(true)
        .expect("nonblocking Platform fixture");
    let address = listener.local_addr().expect("Platform fixture address");
    let listener = TcpListener::from_std(listener).expect("Platform fixture listener");
    let reports = Arc::new(AtomicUsize::new(0));
    let counter = reports.clone();
    let task = tokio::spawn(async move {
        let mut connections = JoinSet::new();
        loop {
            tokio::select! {
                accepted = listener.accept() => {
                    let (stream, _) = accepted.expect("accept Platform fixture connection");
                    let counter = counter.clone();
                    connections.spawn(async move {
                        let service = service_fn(move |request: Request<Incoming>| {
                            let counter = counter.clone();
                            async move {
                                let valid_path = request.uri().path() == "/usage/report";
                                let body = request.into_body().collect().await;
                                let report = body.ok().and_then(|body| serde_json::from_slice::<usage_report::UsageReport>(&body.to_bytes()).ok());
                                let response = match report.filter(|r| valid_path && !r.request_id.is_empty()) {
                                    Some(report) => {
                                        counter.fetch_add(1, Ordering::SeqCst);
                                        Response::new(Full::new(Bytes::from(serde_json::json!({"recorded": true, "request_id": report.request_id}).to_string())))
                                    }
                                    None => Response::builder().status(StatusCode::BAD_REQUEST).body(Full::new(Bytes::new())).expect("invalid fixture response"),
                                };
                                Ok::<_, Infallible>(response)
                            }
                        });
                        let _ = hyper::server::conn::http1::Builder::new().serve_connection(TokioIo::new(stream), service).await;
                    });
                }
                Some(_) = connections.join_next(), if !connections.is_empty() => {}
            }
        }
    });
    (format!("http://{address}/usage/report"), task, reports)
}

async fn spawn_provider(port: u16) -> oneshot::Sender<()> {
    spawn_provider_with_config(port, ProviderConfig::default()).await
}

async fn spawn_provider_with_config(port: u16, config: ProviderConfig) -> oneshot::Sender<()> {
    let listener = TcpListener::bind(("127.0.0.1", port))
        .await
        .expect("bind mock provider");
    let (shutdown_tx, shutdown_rx) = oneshot::channel();
    tokio::spawn(async move {
        mock_llm_provider::listen(listener, config, async {
            let _ = shutdown_rx.await;
        })
        .await
        .expect("mock provider server");
    });
    shutdown_tx
}

async fn wait_for_provider_active(port: u16, expected: i64) {
    timeout(Duration::from_secs(2), async {
        loop {
            if provider_active(port).await == expected {
                return;
            }
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
    })
    .await
    .expect("mock provider did not reach expected active requests");
}

async fn wait_for_provider_requests(port: u16, expected: u64) {
    timeout(Duration::from_secs(2), async {
        loop {
            if provider_requests(port).await == expected {
                return;
            }
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
    })
    .await
    .expect("mock provider did not reach expected request count");
}

async fn provider_active(port: u16) -> i64 {
    provider_stats(port)
        .await
        .get("active")
        .and_then(serde_json::Value::as_i64)
        .expect("mock provider active stat")
}

async fn provider_requests(port: u16) -> u64 {
    provider_stats(port)
        .await
        .get("requests")
        .and_then(serde_json::Value::as_u64)
        .expect("mock provider request stat")
}

async fn provider_stats(port: u16) -> serde_json::Value {
    let request = "GET /debug/stats HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n";
    let response = raw_http_request(port, request)
        .await
        .expect("mock provider stats response");
    let body = response
        .windows(4)
        .position(|window| window == b"\r\n\r\n")
        .map(|index| &response[index + 4..])
        .expect("mock provider stats body");
    serde_json::from_slice(body).expect("decode mock provider stats")
}

async fn metrics_text(port: u16) -> String {
    let request = "GET /metrics HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n";
    String::from_utf8(
        raw_http_request(port, request)
            .await
            .expect("Gateway metrics response"),
    )
    .expect("Gateway metrics UTF-8")
}

async fn seed_identity(
    redis_addr: &str,
    credential: &str,
    provider_port: u16,
    rpm: i64,
    tpm: i64,
    concurrency: i64,
) {
    seed_identity_limits(
        redis_addr,
        credential,
        provider_port,
        (rpm, tpm, concurrency),
    )
    .await;
}

async fn seed_identity_limits(
    redis_addr: &str,
    credential: &str,
    provider_port: u16,
    apikey_limits: (i64, i64, i64),
) {
    let mut seed = IdentitySeed::active(credential, 42);
    seed.apikey_limits = apikey_limits;
    seed_identity_config(redis_addr, provider_port, &seed).await;
}

async fn seed_identity_config(redis_addr: &str, provider_port: u16, seed: &IdentitySeed<'_>) {
    let mut connection = redis_connection(redis_addr).await;
    let digest = Sha256::digest(seed.credential.as_bytes());
    let hash = digest
        .iter()
        .map(|byte| format!("{byte:02x}"))
        .collect::<String>();
    let _: () = connection
        .set(format!("rl:apikey:by_hash:{hash}"), seed.apikey_id)
        .await
        .expect("seed API key lookup");
    let fields = [
        ("status", seed.status.to_owned()),
        ("user_id", seed.user_id.to_string()),
        (
            "upstream_base_url",
            format!("http://127.0.0.1:{provider_port}"),
        ),
        ("upstream_api_key", "mock-provider-key".to_owned()),
        ("authorized_models", seed.authorized_models.to_owned()),
        ("rate_limit_contract_version", "2".to_owned()),
        ("rate_limit_version", "7".to_owned()),
        ("apikey_rpm_limit", seed.apikey_limits.0.to_string()),
        ("apikey_tpm_limit", seed.apikey_limits.1.to_string()),
        ("apikey_concurrency_limit", seed.apikey_limits.2.to_string()),
        ("day_limit_cents", seed.spend_limits.0.to_string()),
        ("d7_limit_cents", seed.spend_limits.1.to_string()),
        ("d30_limit_cents", seed.spend_limits.2.to_string()),
        ("generation", "1".to_owned()),
    ];
    let _: () = connection
        .hset_multiple(format!("rl:apikey:{}:cfg", seed.apikey_id), &fields)
        .await
        .expect("seed API key config");
    if seed.spent_today_cents > 0 {
        let today = chrono::Utc::now().format("%Y-%m-%d");
        let _: () = connection
            .hset(
                format!("rl:apikey:{}:spend:{today}", seed.apikey_id),
                "spent_cents",
                seed.spent_today_cents,
            )
            .await
            .expect("seed API key spend");
    }
}

async fn seed_rpm_pressure(redis_addr: &str, observed_requests: i64) {
    let mut connection = redis_connection(redis_addr).await;
    let now_ms = redis_time_ms(&mut connection).await;
    let second = now_ms / 1_000;
    let slot = second % 60;
    for state in ["rl:quota:apikey:42", "rl:quota:apikey:9"] {
        let observation = format!("observation:{slot}:");
        let fields = vec![
            ("generation".to_owned(), 7),
            (format!("{observation}at"), second),
            (format!("{observation}requests"), observed_requests),
        ];
        let _: () = connection
            .hset_multiple(state, &fields)
            .await
            .expect("seed observed RPM pressure");
    }
}

async fn seed_tpm_pressure(
    redis_addr: &str,
    observed_total: i64,
    observed_input: i64,
    reserved_total: i64,
) {
    let mut connection = redis_connection(redis_addr).await;
    let now_ms = redis_time_ms(&mut connection).await;
    let second = now_ms / 1_000;
    let slot = second % 60;
    for state in ["rl:quota:apikey:42", "rl:quota:apikey:9"] {
        let observation = format!("observation:{slot}:");
        let fields = vec![
            ("generation".to_owned(), 7),
            (format!("{observation}at"), second),
            (format!("{observation}total_tokens"), observed_total),
            (format!("{observation}input_tokens"), observed_input),
            (format!("{observation}requests"), 1),
        ];
        let _: () = connection
            .hset_multiple(state, &fields)
            .await
            .expect("seed observed TPM pressure");
        let grants = format!("{state}:grants");
        let expiry = format!("{state}:expiry");
        let _: () = connection
            .hset_multiple(
                &grants,
                &[
                    ("warm-owner:r", 0),
                    ("warm-owner:t", reserved_total),
                    ("warm-owner:c", 0),
                    ("warm-owner:or", 0),
                    ("warm-owner:ot", 0),
                    ("warm-owner:oc", 0),
                ],
            )
            .await
            .expect("seed warm owner grant");
        let _: () = redis::cmd("ZADD")
            .arg(&expiry)
            .arg(now_ms + 30_000)
            .arg("warm-owner")
            .query_async(&mut connection)
            .await
            .expect("seed warm owner expiry");
    }
}

async fn update_rpm_projection(redis_addr: &str, rpm: i64) {
    let mut connection = redis_connection(redis_addr).await;
    let fields = vec![
        ("rate_limit_version".to_owned(), "8".to_owned()),
        ("apikey_rpm_limit".to_owned(), rpm.to_string()),
        ("generation".to_owned(), "2".to_owned()),
    ];
    let _: () = connection
        .hset_multiple("rl:apikey:42:cfg", &fields)
        .await
        .expect("update authoritative quota projection");
    tokio::time::sleep(Duration::from_millis(20)).await;
    let _: i64 = redis::cmd("PUBLISH")
        .arg("apikey:invalidate")
        .arg(r#"{"apikey_id":42,"generation":2}"#)
        .query_async(&mut connection)
        .await
        .expect("publish API key invalidation");
}

async fn wait_for_quota_observed_requests(redis_addr: &str, expected: i64) {
    let mut connection = redis_connection(redis_addr).await;
    let reconciled = timeout(Duration::from_secs(10), async {
        loop {
            let observed: Option<i64> = connection
                .hget("rl:quota:apikey:42", "observed_requests_total")
                .await
                .expect("read observed quota requests");
            if observed.is_some_and(|value| value >= expected) {
                return;
            }
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
    })
    .await;
    if reconciled.is_err() {
        let state: std::collections::HashMap<String, String> = connection
            .hgetall("rl:quota:apikey:42")
            .await
            .expect("read quota state after reconciliation timeout");
        panic!("quota observation reconciliation timeout: {state:?}");
    }
}

async fn redis_connection(redis_addr: &str) -> redis::aio::MultiplexedConnection {
    let client = redis::Client::open(format!("redis://{redis_addr}")).expect("Redis client");
    timeout(Duration::from_secs(3), async {
        loop {
            match client.get_multiplexed_async_connection().await {
                Ok(connection) => return connection,
                Err(_) => tokio::time::sleep(Duration::from_millis(20)).await,
            }
        }
    })
    .await
    .expect("Redis connection readiness timeout")
}

async fn redis_time_ms(connection: &mut redis::aio::MultiplexedConnection) -> i64 {
    let (seconds, micros): (i64, i64) = redis::cmd("TIME")
        .query_async(connection)
        .await
        .expect("Redis TIME");
    seconds * 1_000 + micros / 1_000
}

async fn post_chat(port: u16, credential: &str, max_tokens: u32) -> u16 {
    response_status(&post_chat_response(port, credential, max_tokens).await)
        .expect("Gateway HTTP status")
}

async fn post_chat_response(port: u16, credential: &str, max_tokens: u32) -> Vec<u8> {
    post_chat_model_response(port, credential, "mock-model", max_tokens).await
}

async fn post_chat_model_response(
    port: u16,
    credential: &str,
    model: &str,
    max_tokens: u32,
) -> Vec<u8> {
    let body = format!(
        r#"{{"model":"{model}","messages":[{{"role":"user","content":"hello"}}],"max_tokens":{max_tokens},"stream":false}}"#
    );
    let request = format!(
        "POST /v1/chat/completions HTTP/1.1\r\nHost: localhost\r\nAuthorization: Bearer {credential}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
        body.len()
    );
    raw_http_request(port, &request)
        .await
        .expect("Gateway HTTP response")
}

async fn post_chat_with_content(
    port: u16,
    credential: &str,
    max_tokens: u32,
    content: &str,
) -> u16 {
    let body = format!(
        r#"{{"model":"mock-model","messages":[{{"role":"user","content":"{content}"}}],"max_tokens":{max_tokens},"stream":false}}"#
    );
    let request = format!(
        "POST /v1/chat/completions HTTP/1.1\r\nHost: localhost\r\nAuthorization: Bearer {credential}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
        body.len()
    );
    http_request(port, &request)
        .await
        .expect("Gateway HTTP response")
}

async fn post_chat_stream(port: u16, credential: &str) -> u16 {
    let body = r#"{"model":"mock-model","messages":[{"role":"user","content":"hold"}],"max_tokens":2,"stream":true}"#;
    let request = format!(
        "POST /v1/chat/completions HTTP/1.1\r\nHost: localhost\r\nAuthorization: Bearer {credential}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
        body.len()
    );
    http_request(port, &request)
        .await
        .expect("Gateway streaming HTTP response")
}

fn free_port() -> u16 {
    StdTcpListener::bind("127.0.0.1:0")
        .expect("reserve local port")
        .local_addr()
        .expect("reserved address")
        .port()
}

async fn wait_for_health(port: u16, child: &mut Child) {
    timeout(Duration::from_secs(10), async {
        loop {
            if let Some(status) = child.try_wait().expect("inspect Gateway process") {
                panic!("Gateway exited before health check: {status}");
            }
            if http_status(port, "/health").await == Some(200) {
                return;
            }
            tokio::time::sleep(Duration::from_millis(25)).await;
        }
    })
    .await
    .expect("Gateway health timeout");
}

async fn http_status(port: u16, path: &str) -> Option<u16> {
    let request = format!("GET {path} HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n");
    http_request(port, &request).await
}

async fn http_request(port: u16, request: &str) -> Option<u16> {
    let response = raw_http_request(port, request).await?;
    response_status(&response)
}

fn response_status(response: &[u8]) -> Option<u16> {
    let first_line = std::str::from_utf8(response).ok()?.lines().next()?;
    first_line.split_whitespace().nth(1)?.parse().ok()
}

fn response_json(response: &[u8]) -> serde_json::Value {
    let start = response
        .iter()
        .position(|byte| *byte == b'{')
        .expect("HTTP JSON body start");
    let end = response
        .iter()
        .rposition(|byte| *byte == b'}')
        .expect("HTTP JSON body end");
    let body = &response[start..=end];
    serde_json::from_slice(body).expect("HTTP response JSON")
}

async fn raw_http_request(port: u16, request: &str) -> Option<Vec<u8>> {
    let mut stream = TcpStream::connect(("127.0.0.1", port)).await.ok()?;
    stream.write_all(request.as_bytes()).await.ok()?;
    let mut response = Vec::new();
    stream.read_to_end(&mut response).await.ok()?;
    Some(response)
}
