use super::*;

const WAIT: Duration = Duration::from_secs(12);

fn gated_uploader(fail: bool) -> (GatedUploader, watch::Sender<bool>) {
    let (release, receiver) = watch::channel(false);
    (
        GatedUploader {
            reports: Arc::new(Mutex::new(Vec::new())),
            started: Arc::new(Notify::new()),
            release: receiver,
            fail,
        },
        release,
    )
}

async fn upload_started(uploader: &GatedUploader) {
    time::timeout(WAIT, uploader.started.notified())
        .await
        .expect("Platform upload started");
}

async fn first_data<B>(body: &mut ObservedBody<B>) -> Bytes
where
    B: Body<Data = Bytes> + Send + Unpin + 'static,
    B::Error: std::error::Error + Send + Sync + 'static,
{
    time::timeout(
        WAIT,
        std::future::poll_fn(|cx| Pin::new(&mut *body).poll_frame(cx)),
    )
    .await
    .expect("first body frame arrived")
    .expect("first body frame exists")
    .expect("first body frame succeeded")
    .into_data()
    .expect("data frame")
}

fn report_once(uploader: &CaptureUploader) -> UsageReport {
    let reports = uploader.0.lock().expect("reports mutex");
    assert_eq!(reports.len(), 1, "one logical usage report");
    reports[0].clone()
}

fn finalizer_with_drain(
    reporter: UsageReporter,
    drain: DrainController,
    request_id: &str,
) -> Finalizer {
    let mut registry = Registry::default();
    Finalizer::new(
        valid_snapshot(1, "sync-boundary-user", 1, 0),
        RequestMetadata {
            request_id: request_id.into(),
            trace_id: None,
            client_ip: String::new(),
            lyra_execution_id: String::new(),
            lyra_parent_request_id: String::new(),
        },
        "/v1/responses".into(),
        "gpt-public".into(),
        "gpt-public".into(),
        true,
        RequestStarted::now(),
        StatusCode::OK,
        reporter,
        Arc::new(Manager::new(ManagerConfig::new(request_id))),
        Permit::default(),
        Observability {
            metrics: Arc::new(GatewayMetrics::register(&mut registry)),
            token_metrics: Arc::new(TokenMetricsPool::register(
                &mut registry,
                TokenMetricsConfig::default(),
            )),
            drain: Some(drain),
        },
        None,
    )
}

#[tokio::test]
async fn gemini_and_responses_hold_success_tail_for_platform_ack() {
    let cases = [
        (
            "/v1beta/models/gemini-2.5-pro:streamGenerateContent",
            Bytes::from_static(b"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hello\"}]}}]}\n\n"),
            Bytes::from_static(b"data: {\"candidates\":[{\"finishReason\":\"STOP\"}]}\n\n"),
            Bytes::from_static(b"data: {\"modelVersion\":\"gemini-2.5-pro-001\",\"usageMetadata\":{\"promptTokenCount\":6,\"candidatesTokenCount\":2}}\n\n"),
            "gemini-2.5-pro-001",
            "promptTokenCount",
            6,
        ),
        (
            "/v1/responses",
            Bytes::from_static(b"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n"),
            Bytes::from_static(b"event: response.completed\ndata: {\"type\":\"response.completed\"}\n\n"),
            Bytes::from_static(b"data: {\"response\":{\"model\":\"gpt-4.1-2025\",\"usage\":{\"input_tokens\":6,\"output_tokens\":2}}}\n\n"),
            "gpt-4.1-2025",
            "input_tokens",
            6,
        ),
    ];

    for (path, first, terminal, usage, response_model, usage_key, usage_value) in cases {
        for fail in [false, true] {
            let (uploader, release) = gated_uploader(fail);
            let reporter = UsageReporter::new(uploader.clone());
            let request_id = format!("sync-{response_model}-{fail}");
            let mut body = ObservedBody::stream(
                QueuedBody(VecDeque::from([
                    first.clone(),
                    terminal.clone(),
                    usage.clone(),
                ])),
                gated_stream_finalizer(reporter.clone(), path, &request_id),
                Duration::from_secs(1),
            );
            assert_eq!(first_data(&mut body).await, first);
            let (frame_tx, mut frame_rx) = mpsc::unbounded_channel();
            let tail = tokio::spawn(async move {
                loop {
                    let frame = std::future::poll_fn(|cx| Pin::new(&mut body).poll_frame(cx)).await;
                    let ended = frame.is_none();
                    frame_tx.send(frame).expect("frame receiver remains open");
                    if ended {
                        break;
                    }
                }
            });
            upload_started(&uploader).await;
            tokio::task::yield_now().await;
            assert!(
                !tail.is_finished(),
                "terminal/EOF must wait for Platform ack"
            );
            assert!(
                matches!(frame_rx.try_recv(), Err(mpsc::error::TryRecvError::Empty)),
                "complete terminal and later usage frames must not precede ack"
            );
            let report = uploader
                .reports
                .lock()
                .unwrap()
                .first()
                .expect("upload report")
                .clone();
            assert_eq!(report.request_id, request_id);
            assert_eq!(report.response_model, response_model);
            assert_eq!(report.token_detail.usage[usage_key], usage_value);
            release.send(true).unwrap();
            if fail {
                let failed = time::timeout(WAIT, frame_rx.recv())
                    .await
                    .expect("failed ack observed")
                    .expect("body frame message exists")
                    .expect("body has not reached EOF");
                assert!(
                    failed.is_err(),
                    "failed ack must fail before terminal frame"
                );
                let reports = uploader.reports.lock().unwrap();
                assert!(reports.iter().all(|report| report.request_id == request_id));
            } else {
                for expected in [terminal.clone(), usage.clone()] {
                    let frame = time::timeout(WAIT, frame_rx.recv())
                        .await
                        .expect("acknowledged frame arrived")
                        .expect("frame message exists")
                        .expect("body has not reached EOF")
                        .expect("frame succeeds");
                    assert_eq!(frame.into_data().expect("data frame"), expected);
                }
            }
            assert!(
                time::timeout(WAIT, frame_rx.recv())
                    .await
                    .expect("body EOF arrived")
                    .expect("EOF message exists")
                    .is_none(),
                "EOF follows acknowledged frames or failed ack"
            );
            time::timeout(WAIT, tail)
                .await
                .expect("body task completed")
                .unwrap();
            assert!(matches!(
                frame_rx.try_recv(),
                Err(mpsc::error::TryRecvError::Disconnected)
            ));
            assert_eq!(reporter.pending(), 0);
        }
    }
}

#[tokio::test]
async fn tail_byte_limit_accepts_exactly_four_mib_and_rejects_one_more() {
    const LIMIT: usize = 4 << 20;
    let first = Bytes::from_static(b"data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n");
    let terminal = Bytes::from_static(b"data: [DONE]\n\n");
    for over in [0, 1] {
        let (reporter, uploader, drain, finalizer) =
            cancellation_drain_harness("tail-byte-limit", true);
        let padding = Bytes::from(vec![b'x'; LIMIT - terminal.len() + over]);
        let mut body = ObservedBody::stream(
            QueuedBody(VecDeque::from([
                first.clone(),
                terminal.clone(),
                padding.clone(),
            ])),
            finalizer,
            Duration::from_secs(1),
        );
        assert_eq!(first_data(&mut body).await, first);
        let result = if over == 0 {
            Some(
                time::timeout(WAIT, body.collect())
                    .await
                    .expect("tail completed"),
            )
        } else {
            let failed = time::timeout(
                WAIT,
                std::future::poll_fn(|cx| Pin::new(&mut body).poll_frame(cx)),
            )
            .await
            .expect("tail error arrived");
            assert!(
                matches!(failed, Some(Err(_))),
                "oversized tail must not release terminal"
            );
            let after_error = time::timeout(
                WAIT,
                std::future::poll_fn(|cx| Pin::new(&mut body).poll_frame(cx)),
            )
            .await
            .expect("post-error poll completed");
            assert!(
                after_error.is_none(),
                "terminal frames must remain hidden after body error"
            );
            None
        };
        if over == 0 {
            assert_eq!(result.unwrap().unwrap().to_bytes().len(), LIMIT);
        }
        let report = report_once(&uploader);
        assert_eq!(
            report.delivery_status,
            if over == 0 {
                "completed"
            } else {
                "interrupted"
            }
        );
        assert_eq!(
            report.status,
            if over == 0 {
                "success"
            } else {
                "stream_interrupted"
            }
        );
        assert_eq!(reporter.pending(), 0);
        assert_eq!(drain.status(reporter.pending()).upstream_body_drains, 0);
    }
}

#[tokio::test]
async fn tail_frame_limit_accepts_1024_and_rejects_1025() {
    let first = Bytes::from_static(b"data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n");
    let terminal = Bytes::from_static(b"data: [DONE]\n\n");
    for count in [1024, 1025] {
        let (reporter, uploader, drain, finalizer) =
            cancellation_drain_harness("tail-frame-limit", true);
        let mut frames = VecDeque::from([first.clone(), terminal.clone()]);
        frames.extend(std::iter::repeat_n(Bytes::new(), count - 1));
        let mut body = ObservedBody::stream(QueuedBody(frames), finalizer, Duration::from_secs(1));
        assert_eq!(first_data(&mut body).await, first);
        let result = if count == 1024 {
            Some(
                time::timeout(WAIT, body.collect())
                    .await
                    .expect("tail completed"),
            )
        } else {
            let failed = time::timeout(
                WAIT,
                std::future::poll_fn(|cx| Pin::new(&mut body).poll_frame(cx)),
            )
            .await
            .expect("tail error arrived");
            assert!(
                matches!(failed, Some(Err(_))),
                "extra frame must not release terminal"
            );
            let after_error = time::timeout(
                WAIT,
                std::future::poll_fn(|cx| Pin::new(&mut body).poll_frame(cx)),
            )
            .await
            .expect("post-error poll completed");
            assert!(
                after_error.is_none(),
                "terminal frames must remain hidden after body error"
            );
            None
        };
        if count == 1024 {
            assert_eq!(result.unwrap().unwrap().to_bytes(), terminal);
        }
        let report = report_once(&uploader);
        assert_eq!(
            report.delivery_status,
            if count == 1024 {
                "completed"
            } else {
                "interrupted"
            }
        );
        assert_eq!(reporter.pending(), 0);
        assert_eq!(drain.status(reporter.pending()).upstream_body_drains, 0);
    }
}

struct FrameQueueBody(VecDeque<Result<Frame<Bytes>, std::io::Error>>);

impl Body for FrameQueueBody {
    type Data = Bytes;
    type Error = std::io::Error;

    fn poll_frame(
        mut self: Pin<&mut Self>,
        _cx: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Self::Data>, Self::Error>>> {
        Poll::Ready(self.0.pop_front())
    }

    fn is_end_stream(&self) -> bool {
        self.0.is_empty()
    }
}

#[tokio::test]
async fn fragmented_responses_terminal_and_usage_wait_for_ack_with_empty_frame_and_trailers() {
    let (uploader, release) = gated_uploader(false);
    let reporter = UsageReporter::new(uploader.clone());
    let first =
        Bytes::from_static(b"data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n");
    let terminal_prefix =
        Bytes::from_static(b"event: response.completed\ndata: {\"type\":\"response.com");
    let terminal_suffix = Bytes::from_static(b"pleted\"}\n\n");
    let usage_prefix = Bytes::from_static(
        b"data: {\"response\":{\"model\":\"gpt-fragmented\",\"usage\":{\"input_",
    );
    let usage_suffix = Bytes::from_static(b"tokens\":9,\"output_tokens\":4}}}\n\n");
    let mut trailers = HeaderMap::new();
    trailers.insert("x-upstream-trailer", HeaderValue::from_static("present"));
    let frames = VecDeque::from([
        Ok(Frame::data(first.clone())),
        Ok(Frame::data(terminal_prefix.clone())),
        Ok(Frame::data(terminal_suffix.clone())),
        Ok(Frame::data(usage_prefix.clone())),
        Ok(Frame::data(usage_suffix.clone())),
        Ok(Frame::data(Bytes::new())),
        Ok(Frame::trailers(trailers)),
    ]);
    let mut body = ObservedBody::stream(
        FrameQueueBody(frames),
        gated_stream_finalizer(reporter.clone(), "/v1/responses", "fragmented-responses"),
        Duration::from_secs(1),
    );
    assert_eq!(first_data(&mut body).await, first);
    let visible_prefix = first_data(&mut body).await;
    assert_eq!(visible_prefix, terminal_prefix);
    assert!(
        !visible_prefix.ends_with(b"\n\n"),
        "no complete terminal event before ack"
    );
    let (frame_tx, mut frame_rx) = mpsc::unbounded_channel();
    let pending = tokio::spawn(async move {
        loop {
            let frame = std::future::poll_fn(|cx| Pin::new(&mut body).poll_frame(cx)).await;
            let ended = frame.is_none();
            frame_tx.send(frame).expect("frame receiver remains open");
            if ended {
                break;
            }
        }
    });
    upload_started(&uploader).await;
    assert!(!pending.is_finished());
    assert!(
        matches!(frame_rx.try_recv(), Err(mpsc::error::TryRecvError::Empty)),
        "terminal suffix, usage, trailer, and EOF must wait for ack"
    );
    let report = uploader.reports.lock().unwrap()[0].clone();
    assert_eq!(report.response_model, "gpt-fragmented");
    assert_eq!(report.token_detail.usage["input_tokens"], 9);
    assert_eq!(report.token_detail.usage["output_tokens"], 4);
    release.send(true).unwrap();
    for expected in [terminal_suffix, usage_prefix, usage_suffix, Bytes::new()] {
        let frame = time::timeout(WAIT, frame_rx.recv())
            .await
            .expect("frame delivered after ack")
            .expect("frame message exists")
            .expect("body has not reached EOF")
            .expect("body frame succeeds");
        assert_eq!(frame.into_data().expect("data frame"), expected);
    }
    let trailer = time::timeout(WAIT, frame_rx.recv())
        .await
        .expect("trailer delivered after ack")
        .expect("trailer message exists")
        .expect("body has not reached EOF")
        .expect("trailer frame succeeds")
        .into_trailers()
        .expect("trailer frame");
    assert_eq!(trailer["x-upstream-trailer"], "present");
    assert!(
        time::timeout(WAIT, frame_rx.recv())
            .await
            .expect("EOF delivered after trailer")
            .expect("EOF message exists")
            .is_none(),
        "no data follows trailers"
    );
    time::timeout(WAIT, pending)
        .await
        .expect("body task completed")
        .unwrap();
    assert!(
        matches!(
            frame_rx.try_recv(),
            Err(mpsc::error::TryRecvError::Disconnected)
        ),
        "no extra frame after EOF"
    );
    assert_eq!(reporter.pending(), 0);
}

#[tokio::test]
async fn missing_terminal_and_upstream_error_preserve_native_usage_without_success_tail() {
    let first = Bytes::from_static(b"data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n");
    let usage = Bytes::from_static(b"data: {\"model\":\"gpt-native\",\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":3}}\n\n");
    for upstream_error in [false, true] {
        let (reporter, uploader, drain, finalizer) =
            cancellation_drain_harness("missing-terminal-or-error", true);
        let mut frames = VecDeque::from([
            Ok(Frame::data(first.clone())),
            Ok(Frame::data(usage.clone())),
        ]);
        if upstream_error {
            frames.push_back(Err(std::io::Error::other("upstream disconnected")));
        }
        let mut body =
            ObservedBody::stream(FrameQueueBody(frames), finalizer, Duration::from_secs(1));
        assert_eq!(first_data(&mut body).await, first);
        let result = time::timeout(WAIT, body.collect())
            .await
            .expect("body completed");
        assert!(
            result.is_err(),
            "stream cannot finish successfully without terminal"
        );
        let report = report_once(&uploader);
        assert_eq!(report.response_model, "gpt-native");
        assert_eq!(report.token_detail.usage["prompt_tokens"], 11);
        assert_eq!(report.token_detail.usage["completion_tokens"], 3);
        assert_eq!(report.delivery_status, "interrupted");
        assert_eq!(
            report.status,
            if upstream_error {
                "transport_error"
            } else {
                "stream_interrupted"
            }
        );
        assert_eq!(reporter.pending(), 0);
        assert_eq!(drain.status(reporter.pending()).upstream_body_drains, 0);
    }
}

#[tokio::test]
async fn idle_timeout_after_native_usage_reports_interruption_and_errors_body() {
    let (reporter, uploader, drain, finalizer) =
        cancellation_drain_harness("idle-after-usage", true);
    let (sender, receiver) = mpsc::unbounded_channel();
    let mut body =
        ObservedBody::stream(ChannelBody(receiver), finalizer, Duration::from_millis(20));
    let first =
        Bytes::from_static(b"data: {\"model\":\"gpt-idle\",\"usage\":{\"prompt_tokens\":13}}\n\n");
    sender.send(first.clone()).unwrap();
    assert_eq!(first_data(&mut body).await, first);
    let result = time::timeout(WAIT, body.collect())
        .await
        .expect("idle timeout completed");
    assert!(result.is_err());
    drop(sender);
    let report = report_once(&uploader);
    assert_eq!(report.response_model, "gpt-idle");
    assert_eq!(report.token_detail.usage["prompt_tokens"], 13);
    assert_eq!(report.status, "idle_timeout");
    assert_eq!(report.delivery_status, "interrupted");
    assert_eq!(reporter.pending(), 0);
    assert_eq!(drain.status(reporter.pending()).upstream_body_drains, 0);
}

async fn drain_settled(drain: &DrainController, reporter: &UsageReporter) {
    time::timeout(WAIT, async {
        loop {
            let status = drain.status(reporter.pending());
            if status.upstream_body_drains == 0 && reporter.pending() == 0 {
                break;
            }
            tokio::task::yield_now().await;
        }
    })
    .await
    .expect("background report and drain settled");
}

#[tokio::test]
async fn embeddings_headers_wait_for_ack_and_cancelled_parent_still_reports() {
    for mode in ["success", "failure", "cancel"] {
        let response = json!({
            "object":"list", "model":"embedding-native", "data":[{"embedding":[0.1,0.2],"index":0}],
            "usage":{"prompt_tokens":5,"total_tokens":5}
        });
        let harness = managed_search_harness("embedding-public", vec![json_reply(response)]).await;
        let (uploader, release) = gated_uploader(mode == "failure");
        let reporter = UsageReporter::new(uploader.clone());
        let drain = DrainController::new();
        let mut engine = harness.engine.with_drain(drain.clone());
        engine.reporter = reporter.clone();
        let request_id = format!("embeddings-{mode}");
        let pending = tokio::spawn(async move {
            engine
                .handle(managed_search_request(
                    "/v1/embeddings",
                    &request_id,
                    json!({"model":"embedding-public","input":"hello"}),
                ))
                .await
        });
        upload_started(&uploader).await;
        assert!(
            !pending.is_finished(),
            "non-stream headers must wait for ack"
        );
        let response = if mode == "cancel" {
            pending.abort();
            let _ = pending.await;
            release.send(true).unwrap();
            None
        } else {
            release.send(true).unwrap();
            Some(
                time::timeout(WAIT, pending)
                    .await
                    .expect("ack and response")
                    .unwrap(),
            )
        };
        if let Some(response) = response {
            if mode == "success" {
                assert_eq!(response.status(), StatusCode::OK);
                let body = response.into_body().collect().await.unwrap().to_bytes();
                assert_eq!(
                    serde_json::from_slice::<Value>(&body).unwrap()["model"],
                    "embedding-native"
                );
            } else {
                assert_eq!(response.status(), StatusCode::BAD_GATEWAY);
                let body = response.into_body().collect().await.unwrap().to_bytes();
                assert_eq!(
                    serde_json::from_slice::<Value>(&body).unwrap()["error"]["code"],
                    "usage_report_failed"
                );
            }
        }
        drain_settled(&drain, &reporter).await;
        let reports = uploader.reports.lock().unwrap();
        assert!(!reports.is_empty());
        assert!(
            reports
                .iter()
                .all(|report| report.request_id == format!("embeddings-{mode}"))
        );
        assert_eq!(reports[0].response_model, "embedding-native");
        assert_eq!(reports[0].token_detail.usage["prompt_tokens"], 5);
    }
}

#[tokio::test]
async fn cancelling_constructed_early_rejection_keeps_platform_report_alive() {
    let (uploader, release) = gated_uploader(false);
    let reporter = UsageReporter::new(uploader.clone());
    let drain = DrainController::new();
    let mut registry = Registry::default();
    let observability = Observability {
        metrics: Arc::new(GatewayMetrics::register(&mut registry)),
        token_metrics: Arc::new(TokenMetricsPool::register(
            &mut registry,
            TokenMetricsConfig::default(),
        )),
        drain: Some(drain.clone()),
    };
    let quota = Arc::new(Manager::new(ManagerConfig::new("early-rejection-cancel")));
    let snapshot = valid_snapshot(1, "early-rejection-user", 1, 0);
    let metadata = RequestMetadata {
        request_id: "early-rejection-cancel".into(),
        trace_id: None,
        client_ip: String::new(),
        lyra_execution_id: String::new(),
        lyra_parent_request_id: String::new(),
    };
    let pending = tokio::spawn(async move {
        reported_error_response(
            &snapshot,
            &metadata,
            "/v1/responses",
            RequestStarted::now(),
            StatusCode::PAYMENT_REQUIRED,
            "payment required",
            "payment_required",
            &reporter,
            &quota,
            &observability,
        )
        .await
    });
    upload_started(&uploader).await;
    assert_eq!(drain.status(0).upstream_body_drains, 1);
    pending.abort();
    let _ = pending.await;
    release.send(true).unwrap();
    time::timeout(WAIT, async {
        loop {
            if drain.status(0).upstream_body_drains == 0 {
                break;
            }
            tokio::task::yield_now().await;
        }
    })
    .await
    .expect("detached rejection report finished");
    let reports = uploader.reports.lock().unwrap();
    assert_eq!(reports.len(), 1);
    assert_eq!(reports[0].request_id, "early-rejection-cancel");
    assert_eq!(reports[0].delivery_status, "unknown");
}

#[tokio::test]
async fn dropping_body_during_failed_ack_keeps_report_and_drain_accounted() {
    let (uploader, release) = gated_uploader(true);
    let reporter = UsageReporter::new(uploader.clone());
    let drain = DrainController::new();
    let first =
        Bytes::from_static(b"data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n");
    let terminal = Bytes::from_static(
        b"event: response.completed\ndata: {\"type\":\"response.completed\"}\n\n",
    );
    let mut body = ObservedBody::stream(
        QueuedBody(VecDeque::from([first.clone(), terminal])),
        finalizer_with_drain(reporter.clone(), drain.clone(), "failed-ack-drop"),
        Duration::from_secs(1),
    );
    assert_eq!(first_data(&mut body).await, first);
    let pending = tokio::spawn(async move { body.collect().await });
    upload_started(&uploader).await;
    assert_eq!(drain.status(reporter.pending()).upstream_body_drains, 1);
    pending.abort();
    let _ = pending.await;
    assert!(drain.status(reporter.pending()).upstream_body_drains >= 1);
    release.send(true).unwrap();
    drain_settled(&drain, &reporter).await;
    let reports = uploader.reports.lock().unwrap();
    assert!(!reports.is_empty());
    assert!(
        reports
            .iter()
            .all(|report| report.request_id == "failed-ack-drop")
    );
    assert_eq!(drain.status(reporter.pending()).usage_report_failures, 1);
}
