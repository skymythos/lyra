//! Verify lifecycle, cancellation drain, and failure usage through the public Engine entry point; substitutes replace only I/O.
use super::content::TestContentWriter;
use super::*;
use async_trait::async_trait;
use futures_util::{FutureExt, future::BoxFuture};
use serde_json::json;
use std::{
    collections::BTreeMap,
    sync::{
        Arc, Mutex,
        atomic::{AtomicUsize, Ordering},
    },
};

mod empty_search;

#[derive(Default)]
struct Log {
    records: Mutex<Vec<(Execution, Event)>>,
    fail_at: Option<usize>,
}
#[async_trait]
impl Journal for Log {
    async fn record(&self, _: RunContext, e: Execution, event: Event) -> Result<(), EngineError> {
        let mut entries = self.records.lock().unwrap();
        if self.fail_at == Some(entries.len() + 1) {
            return Err(EngineError::Journal("unavailable".into()));
        }
        entries.push((e, event));
        Ok(())
    }
}
struct Script(
    Arc<dyn Fn(RunContext, Invocation) -> BoxFuture<'static, InvocationOutcome> + Send + Sync>,
);
#[async_trait]
impl ModelInvoker for Script {
    async fn invoke(&self, ctx: RunContext, i: Invocation) -> InvocationOutcome {
        (self.0)(ctx, i).await
    }
}
fn engine<F, Fut>(script: F) -> (Engine, Arc<Log>)
where
    F: Fn(RunContext, Invocation) -> Fut + Send + Sync + 'static,
    Fut: std::future::Future<Output = InvocationOutcome> + Send + 'static,
{
    let journal = Arc::new(Log::default());
    (engine_with(script, journal.clone()), journal)
}
fn engine_with<F, Fut>(script: F, journal: Arc<Log>) -> Engine
where
    F: Fn(RunContext, Invocation) -> Fut + Send + Sync + 'static,
    Fut: std::future::Future<Output = InvocationOutcome> + Send + 'static,
{
    let counter = AtomicUsize::new(0);
    Engine::new(
        Arc::new(Script(Arc::new(move |ctx, i| script(ctx, i).boxed()))),
        journal,
        Arc::new(move || Ok(format!("id-{}", counter.fetch_add(1, Ordering::SeqCst)))),
        Arc::new(chrono::Utc::now),
    )
}
fn response(output: &str) -> InvocationOutcome {
    InvocationOutcome {
        response: ModelResponse {
            output: output.into(),
            usage: Usage {
                provider: "provider".into(),
                native: json!({"tokens":9_007_199_254_740_993_u64}),
            },
            ..ModelResponse::default()
        },
        error: None,
    }
}
fn failed(error: EngineError) -> InvocationOutcome {
    InvocationOutcome {
        error: Some(error),
        ..response("")
    }
}
fn composition(count: usize) -> RunRequest {
    RunRequest {
        execution_id: "execution".into(),
        input: "private question".into(),
        plan: Plan {
            mode: "composition_v1".into(),
            composition_mode: true,
            candidate_models: (0..count).map(|i| format!("model-{i}")).collect(),
            synthesizer_model: "synth".into(),
            budget: Budget {
                max_attempts: count + 1,
                max_parallel_panels: count.min(2),
            },
            ..Plan::default()
        },
        ..RunRequest::default()
    }
}
fn research() -> RunRequest {
    RunRequest {
        execution_id: "research".into(),
        input: "question".into(),
        plan: Plan {
            mode: PLAN_MODE_ACCURACY_RESEARCH_V2.into(),
            researcher_models: vec!["a".into(), "b".into(), "c".into()],
            verifier_model: "verify".into(),
            synthesizer_model: "synth".into(),
            quorum: 2,
            budget: Budget {
                max_attempts: 8,
                max_parallel_panels: 3,
            },
            prompts: RolePrompts {
                researcher: "research".into(),
                verifier: "verify".into(),
                synthesizer: "synthesize".into(),
            },
            ..Plan::default()
        },
        ..RunRequest::default()
    }
}
fn auto_request() -> RunRequest {
    let candidates = (0..3)
        .map(|i| CandidateModel {
            model: format!("model-{i}"),
            api_protocols: Some(vec!["openai_chat_completions".into()]),
            modality_input: Some(vec!["text".into()]),
            modality_output: Some(vec!["text".into()]),
            capabilities: (i == 0).then(|| vec!["coding".into()]),
            ..CandidateModel::default()
        })
        .collect::<Vec<_>>();
    let protocols = candidates
        .iter()
        .map(|c| (c.model.clone(), "openai_chat_completions".into()))
        .collect();
    RunRequest {
        execution_id: "auto".into(),
        input: "question".into(),
        max_output_tokens: 512,
        attempt_protocols: Some(protocols),
        native_request: json!({"messages":[{"role":"user","content":"question"}]}),
        plan: Plan {
            mode: PLAN_MODE_AUTO_V1.into(),
            budget: Budget {
                max_attempts: 3,
                max_parallel_panels: 0,
            },
            auto: Some(AutoPlan {
                schema_version: 5,
                candidate_source: "workspace_available".into(),
                candidate_snapshot_hash: auto_candidate_hash(&candidates),
                candidate_models: candidates,
                router_model: "model-0".into(),
                router_models: BTreeMap::from([(
                    "openai_chat_completions".into(),
                    "model-0".into(),
                )]),
                api_protocol: "openai_chat_completions".into(),
                router_prompt: "Classify".into(),
                routing_policy: Some(RoutingPolicy {
                    version: 1,
                    profile: "balanced".into(),
                    fallback_enabled: true,
                    session_affinity_enabled: true,
                }),
                ..AutoPlan::default()
            }),
            ..Plan::default()
        },
        ..RunRequest::default()
    }
}
fn auto_candidate_hash(candidates: &[CandidateModel]) -> String {
    use sha2::Digest;
    let encoded = super::auto::candidate_json(candidates).unwrap();
    sha2::Sha256::digest(encoded.as_bytes())
        .iter()
        .map(|b| format!("{b:02x}"))
        .collect()
}
const TASK: &str = r#"{"task_type":"coding","difficulty":"high","continuity":"new_task","preferred_capabilities":["coding"],"uncertainty":"low"}"#;
#[tokio::test]
async fn complete_execution_keeps_attempt_usage_and_ordered_safe_facts() {
    let (e, j) = engine(|_, i| async move { response(&i.role.to_string()) });
    let result = e.run(RunContext::default(), composition(2)).await;
    assert_eq!(result.error, None);
    assert_eq!(result.result.execution.status, Status::Completed);
    assert_eq!(result.result.execution.attempts.len(), 3);
    assert!(
        result
            .result
            .execution
            .attempts
            .iter()
            .all(|a| a.usage.native["tokens"] == 9_007_199_254_740_993_u64)
    );
    let records = j.records.lock().unwrap();
    for (index, (_, event)) in records.iter().enumerate() {
        assert_eq!(event.sequence, index as u64 + 1)
    }
    assert!(
        !serde_json::to_string(&records.iter().map(|(e, _)| e).collect::<Vec<_>>())
            .unwrap()
            .contains("private question")
    );
}
#[tokio::test]
async fn no_candidates_calls_only_synthesizer() {
    let (e, _) = engine(|_, i| async move {
        assert_eq!(i.role, Role::Synthesizer);
        assert!(i.panel_outputs.is_empty());
        response("direct")
    });
    let out = e.run(RunContext::default(), composition(0)).await;
    assert_eq!(out.error, None);
    assert_eq!(out.result.output, "direct");
}
#[tokio::test]
async fn failed_panel_degrades_and_keeps_usage() {
    let (e, _) = engine(|_, i| async move {
        if i.model == "model-0" {
            failed(EngineError::Invocation("secret".into()))
        } else {
            response("ok")
        }
    });
    let out = e.run(RunContext::default(), composition(2)).await;
    assert_eq!(out.error, None);
    assert_eq!(out.result.execution.status, Status::Degraded);
    assert_eq!(
        out.result.execution.attempts[0].status,
        AttemptStatus::Failed
    );
    assert!(!out.result.execution.attempts[0].usage.native.is_null());
}
#[tokio::test]
async fn empty_candidates_keep_usage_but_never_enter_synthesis_or_its_sources() {
    for all_empty in [true, false] {
        let (engine, _) = engine(move |_, input| async move {
            input
                .content_capture
                .as_ref()
                .unwrap()
                .record_request(&json!({"model":input.model}));
            match input.model.as_str() {
                "model-0" => {
                    let mut result = response("");
                    result.response.reasoning = "private reasoning".into();
                    result.response.responses_incomplete_details =
                        Some(json!({"reason":"max_output_tokens"}));
                    result.response.usage.native = json!({"output_tokens":512,"output_tokens_details":{"reasoning_tokens":512}});
                    result
                }
                "model-1" if all_empty => response(" \t\n\u{3000}"),
                "model-1" => response(" valid answer\n"),
                "synth" => {
                    assert!(!all_empty);
                    assert_eq!(input.panel_outputs, [" valid answer\n"]);
                    response("final")
                }
                _ => unreachable!(),
            }
        });
        let writer = Arc::new(TestContentWriter::default());
        let request = RunRequest {
            capture_api_key_id: Some(7),
            capture_original_request: Some(Arc::new(json!({"model":"lyra/dual"}))),
            ..composition(2)
        };
        let out = engine
            .with_content_writer(writer.clone())
            .run(RunContext::default(), request)
            .await;
        let execution = out.result.execution;
        let first = &execution.attempts[0];
        assert_eq!(first.status, AttemptStatus::Failed);
        assert_eq!(
            first.usage.native["output_tokens_details"]["reasoning_tokens"],
            512
        );
        let rows = writer.0.lock().unwrap();
        if all_empty {
            assert_eq!(out.error, Some(EngineError::QuorumNotMet));
            assert_eq!(execution.status, Status::Failed);
            assert_eq!(execution.attempts.len(), 2);
            assert_eq!(execution.attempts[1].status, AttemptStatus::Failed);
            assert!(rows.is_empty());
        } else {
            assert_eq!(out.error, None);
            assert_eq!(execution.status, Status::Degraded);
            assert_eq!(rows.len(), 2);
            let sources = rows[1].candidates.as_ref().unwrap();
            assert_eq!(sources.len(), 1);
            assert_eq!(sources[0].identity.request_id, execution.attempts[1].id);
            assert_eq!(sources[0].output, " valid answer\n");
        }
    }
}

#[tokio::test]
async fn empty_incomplete_synthesis_is_not_a_successful_native_response() {
    let (engine, _) = engine(|_, input| async move {
        assert_eq!(input.role, Role::Synthesizer);
        assert!(input.allow_native_tools);
        let mut outcome = response("");
        outcome.response.responses_incomplete_details = Some(json!({"reason":"max_output_tokens"}));
        outcome.response.native_response =
            json!({"output":[{"type":"reasoning"}],"status":"incomplete"});
        outcome
    });
    let out = engine
        .with_client_session_store(Arc::new(ClientStore::default()))
        .run(RunContext::default(), v9(composition(0)))
        .await;
    assert!(matches!(out.error, Some(EngineError::Invocation(_))));
    assert_eq!(out.result.execution.status, Status::Failed);
    let attempt = &out.result.execution.attempts[0];
    assert_eq!(attempt.status, AttemptStatus::Failed);
    assert!(!attempt.usage.native.is_null());
}

#[tokio::test]
async fn native_tool_call_is_valid_synthesis_without_text() {
    let (engine, _) = engine(|_, input| async move {
        assert_eq!(input.role, Role::Synthesizer);
        assert!(input.allow_native_tools);
        let mut outcome = response("");
        outcome.response.has_native_tool_output = true;
        outcome.response.native_response = json!({"choices":[{"message":{"tool_calls":[{"type":"function","function":{"name":"echo","arguments":"{}"}}]}}]});
        outcome
    });
    let out = engine
        .with_client_session_store(Arc::new(ClientStore::default()))
        .run(RunContext::default(), v9(composition(0)))
        .await;
    assert_eq!(out.error, None);
    assert_eq!(out.result.execution.status, Status::Completed);
    assert_eq!(
        out.result.execution.attempts[0].status,
        AttemptStatus::Succeeded
    );
    assert_eq!(
        out.result.native_response["choices"][0]["message"]["tool_calls"][0]["function"]["name"],
        "echo"
    );
}

#[tokio::test]
async fn missing_quorum_stops_required_stages() {
    let (e, _) = engine(|_, i| async move {
        assert_eq!(i.role, Role::Panel);
        failed(EngineError::Invocation("secret".into()))
    });
    let out = e.run(RunContext::default(), composition(2)).await;
    assert_eq!(out.error, Some(EngineError::QuorumNotMet));
    assert_eq!(out.result.execution.status, Status::Failed);
}
#[tokio::test]
async fn cancellation_waits_for_every_started_attempt_usage() {
    let started = Arc::new(tokio::sync::Semaphore::new(0));
    let seen = started.clone();
    let (e, j) = engine(move |ctx, _| {
        let seen = seen.clone();
        async move {
            seen.add_permits(1);
            failed(ctx.cancelled().await)
        }
    });
    let ctx = RunContext::default();
    let cancel = ctx.cancel.clone();
    let run = tokio::spawn(async move { e.run(ctx, composition(2)).await });
    started.acquire_many(2).await.unwrap().forget();
    cancel.cancel();
    let out = run.await.unwrap();
    assert_eq!(out.error, Some(EngineError::Cancelled));
    assert!(
        out.result
            .execution
            .attempts
            .iter()
            .all(|a| a.status == AttemptStatus::Cancelled && !a.usage.native.is_null())
    );
    assert_eq!(
        j.records.lock().unwrap().last().unwrap().0.status,
        Status::Cancelled
    );
}
#[tokio::test]
async fn rolling_slots_start_third_before_slow_first_finishes() {
    let release = Arc::new(tokio::sync::Notify::new());
    let third = Arc::new(tokio::sync::Notify::new());
    let (a, b) = (release.clone(), third.clone());
    let (e, _) = engine(move |_, i| {
        let (a, b) = (a.clone(), b.clone());
        async move {
            if i.model == "model-0" {
                a.notified().await
            }
            if i.model == "model-2" {
                b.notify_one()
            }
            response("ok")
        }
    });
    let task = tokio::spawn(async move { e.run(RunContext::default(), composition(3)).await });
    tokio::time::timeout(std::time::Duration::from_secs(1), third.notified())
        .await
        .unwrap();
    release.notify_one();
    assert_eq!(task.await.unwrap().error, None);
}
#[tokio::test]
async fn journal_start_failure_closes_attempt_and_drains_sibling() {
    let journal = Arc::new(Log {
        fail_at: Some(5),
        ..Log::default()
    });
    let e = engine_with(
        |ctx, _| async move { failed(ctx.cancelled().await) },
        journal,
    );
    let out = e.run(RunContext::default(), composition(2)).await;
    assert!(out.error.is_some());
    assert_eq!(out.result.execution.attempts.len(), 2);
    assert!(
        out.result
            .execution
            .attempts
            .iter()
            .all(|a| a.status != AttemptStatus::Running)
    );
    assert_eq!(
        out.result.execution.attempts[1].error_code,
        "journal_record_failed"
    );
}
#[tokio::test]
async fn panel_ids_are_allocated_before_side_effects() {
    let calls = Arc::new(AtomicUsize::new(0));
    let observed = calls.clone();
    let (e, j) = engine(move |_, _| {
        observed.fetch_add(1, Ordering::SeqCst);
        async { response("ok") }
    });
    let ids = AtomicUsize::new(0);
    let mut e = e;
    e.ids = Arc::new(move || {
        if ids.fetch_add(1, Ordering::SeqCst) == 0 {
            Ok("same".into())
        } else {
            Err(EngineError::Internal("id unavailable".into()))
        }
    });
    let out = e.run(RunContext::default(), composition(2)).await;
    assert!(out.error.is_some());
    assert_eq!(calls.load(Ordering::SeqCst), 0);
    assert!(out.result.execution.attempts.is_empty());
    assert_eq!(
        j.records.lock().unwrap().last().unwrap().0.status,
        Status::Failed
    );
}
#[tokio::test]
async fn research_retry_cancels_slow_retry_after_quorum() {
    let counts = Arc::new(Mutex::new(BTreeMap::new()));
    let (e, _) = engine(move |ctx, i| {
        let counts = counts.clone();
        async move {
            if i.role == Role::Researcher {
                let n = {
                    let mut c = counts.lock().unwrap();
                    let n = c.entry(i.model.clone()).or_insert(0);
                    *n += 1;
                    *n
                };
                if n == 1 {
                    return failed(EngineError::Invocation("first wave".into()));
                }
                if i.model == "c" {
                    return failed(ctx.cancelled().await);
                }
            }
            response("ok")
        }
    });
    let out = e.run(RunContext::default(), research()).await;
    assert_eq!(out.error, None);
    assert_eq!(out.result.execution.status, Status::Degraded);
    assert_eq!(out.result.execution.attempts.len(), 8);
    assert_eq!(
        out.result.execution.attempts[5].status,
        AttemptStatus::Cancelled
    );
}
#[tokio::test]
async fn research_required_retries_reserve_synthesizer_budget() {
    let counts = Mutex::new(BTreeMap::new());
    let (e, _) = engine(move |_, i| {
        let n = {
            let mut c = counts.lock().unwrap();
            let n = c.entry(i.role).or_insert(0);
            *n += 1;
            *n
        };
        async move {
            if matches!(i.role, Role::Verifier | Role::Synthesizer) && n == 1 {
                failed(EngineError::Invocation("retry".into()))
            } else {
                response("ok")
            }
        }
    });
    let out = e.run(RunContext::default(), research()).await;
    assert_eq!(out.error, None);
    assert_eq!(out.result.execution.status, Status::Degraded);
    assert_eq!(out.result.execution.attempts.len(), 7);
}
#[tokio::test]
async fn research_two_rounds_chain_analysis() {
    let mut request = research();
    request.plan.verification_rounds = 2;
    let seen = AtomicUsize::new(0);
    let (e, _) = engine(move |_, i| {
        let n = seen.fetch_add(usize::from(i.role == Role::Verifier), Ordering::SeqCst);
        async move {
            if i.role == Role::Verifier && n == 1 {
                assert_eq!(i.analysis, "verified")
            }
            response(if i.role == Role::Verifier {
                "verified"
            } else {
                "ok"
            })
        }
    });
    let out = e.run(RunContext::default(), request).await;
    assert_eq!(out.error, None);
    assert_eq!(out.result.execution.attempts.len(), 6);
}
#[tokio::test]
async fn auto_fallback_keeps_each_usage_and_metadata() {
    let answers = AtomicUsize::new(0);
    let (e, _) = engine(move |_, i| {
        let n = if i.role == Role::Answer {
            answers.fetch_add(1, Ordering::SeqCst)
        } else {
            0
        };
        async move {
            if i.role == Role::Router {
                assert!(i.native_request.is_null());
                assert!(i.non_reasoning_json);
                response(TASK)
            } else if n == 0 {
                failed(EngineError::RetryableInvocation { retryable: true })
            } else {
                response("answer")
            }
        }
    });
    let out = e.run(RunContext::default(), auto_request()).await;
    assert_eq!(out.error, None);
    assert_eq!(out.result.execution.attempts.len(), 3);
    assert!(out.result.metadata.decision.advisor_used);
    assert!(out.result.metadata.decision.fallback_used);
    assert_eq!(out.result.metadata.selected_model, "model-1");
    assert!(
        out.result
            .execution
            .attempts
            .iter()
            .all(|a| !a.usage.native.is_null())
    );
}
#[tokio::test]
async fn auto_published_reasoning_blocks_fallback() {
    let (e, _) = engine(|_, i| async move {
        if i.role == Role::Router {
            return response(TASK);
        }
        i.on_delta.unwrap()(ModelDelta {
            kind: "reasoning".into(),
            delta: "visible".into(),
        })
        .unwrap();
        failed(EngineError::RetryableInvocation { retryable: true })
    });
    let mut r = auto_request();
    r.on_output = Some(Arc::new(|_| Ok(())));
    let out = e.run(RunContext::default(), r).await;
    assert!(out.error.is_some());
    assert_eq!(out.result.execution.attempts.len(), 2);
    assert!(!out.result.metadata.decision.fallback_used);
}
#[tokio::test]
async fn auto_affinity_skips_advisor_and_returns_actual_binding() {
    let (e, _) = engine(|_, i| async move {
        assert_eq!(i.role, Role::Answer);
        assert_eq!(i.model, "model-2");
        response("answer")
    });
    let mut r = auto_request();
    r.execution_version = 8;
    r.public_protocol = "openai_chat_completions".into();
    r.affinity = Some(Affinity {
        version: 1,
        mode: r.plan.mode.clone(),
        protocol: r.public_protocol.clone(),
        bindings: BTreeMap::from([("answer".into(), "model-2".into())]),
    });
    let out = e.run(RunContext::default(), r).await;
    assert_eq!(out.error, None);
    assert_eq!(out.result.affinity.unwrap().bindings["answer"], "model-2");
    assert!(!out.result.metadata.decision.advisor_used);
}
#[tokio::test]
async fn invalid_auto_hash_fails_before_id_journal_or_invoker() {
    let (e, j) = engine(|_, _| async { panic!("invalid plan invoked provider") });
    let mut r = auto_request();
    r.plan.auto.as_mut().unwrap().candidate_snapshot_hash = "bad".into();
    let out = e.run(RunContext::default(), r).await;
    assert_eq!(out.error, Some(EngineError::InvalidRequest));
    assert!(j.records.lock().unwrap().is_empty());
}
#[tokio::test]
async fn output_v2_filters_reasoning_unless_member_output() {
    let events = Arc::new(Mutex::new(Vec::new()));
    let seen = events.clone();
    let (e, _) = engine(|_, i| async move {
        let callback = i.on_delta.unwrap();
        callback(ModelDelta {
            kind: "reasoning".into(),
            delta: "hidden".into(),
        })
        .unwrap();
        callback(ModelDelta {
            kind: "content".into(),
            delta: "visible".into(),
        })
        .unwrap();
        response("ok")
    });
    let mut r = composition(2);
    r.output_version = 2;
    r.on_output = Some(Arc::new(move |d| {
        seen.lock().unwrap().push(d);
        Ok(())
    }));
    let out = e.run(RunContext::default(), r).await;
    assert_eq!(out.error, None);
    assert_eq!(events.lock().unwrap().len(), 3);
    assert!(
        events
            .lock()
            .unwrap()
            .iter()
            .all(|d| d.version == 2 && d.kind == "content")
    );
}
#[test]
fn native_tools_validate_all_protocols_and_last_turn_semantics() {
    for (protocol, raw) in [
        (
            "openai_chat_completions",
            json!({"messages":[{"role":"assistant","tool_calls":[]},{"role":"tool","content":"ok"}],"tools":[{"type":"function","function":{"name":"echo","parameters":{}}}]}),
        ),
        (
            "openai_responses",
            json!({"input":[{"type":"function_call"},{"type":"function_call_output"}],"tools":[{"type":"namespace","name":"cli","tools":[{"type":"function","name":"echo","parameters":{}}]}]}),
        ),
        (
            "anthropic_messages",
            json!({"messages":[{"role":"assistant","content":[{"type":"tool_use"}]},{"role":"user","content":[{"type":"tool_result"}]}],"tools":[{"name":"echo","input_schema":{}}]}),
        ),
    ] {
        let state = validate_native_tool_request(protocol, &raw).unwrap();
        assert!(state.tools && state.has_tool_history && state.continuation)
    }
    assert!(
        validate_native_tool_request(
            "openai_responses",
            &json!({"input":"x","tools":[{"type":"web_search"}]})
        )
        .is_err()
    );
}
#[test]
fn native_plain_rejects_modality_and_opaque_state() {
    let overflow: serde_json::Value =
        serde_json::from_str(r#"{"messages":[{"role":"user","content":"x"}],"temperature":1e309}"#)
            .unwrap();
    assert!(validate_native_request("openai_chat_completions", &overflow).is_err());

    for raw in [
        json!({"messages":[{"role":"tool","content":"x"}]}),
        json!({"messages":[{"role":"user","content":[{"type":"image_url","image_url":{}}]}]}),
        json!({"messages":[{"role":"user","content":"x"}],"tools":[]}),
    ] {
        assert!(validate_native_request("openai_chat_completions", &raw).is_err())
    }
    assert!(
        validate_native_tool_request(
            "openai_responses",
            &json!({"input":"hello","instructions":null,"store":null,"temperature":null})
        )
        .is_ok()
    );
}
#[test]
fn execution_rejects_illegal_states_and_duplicate_attempts() {
    let (mut e, _) = Execution::new("e".into(), chrono::Utc::now());
    assert!(e.transition(Status::Completed, chrono::Utc::now()).is_err());
    e.transition(Status::Planned, chrono::Utc::now()).unwrap();
    e.transition(Status::PanelsRunning, chrono::Utc::now())
        .unwrap();
    let attempt = Attempt {
        id: "p".into(),
        model: "m".into(),
        ..Attempt::default()
    };
    e.start_attempt(attempt.clone(), chrono::Utc::now())
        .unwrap();
    assert!(e.start_attempt(attempt, chrono::Utc::now()).is_err());
    assert!(
        e.finish_attempt(
            "p",
            AttemptStatus::Running,
            Usage::default(),
            "",
            chrono::Utc::now()
        )
        .is_err()
    );
}
fn evidence(i: &Invocation) -> Citation {
    Citation {
        id: "cite-1".into(),
        url: "https://example.com/source".into(),
        title: "Source".into(),
        domain: "example.com".into(),
        provider: "provider".into(),
        attempt_id: i.attempt_id.clone(),
        ..Citation::default()
    }
}
#[tokio::test]
async fn strict_search_replacement_keeps_protocol_and_requires_known_citations() {
    let (e, _) = engine(|_, i| async move {
        if let Some(content) = &i.content_capture {
            content.record_request(&json!({"model":i.model,"search":i.search}));
        }
        if i.search && i.model == "model-0" {
            return failed(EngineError::Invocation("search unavailable".into()));
        }
        if i.search {
            assert_eq!(i.protocol, "openai_chat_completions");
            let mut out = response("searched");
            out.response.citations = vec![evidence(&i)];
            return out;
        }
        if i.role == Role::Panel {
            assert_eq!(i.protocol, "openai_responses");
            return response("plain");
        }
        assert_eq!(i.citations.len(), 1);
        response("final [cite-1]")
    });
    let mut r = composition(2);
    r.attempt_protocols = Some(BTreeMap::from([
        ("model-0".into(), "openai_chat_completions".into()),
        ("model-1".into(), "openai_chat_completions".into()),
        ("synth".into(), "openai_chat_completions".into()),
    ]));
    r.generated_text_protocols = BTreeMap::from([
        ("model-0".into(), "openai_responses".into()),
        ("model-1".into(), "openai_responses".into()),
    ]);
    r.plan.budget.max_attempts = 4;
    r.plan.search = SearchPolicy {
        version: 4,
        enabled: true,
        require_evidence: true,
        max_attempts: 2,
        replacement_panel_index: Some(1),
        ..SearchPolicy::default()
    };
    let original = json!({"model":"lyra/dual","input":"question"});
    r.capture_original_request = Some(Arc::new(original.clone()));
    r.capture_api_key_id = Some(7);
    let writer = Arc::new(TestContentWriter::default());
    let out = e
        .with_content_writer(writer.clone())
        .run(RunContext::default(), r)
        .await;
    assert_eq!(out.error, None);
    assert_eq!(out.result.execution.status, Status::Degraded);
    assert_eq!(out.result.execution.attempts.len(), 4);
    assert_eq!(out.result.citations.len(), 1);
    let snapshots = writer.0.lock().unwrap();
    assert_eq!(snapshots.len(), 3);
    assert!(
        snapshots
            .iter()
            .all(|entry| entry.identity.request_id != "id-0")
    );
    let synthesis = &snapshots[2];
    assert_eq!(synthesis.identity.model, "synth");
    assert_eq!(synthesis.original_request.as_ref(), Some(&original));
    let candidates = synthesis.candidates.as_ref().unwrap();
    assert_eq!(candidates.len(), 2);
    assert_eq!(candidates[0].identity.request_id, "id-1");
    assert_eq!(candidates[1].identity.request_id, "id-2");
    assert_eq!(candidates[0].identity.model, "model-1");
    assert_eq!(candidates[1].identity.model, "model-1");
    assert_eq!(candidates[0].output, "plain");
    assert_eq!(candidates[1].output, "searched");
}

#[tokio::test]
async fn composition_capture_uses_panel_slots_even_when_outputs_match_and_finish_out_of_order() {
    let finished_second = Arc::new(tokio::sync::Notify::new());
    let (engine, _) = engine(move |_, i| {
        let finished_second = finished_second.clone();
        async move {
            i.content_capture
                .as_ref()
                .unwrap()
                .record_request(&json!({"model":i.model}));
            match i.model.as_str() {
                "model-0" => finished_second.notified().await,
                "model-1" => finished_second.notify_one(),
                _ => {}
            }
            response("same output")
        }
    });
    let writer = Arc::new(TestContentWriter::default());
    let request = RunRequest {
        capture_api_key_id: Some(7),
        capture_original_request: Some(Arc::new(json!({"model":"lyra/dual"}))),
        ..composition(2)
    };
    let outcome = tokio::time::timeout(
        std::time::Duration::from_secs(5),
        engine
            .with_content_writer(writer.clone())
            .run(RunContext::default(), request),
    )
    .await
    .unwrap();
    assert_eq!(outcome.error, None);
    let rows = writer.0.lock().unwrap();
    assert_eq!(rows.len(), 3);
    assert_eq!(rows[0].identity.request_id, "id-1");
    assert_eq!(rows[1].identity.request_id, "id-0");
    let candidates = rows[2].candidates.as_ref().unwrap();
    assert_eq!(candidates.len(), 2);
    assert_eq!(candidates[0].identity.request_id, "id-0");
    assert_eq!(candidates[1].identity.request_id, "id-1");
}
#[tokio::test]
async fn optional_search_quorum_cancels_slow_panel_but_keeps_its_usage() {
    let barrier = Arc::new(tokio::sync::Barrier::new(2));
    let (e, _) = engine(move |ctx, i| {
        let barrier = barrier.clone();
        async move {
            i.content_capture
                .as_ref()
                .unwrap()
                .record_request(&json!({"model":i.model}));
            if i.role == Role::Panel {
                barrier.wait().await;
                if !i.search {
                    return failed(ctx.cancelled().await);
                }
            }
            response("answer")
        }
    });
    let mut r = composition(2);
    r.plan.search = SearchPolicy {
        version: 4,
        enabled: true,
        max_attempts: 1,
        ..SearchPolicy::default()
    };
    r.capture_api_key_id = Some(7);
    r.capture_original_request = Some(Arc::new(json!({"model":"lyra/dual"})));
    let writer = Arc::new(TestContentWriter::default());
    let out = e
        .with_content_writer(writer.clone())
        .run(RunContext::default(), r)
        .await;
    assert_eq!(out.error, None);
    assert_eq!(out.result.execution.status, Status::Degraded);
    assert_eq!(
        out.result.execution.attempts[1].status,
        AttemptStatus::Cancelled
    );
    assert!(!out.result.execution.attempts[1].usage.native.is_null());
    let records = writer.0.lock().unwrap();
    assert_eq!(records.len(), 2);
    assert_eq!(records[0].identity.request_id, "id-0");
    let candidates = records[1].candidates.as_ref().unwrap();
    assert_eq!(candidates.len(), 1);
    assert_eq!(candidates[0].identity.request_id, "id-0");
}
#[derive(Default)]
struct ClientStore {
    record: Mutex<ClientSessionRecord>,
    fail: bool,
}
#[async_trait]
impl ClientSessionStore for ClientStore {
    async fn claim_client(
        &self,
        _: RunContext,
        _: ClientSessionRef,
        _: String,
        _: std::time::Duration,
    ) -> Result<ClientSessionRecord, EngineError> {
        let record = self.record.lock().unwrap().clone();
        Ok(if record.status.is_empty() {
            ClientSessionRecord {
                status: "inflight".into(),
                ..ClientSessionRecord::default()
            }
        } else {
            record
        })
    }
    async fn finish_client(
        &self,
        _: RunContext,
        _: ClientSessionRef,
        _: String,
        record: ClientSessionRecord,
    ) -> Result<(), EngineError> {
        if self.fail {
            return Err(EngineError::SessionStoreUnavailable);
        }
        let mut current = self.record.lock().unwrap();
        if current.status == "succeeded" {
            return Err(EngineError::SessionStoreUnavailable);
        }
        *current = record;
        Ok(())
    }
}
fn v9(mut r: RunRequest) -> RunRequest {
    r.execution_version = 9;
    r.public_protocol = "openai_chat_completions".into();
    r.native_request = json!({"messages":[{"role":"user","content":"question"}],"tools":[{"type":"function","function":{"name":"echo","parameters":{}}}]});
    r.client_session = Some(ClientSessionRef {
        version: 1,
        scope_id: "apikey:test".into(),
        session_id: "a".repeat(64),
    });
    r
}
#[tokio::test]
async fn v9_bound_tool_continuation_never_falls_back() {
    let store = Arc::new(ClientStore::default());
    let (e, _) = engine(|_, i| async move {
        if i.role == Role::Router {
            response(TASK)
        } else {
            assert!(i.allow_native_tools);
            response("answer")
        }
    });
    let e = e.with_client_session_store(store.clone());
    let first = v9(auto_request());
    let out = e.run(RunContext::default(), first.clone()).await;
    assert_eq!(out.error, None);
    assert!(store.record.lock().unwrap().affinity.is_some());
    let (e, _) = engine(|_, i| async move {
        assert_eq!(i.role, Role::Answer);
        failed(EngineError::RetryableInvocation { retryable: true })
    });
    let e = e.with_client_session_store(store);
    let mut next = first;
    next.native_request["messages"] =
        json!([{"role":"assistant","tool_calls":[]},{"role":"tool","content":"ok"}]);
    let out = e.run(RunContext::default(), next).await;
    assert!(out.error.is_some());
    assert_eq!(out.result.execution.attempts.len(), 1);
}
#[tokio::test]
async fn client_session_commit_failure_cannot_publish_success() {
    let (e, _) = engine(|_, i| async move {
        response(if i.role == Role::Router {
            TASK
        } else {
            "answer"
        })
    });
    let e = e.with_client_session_store(Arc::new(ClientStore {
        fail: true,
        ..ClientStore::default()
    }));
    let out = e.run(RunContext::default(), v9(auto_request())).await;
    assert_eq!(out.error, Some(EngineError::SessionStoreUnavailable));
    assert_eq!(out.result.execution.status, Status::Failed);
}
#[tokio::test]
async fn observer_error_cancels_without_becoming_journal_failure() {
    let (e, j) = engine(|ctx, _| async move {
        assert_eq!(ctx.error(), Some(EngineError::Cancelled));
        failed(EngineError::Cancelled)
    });
    let ctx = RunContext {
        observer: Some(Arc::new(|_, _| {
            Err(EngineError::Internal("response_write_failed".into()))
        })),
        ..RunContext::default()
    };
    let out = e.run(ctx, composition(1)).await;
    assert_eq!(out.error, Some(EngineError::Cancelled));
    assert_eq!(out.result.execution.status, Status::Cancelled);
    assert_eq!(
        out.result.execution.attempts[0].status,
        AttemptStatus::Cancelled
    );
    assert_eq!(
        j.records.lock().unwrap().last().unwrap().0.status,
        Status::Cancelled
    );
}
#[tokio::test]
async fn auto_ranking_uses_exact_decimal_then_model_id() {
    let mut r = auto_request();
    let a = r.plan.auto.as_mut().unwrap();
    for c in &mut a.candidate_models {
        c.capabilities = Some(vec!["streaming".into()]);
        c.input_usd_per_1m = "1.0000000000000000000000000000000000000000000000001".into();
        c.output_usd_per_1m = "0".into()
    }
    a.candidate_models[2].input_usd_per_1m =
        "1.0000000000000000000000000000000000000000000000000".into();
    a.candidate_snapshot_hash = auto_candidate_hash(&a.candidate_models);
    let (e, _) = engine(|_, i| async move {
        assert_eq!(i.role, Role::Answer);
        assert_eq!(i.model, "model-2");
        response("answer")
    });
    let out = e.run(RunContext::default(), r).await;
    assert_eq!(out.error, None);
    assert_eq!(out.result.metadata.selected_model, "model-2");
    assert!(!out.result.metadata.decision.advisor_used);
}
#[tokio::test]
async fn auto_calls_advisor_when_a_capability_can_change_the_ranking() {
    let mut r = auto_request();
    let a = r.plan.auto.as_mut().unwrap();
    a.candidate_models[0].capabilities = Some(vec!["streaming".into()]);
    a.candidate_models[2].capabilities = Some(vec!["coding".into()]);
    a.candidate_snapshot_hash = auto_candidate_hash(&a.candidate_models);
    r.auto_protocol_limits = Some(BTreeMap::new());
    let (e, _) = engine(|_, i| async move {
        if i.role == Role::Router {
            assert_eq!(i.model, "model-0");
            return response(TASK);
        }
        assert_eq!(i.model, "model-2");
        response("answer")
    });
    let out = e.run(RunContext::default(), r).await;
    assert_eq!(out.error, None);
    assert_eq!(out.result.execution.attempts.len(), 2);
    assert_eq!(out.result.metadata.selected_model, "model-2");
    assert_eq!(out.result.metadata.decision.selection_reason, "task_match");
    assert!(out.result.metadata.decision.advisor_used);
}
#[tokio::test]
async fn public_auto_uses_one_offer_pair_and_defers_stale_limits_to_reserve() {
    let mut r = auto_request();
    let a = r.plan.auto.as_mut().unwrap();
    for candidate in &mut a.candidate_models {
        candidate.capabilities = Some(vec!["coding".into()]);
        candidate.max_input_tokens = 1;
        candidate.max_output_tokens = 1;
    }
    a.candidate_snapshot_hash = auto_candidate_hash(&a.candidate_models);
    let offer = |max_input_tokens, max_output_tokens| AutoOfferLimits {
        max_input_tokens,
        max_output_tokens,
    };
    r.auto_protocol_limits = Some(BTreeMap::from([
        ("model-0".into(), vec![offer(4096, 64), offer(64, 4096)]),
        ("model-1".into(), vec![offer(4096, 4096)]),
        ("model-2".into(), vec![offer(64, 64)]),
    ]));
    let (e, _) = engine(|_, i| async move {
        assert_eq!(i.role, Role::Answer);
        match i.model.as_str() {
            "model-1" => failed(EngineError::RetryableInvocation { retryable: true }),
            "model-0" => response("answer after live reserve"),
            _ => panic!("unexpected model {}", i.model),
        }
    });
    let out = e.run(RunContext::default(), r).await;
    assert_eq!(out.error, None);
    assert_eq!(out.result.execution.attempts.len(), 2);
    assert_eq!(out.result.metadata.selected_model, "model-0");
    assert!(!out.result.metadata.decision.advisor_used);
}
#[tokio::test]
async fn public_auto_prefers_a_model_with_room_in_its_context_window() {
    for output in [512, 0] {
        let mut r = auto_request();
        r.max_output_tokens = output;
        r.use_model_output_defaults = output == 0;
        let a = r.plan.auto.as_mut().unwrap();
        a.candidate_models.truncate(2);
        a.candidate_models[0].capabilities = None;
        // Both quotes fit either axis. The smaller window has room for the
        // estimated input, but for neither 512 output tokens nor the default.
        a.candidate_models[0].context_window = 1_400;
        a.candidate_models[1].context_window = 4_096;
        a.candidate_snapshot_hash = auto_candidate_hash(&a.candidate_models);
        r.attempt_protocols.as_mut().unwrap().remove("model-2");
        let offer = AutoOfferLimits {
            max_input_tokens: 4_096,
            max_output_tokens: 1_024,
        };
        r.auto_protocol_limits = Some(BTreeMap::from([
            ("model-0".into(), vec![offer]),
            ("model-1".into(), vec![offer]),
        ]));
        let (e, _) = engine(|_, i| async move {
            assert_eq!(i.role, Role::Answer);
            assert_eq!(i.model, "model-1");
            response("answer")
        });
        let out = e.run(RunContext::default(), r).await;
        assert_eq!(out.error, None);
        assert_eq!(out.result.metadata.selected_model, "model-1");
    }
}
#[tokio::test]
async fn public_auto_does_not_fallback_outside_the_frozen_catalog() {
    let mut r = auto_request();
    let a = r.plan.auto.as_mut().unwrap();
    a.candidate_models.truncate(1);
    a.candidate_snapshot_hash = auto_candidate_hash(&a.candidate_models);
    r.attempt_protocols
        .as_mut()
        .unwrap()
        .retain(|model, _| model == &a.router_model);
    r.auto_protocol_limits = Some(BTreeMap::new());
    let (e, _) = engine(|_, i| async move {
        assert_eq!(i.role, Role::Answer);
        assert_eq!(i.model, "model-0");
        failed(EngineError::RetryableInvocation { retryable: true })
    });
    let out = e.run(RunContext::default(), r).await;
    assert_eq!(
        out.error,
        Some(EngineError::RetryableInvocation { retryable: true })
    );
    assert_eq!(out.result.execution.attempts.len(), 1);
    assert!(!out.result.metadata.decision.fallback_used);
}
#[test]
fn candidate_hash_encoding_preserves_go_field_order_null_and_html() {
    let c = CandidateModel {
        model: "a".into(),
        description: "<tag>&\u{2028}".into(),
        ..CandidateModel::default()
    };
    let encoded = super::auto::candidate_json(&[c]).unwrap();
    assert!(encoded.starts_with(
        r#"[{"model":"a","description":"\u003ctag\u003e\u0026\u2028","api_protocols":null"#
    ));
    assert!(encoded.contains(r#""capabilities":null,"context_window":0"#));
}
#[tokio::test]
async fn v9_composition_continuation_only_runs_bound_synthesizer() {
    let chat = v9(composition(2));
    let mut responses = chat.clone();
    responses.public_protocol = "openai_responses".into();
    responses.attempt_protocols = Some(BTreeMap::from_iter(
        ["model-0", "model-1", "synth"].map(|model| (model.into(), "openai_responses".into())),
    ));
    responses.native_request = json!({"input":"question","tools":[{"type":"namespace","name":"cli","tools":[{"type":"function","name":"echo","parameters":{}}]}]});
    for (mut request, field, history) in [
        (
            chat,
            "messages",
            json!([{"role":"assistant","tool_calls":[]},{"role":"tool","content":"ok"}]),
        ),
        (
            responses,
            "input",
            json!([{"type":"function_call","name":"echo","call_id":"call_echo","arguments":"{}"},{"type":"function_call_output","call_id":"call_echo","output":"ok"}]),
        ),
    ] {
        let store = Arc::new(ClientStore::default());
        let (e, _) = engine(|_, invocation| async move {
            if invocation.role == Role::Synthesizer {
                assert!(invocation.allow_native_tools);
                assert_eq!(invocation.panel_outputs.len(), 2);
            } else {
                assert!(invocation.native_request.is_null());
            }
            response("answer")
        });
        let e = e.with_client_session_store(store.clone());
        assert_eq!(
            e.run(RunContext::default(), request.clone()).await.error,
            None
        );
        request.native_request[field] = history;
        let native = request.native_request.clone();
        let (e, _) = engine(move |_, invocation| {
            assert_eq!(invocation.role, Role::Synthesizer);
            assert!(invocation.panel_outputs.is_empty());
            assert_eq!(invocation.native_request, native);
            async { response("continued") }
        });
        let e = e.with_client_session_store(store);
        let out = e.run(RunContext::default(), request).await;
        assert_eq!(out.error, None);
        assert_eq!(out.result.execution.attempts.len(), 1);
    }
}
#[tokio::test]
async fn v9_tool_candidate_limits_preserve_lower_budgets_and_synthesizer_request() {
    for (tools, configured, requested, model_limit, candidate_limit) in [
        (true, 2048, 0, Some(8192), 2048),
        (true, 2048, 64, Some(8192), 64),
        (true, 2048, 0, Some(128), 128),
        (true, 300, 8192, None, 300),
        (true, 2048, 0, None, 0),
        (true, 0, 8192, Some(8192), 8192),
        (false, 2048, 8192, Some(8192), 8192),
    ] {
        let mut request = v9(composition(1));
        request.max_output_tokens = requested;
        request.use_model_output_defaults = requested == 0;
        request.tool_candidate_output_limits = model_limit
            .into_iter()
            .map(|limit| ("model-0".into(), limit))
            .collect();
        if !tools {
            request
                .native_request
                .as_object_mut()
                .unwrap()
                .remove("tools");
        }
        let native = request.native_request.clone();
        let (engine, _) = engine(move |_, invocation| {
            let native = native.clone();
            async move {
                if invocation.role == Role::Panel {
                    assert_eq!(invocation.max_output_tokens, candidate_limit);
                    assert_eq!(invocation.use_model_output_defaults, candidate_limit == 0);
                    assert_eq!(invocation.instruction.contains("next tool decision"), tools);
                    assert!(invocation.native_request.is_null());
                } else {
                    assert_eq!(invocation.role, Role::Synthesizer);
                    assert_eq!(invocation.native_request, native);
                    assert_eq!(invocation.max_output_tokens, requested);
                    assert_eq!(invocation.use_model_output_defaults, requested == 0);
                    assert_eq!(invocation.panel_outputs, ["ok"]);
                }
                response("ok")
            }
        });
        let engine = engine
            .with_client_session_store(Arc::new(ClientStore::default()))
            .with_composition_tool_candidate_max_output_tokens(configured);
        assert_eq!(engine.run(RunContext::default(), request).await.error, None);
    }
}

#[tokio::test]
async fn v9_incomplete_tool_candidates_keep_usage_and_do_not_count_toward_quorum() {
    for only_candidate in [false, true] {
        let (engine, _) = engine(move |_, invocation| async move {
            match invocation.model.as_str() {
                "model-0" => {
                    let mut outcome = response("partial Responses advice");
                    outcome.response.responses_incomplete_details =
                        Some(json!({"reason":"max_output_tokens"}));
                    outcome
                }
                "model-1" => {
                    let mut outcome = response("partial Messages advice");
                    outcome.response.output_limit_reached = true;
                    outcome
                }
                "model-2" => response(" "),
                "model-3" => response("complete advice"),
                "synth" => {
                    assert!(!only_candidate);
                    assert_eq!(invocation.panel_outputs, ["complete advice"]);
                    response("final answer")
                }
                model => panic!("unexpected model {model}"),
            }
        });
        let engine = engine.with_client_session_store(Arc::new(ClientStore::default()));
        let request = v9(composition(if only_candidate { 1 } else { 4 }));
        let result = engine.run(RunContext::default(), request).await;
        if only_candidate {
            assert_eq!(result.error, Some(EngineError::QuorumNotMet));
            assert_eq!(result.result.execution.status, Status::Failed);
            assert_eq!(result.result.execution.attempts.len(), 1);
        } else {
            assert_eq!(result.error, None);
            assert_eq!(result.result.execution.status, Status::Degraded);
            assert_eq!(result.result.output, "final answer");
            assert_eq!(result.result.execution.attempts.len(), 5);
        }
        for attempt in result.result.execution.attempts.iter().take(3) {
            assert_eq!(attempt.status, AttemptStatus::Failed);
            assert_eq!(attempt.usage.native["tokens"], 9_007_199_254_740_993_u64);
        }
    }
}

#[tokio::test]
async fn output_budgets_keep_legacy_and_v8_omission_contracts() {
    for (version, budget, defaults, expected) in
        [(0, 768, false, 0), (8, 768, true, 768), (8, 0, true, 0)]
    {
        let (e, _) = engine(move |_, i| async move {
            assert_eq!(i.max_output_tokens, expected);
            assert_eq!(i.use_model_output_defaults, defaults);
            response("ok")
        });
        let mut r = composition(2);
        r.execution_version = version;
        r.max_output_tokens = budget;
        r.use_model_output_defaults = defaults;
        assert_eq!(e.run(RunContext::default(), r).await.error, None)
    }
}
#[tokio::test]
async fn stage_transition_journal_failure_does_not_invent_terminal_event() {
    for fail_at in [1, 2, 3] {
        let journal = Arc::new(Log {
            fail_at: Some(fail_at),
            ..Log::default()
        });
        let e = engine_with(
            |_, _| async { panic!("failed admission must not invoke provider") },
            journal.clone(),
        );
        let out = e.run(RunContext::default(), composition(1)).await;
        assert!(out.error.is_some());
        assert_eq!(journal.records.lock().unwrap().len(), fail_at - 1);
        if fail_at == 1 {
            assert!(out.result.execution.id.is_empty())
        } else {
            assert_eq!(
                out.result.execution.status,
                if fail_at == 2 {
                    Status::Planned
                } else {
                    Status::PanelsRunning
                }
            )
        }
        assert!(out.result.execution.attempts.is_empty())
    }
}

/// Disconnect cancels the request first; the Invoker returns its final usage only after the barrier releases.
/// A closed lifecycle channel must not turn attempt.cancelled or execution cancelled into failed.
#[tokio::test]
async fn disconnected_observer_keeps_cancelled_terminal_and_late_usage() {
    let started = Arc::new(tokio::sync::Notify::new());
    let cancelled = Arc::new(tokio::sync::Notify::new());
    let release = Arc::new(tokio::sync::Notify::new());
    let (start, seen, tail) = (started.clone(), cancelled.clone(), release.clone());
    let (e, j) = engine(move |ctx, _| {
        let (start, seen, tail) = (start.clone(), seen.clone(), tail.clone());
        async move {
            start.notify_one();
            let error = ctx.cancelled().await;
            seen.notify_one();
            tail.notified().await;
            failed(error)
        }
    });
    let ctx = RunContext {
        observer: Some(Arc::new(|_, event| {
            if event.event_type == "attempt.cancelled" || event.status == Status::Cancelled {
                return Err(EngineError::Internal("response_write_failed".into()));
            }
            Ok(())
        })),
        ..RunContext::default()
    };
    let stop = ctx.cancel.clone();
    let run = tokio::spawn(async move { e.run(ctx, composition(1)).await });
    started.notified().await;
    stop.cancel();
    cancelled.notified().await;
    assert!(!run.is_finished(), "取消不能跳过 Invoker usage 收尾");
    release.notify_one();
    let out = run.await.unwrap();
    assert_eq!(out.error, Some(EngineError::Cancelled));
    assert_eq!(out.result.execution.status, Status::Cancelled);
    assert_eq!(
        out.result.execution.attempts[0].status,
        AttemptStatus::Cancelled
    );
    assert_eq!(
        out.result.execution.attempts[0].usage.native["tokens"],
        9_007_199_254_740_993_u64
    );
    let records = j.records.lock().unwrap();
    assert_eq!(records.last().unwrap().1.event_type, "execution.cancelled");
    assert_eq!(
        records.last().unwrap().0.attempts[0].usage.native["tokens"],
        9_007_199_254_740_993_u64
    );
}

#[tokio::test]
async fn live_engine_keeps_execution_facts_only_for_the_current_run() {
    let engine = Engine::live(
        Arc::new(Script(Arc::new(|_, _| async { response("ok") }.boxed()))),
        Arc::new(crate::idgen::new),
        Arc::new(chrono::Utc::now),
    );
    for index in 0..20_000 {
        let mut request = composition(0);
        request.execution_id = format!("execution-{index}");
        let expected = request.execution_id.clone();
        let seen = Arc::new(AtomicUsize::new(0));
        let observer = seen.clone();
        let ctx = RunContext {
            observer: Some(Arc::new(move |snapshot, event| {
                assert_eq!(snapshot.id, expected);
                assert_eq!(
                    event.sequence as usize,
                    observer.fetch_add(1, Ordering::Relaxed) + 1
                );
                Ok(())
            })),
            ..Default::default()
        };
        if index % 5 == 0 {
            ctx.cancel.cancel();
        }
        let result = engine.run(ctx, request).await;
        if index % 5 != 0 {
            assert_eq!(result.error, None);
            assert_eq!(result.result.execution.attempts.len(), 1);
            assert!(seen.load(Ordering::Relaxed) > 0);
        } else {
            assert!(result.error.is_some());
        }
        assert_eq!(Arc::strong_count(&seen), 1);
    }
    assert!(engine.journal.is_none());
}
