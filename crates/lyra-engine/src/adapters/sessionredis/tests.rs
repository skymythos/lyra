use super::*;
use std::sync::Arc;

#[test]
fn keys_match_fixed_go_hash_tag_and_scope_isolation() {
    let reference = SessionRef {
        scope_id: "apikey:one".into(),
        session_id: "session".into(),
        turn_id: "root".into(),
        ..Default::default()
    };
    assert_eq!(
        keys(&reference).0,
        format!("lyra:session:{{{}}}:root", digest("apikey:one", "session"))
    );
    assert_ne!(
        digest("apikey:one", "session"),
        digest("apikey:two", "session")
    );
    assert_ne!(digest("a\0b", "c"), digest("a", "b\0c\0"));
}

#[tokio::test(start_paused = true)]
async fn startup_probe_recovers_from_refused_connections_within_one_deadline() {
    let start = tokio::time::Instant::now();
    let mut calls = 0;
    let result = probe_session_store(async || {
        calls += 1;
        if calls < 3 {
            Err(std::io::Error::from(std::io::ErrorKind::ConnectionRefused).into())
        } else {
            Ok("PONG".into())
        }
    })
    .await;
    assert_eq!(result, Ok(()));
    assert_eq!(calls, 3);
    assert_eq!(start.elapsed(), Duration::from_millis(300));
}

#[tokio::test(start_paused = true)]
async fn startup_probe_rejects_permanent_errors_and_caps_network_wait() {
    let mut calls = 0;
    let result = probe_session_store(async || {
        calls += 1;
        Err(std::io::Error::from(std::io::ErrorKind::PermissionDenied).into())
    })
    .await;
    assert_eq!(result, Err(EngineError::SessionStoreUnavailable));
    assert_eq!(calls, 1);

    let start = tokio::time::Instant::now();
    let result = probe_session_store(async || std::future::pending().await).await;
    assert_eq!(result, Err(EngineError::SessionStoreUnavailable));
    assert_eq!(start.elapsed(), Duration::from_secs(3));
    let mut failures = 0;
    let result = probe_session_store(async || {
        failures += 1;
        Err(std::io::Error::from(std::io::ErrorKind::ConnectionReset).into())
    })
    .await;
    assert_eq!(result, Err(EngineError::SessionStoreUnavailable));
    assert_eq!(failures, 6);
}

fn redis_fixture(name: &str) -> std::path::PathBuf {
    std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../.local/lyra-test")
        .join(name)
}

#[tokio::test]
#[ignore = "requires a disposable Redis URL file"]
async fn real_redis_claim_race_parent_immutability_and_client_owner_fence() {
    let url = std::fs::read_to_string(redis_fixture("redis-url")).unwrap();
    let store = Arc::new(RedisStore::new(url.trim()).unwrap());
    store.check_ready().await.unwrap();
    let root = SessionRef {
        scope_id: "apikey:one".into(),
        session_id: format!("fixture-{}", std::process::id()),
        turn_id: "root".into(),
        ..Default::default()
    };
    let mut tasks = Vec::new();
    for _ in 0..20 {
        let store = store.clone();
        let root = root.clone();
        tasks.push(tokio::spawn(async move {
            store.claim(RunContext::default(), root).await
        }));
    }
    let mut winners = 0;
    for task in tasks {
        match task.await.unwrap() {
            Ok(_) => winners += 1,
            Err(error) => assert_eq!(error, EngineError::SessionConflict),
        }
    }
    assert_eq!(winners, 1);
    let mut child = root.clone();
    child.turn_id = "child".into();
    child.parent_turn_id = "root".into();
    assert_eq!(
        store
            .claim(RunContext::default(), child.clone())
            .await
            .unwrap_err(),
        EngineError::SessionParentUnavailable
    );
    let finished = SessionRecord {
        status: "succeeded".into(),
        model: "model-a".into(),
        ..Default::default()
    };
    store
        .finish(RunContext::default(), root.clone(), finished.clone())
        .await
        .unwrap();
    assert_eq!(
        store
            .finish(RunContext::default(), root.clone(), finished)
            .await
            .unwrap_err(),
        EngineError::SessionStoreUnavailable
    );
    assert_eq!(
        store
            .claim(RunContext::default(), child)
            .await
            .unwrap()
            .model,
        "model-a"
    );
    assert_client_owner_fence(&store, root.scope_id, root.session_id).await;
}
async fn assert_client_owner_fence(store: &RedisStore, scope_id: String, session_id: String) {
    let reference = ClientSessionRef {
        version: 1,
        scope_id,
        session_id,
    };
    store
        .claim_client(
            RunContext::default(),
            reference.clone(),
            "owner".into(),
            Duration::from_secs(1),
        )
        .await
        .unwrap();
    assert_eq!(
        store
            .claim_client(
                RunContext::default(),
                reference.clone(),
                "other".into(),
                Duration::from_secs(1)
            )
            .await
            .unwrap_err(),
        EngineError::SessionConflict
    );
    let binding = ClientSessionRecord {
        status: "succeeded".into(),
        model: "model-b".into(),
        ..Default::default()
    };
    assert_eq!(
        store
            .finish_client(
                RunContext::default(),
                reference.clone(),
                "other".into(),
                binding.clone()
            )
            .await
            .unwrap_err(),
        EngineError::SessionStoreUnavailable
    );
    store
        .finish_client(
            RunContext::default(),
            reference.clone(),
            "owner".into(),
            binding,
        )
        .await
        .unwrap();
    assert_eq!(
        store
            .claim_client(
                RunContext::default(),
                reference,
                "next".into(),
                Duration::from_secs(1)
            )
            .await
            .unwrap()
            .model,
        "model-b"
    );
}

#[tokio::test]
#[ignore = "requires a disposable TLS Redis URL file and CA certificate"]
async fn real_redis_tls_accepts_trusted_root_and_rejects_untrusted_certificate() {
    let _ = rustls::crypto::aws_lc_rs::default_provider().install_default();
    let url = std::fs::read_to_string(redis_fixture("redis-tls-url")).unwrap();
    let certificate = std::fs::read(redis_fixture("redis-ca.pem")).unwrap();
    let store = RedisStore::with_root_certificate(url.trim(), certificate).unwrap();
    store.check_ready().await.unwrap();
    let reference = ClientSessionRef {
        version: 1,
        scope_id: "apikey:tls".into(),
        session_id: format!("fixture-{}", std::process::id()),
    };
    store
        .claim_client(
            RunContext::default(),
            reference.clone(),
            "owner".into(),
            Duration::from_secs(60),
        )
        .await
        .unwrap();
    let binding = ClientSessionRecord {
        status: "succeeded".into(),
        model: "claude".into(),
        protocol: "anthropic_messages".into(),
        ..Default::default()
    };
    store
        .finish_client(
            RunContext::default(),
            reference.clone(),
            "owner".into(),
            binding,
        )
        .await
        .unwrap();
    assert_eq!(
        store
            .claim_client(
                RunContext::default(),
                reference.clone(),
                "next".into(),
                Duration::from_secs(60)
            )
            .await
            .unwrap()
            .model,
        "claude"
    );
    let untrusted = RedisStore::new(url.trim()).unwrap();
    assert_eq!(
        untrusted
            .claim_client(
                RunContext::default().with_timeout(Duration::from_secs(1)),
                reference,
                "untrusted".into(),
                Duration::from_secs(60)
            )
            .await
            .unwrap_err(),
        EngineError::SessionStoreUnavailable
    );
}
