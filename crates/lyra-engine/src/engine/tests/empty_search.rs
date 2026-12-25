use super::*;

fn search_request(require_evidence: bool) -> RunRequest {
    let mut request = composition(2);
    request.plan.budget.max_attempts = 4;
    request.plan.search = SearchPolicy {
        version: 4,
        enabled: true,
        require_evidence,
        max_attempts: 2,
        replacement_panel_index: Some(1),
        ..SearchPolicy::default()
    };
    request
}

fn cited_response(input: &Invocation, output: &str) -> InvocationOutcome {
    let mut result = response(output);
    result.response.citations = vec![evidence(input)];
    result
}

fn assert_attempts(attempts: &[Attempt], statuses: &[AttemptStatus]) {
    assert_eq!(attempts.len(), statuses.len());
    for (attempt, status) in attempts.iter().zip(statuses) {
        assert_eq!(&attempt.status, status);
        assert_eq!(attempt.usage.provider, "provider");
        assert_eq!(attempt.usage.native["tokens"], 9_007_199_254_740_993_u64);
    }
}

#[tokio::test]
async fn empty_search_with_valid_citation_uses_search_replacement() {
    let (engine, _) = engine(|_, input| async move {
        match (input.role, input.search, input.model.as_str()) {
            (Role::Panel, true, "model-0") => cited_response(&input, " \n\t"),
            (Role::Panel, false, "model-1") => response("plain"),
            (Role::Panel, true, "model-1") => cited_response(&input, "searched"),
            (Role::Synthesizer, false, _) => {
                assert_eq!(input.panel_outputs, ["plain", "searched"]);
                assert_eq!(input.citations.len(), 1);
                assert_eq!(input.citations[0].attempt_id, "id-2");
                response("final [cite-1]")
            }
            _ => panic!("unexpected invocation"),
        }
    });
    let output = engine
        .run(RunContext::default(), search_request(true))
        .await;

    assert_eq!(output.error, None);
    assert_eq!(output.result.execution.status, Status::Degraded);
    assert_attempts(
        &output.result.execution.attempts,
        &[
            AttemptStatus::Failed,
            AttemptStatus::Succeeded,
            AttemptStatus::Succeeded,
            AttemptStatus::Succeeded,
        ],
    );
    assert_eq!(output.result.citations.len(), 1);
    assert_eq!(output.result.citations[0].attempt_id, "id-2");
}

#[tokio::test]
async fn empty_search_replacement_with_valid_citation_fails_required_evidence() {
    let (engine, _) = engine(|_, input| async move {
        match (input.role, input.search, input.model.as_str()) {
            (Role::Panel, true, "model-0") => cited_response(&input, ""),
            (Role::Panel, true, "model-1") => cited_response(&input, " \n\t"),
            (Role::Panel, false, "model-1") => response("plain"),
            _ => panic!("synthesis must not start"),
        }
    });
    let output = engine
        .run(RunContext::default(), search_request(true))
        .await;

    assert_eq!(output.error, Some(EngineError::SearchFailed));
    assert_eq!(output.result.execution.status, Status::Failed);
    assert_attempts(
        &output.result.execution.attempts,
        &[
            AttemptStatus::Failed,
            AttemptStatus::Succeeded,
            AttemptStatus::Failed,
        ],
    );
    assert!(output.result.execution.attempts[2].search_requested);
}

#[tokio::test]
async fn empty_optional_search_does_not_stop_remaining_panel() {
    let (engine, _) = engine(|_, input| async move {
        match (input.role, input.search) {
            (Role::Panel, true) => cited_response(&input, "\t "),
            (Role::Panel, false) => response("plain"),
            (Role::Synthesizer, false) => {
                assert_eq!(input.panel_outputs, ["plain"]);
                assert!(input.citations.is_empty());
                response("final")
            }
            _ => panic!("unexpected invocation"),
        }
    });
    let mut request = search_request(false);
    request.plan.budget.max_parallel_panels = 1;
    request.plan.search.max_attempts = 1;
    request.plan.search.replacement_panel_index = None;
    let output = engine.run(RunContext::default(), request).await;

    assert_eq!(output.error, None);
    assert_eq!(output.result.execution.status, Status::Degraded);
    assert_attempts(
        &output.result.execution.attempts,
        &[
            AttemptStatus::Failed,
            AttemptStatus::Succeeded,
            AttemptStatus::Succeeded,
        ],
    );
    assert!(output.result.citations.is_empty());
}

#[tokio::test]
async fn empty_research_search_does_not_count_toward_quorum() {
    let (engine, _) = engine(|_, input| async move {
        match (input.role, input.model.as_str(), input.search) {
            (Role::Researcher, "a", true) => cited_response(&input, " \n"),
            (Role::Researcher, "a", false) => response("retried a"),
            (Role::Researcher, "b", false) => response("valid b"),
            (Role::Researcher, "c", false) => failed(EngineError::Invocation("unavailable".into())),
            (Role::Verifier | Role::Synthesizer, _, false) => {
                assert_eq!(input.panel_outputs, ["retried a", "valid b"]);
                assert!(input.citations.is_empty());
                response("final")
            }
            _ => panic!("unexpected invocation"),
        }
    });
    let mut request = research();
    request.plan.verification_rounds = 2;
    request.plan.budget.max_attempts = 7;
    request.plan.search = SearchPolicy {
        version: 4,
        enabled: true,
        max_attempts: 1,
        researcher_search: vec![true, false, false],
        ..SearchPolicy::default()
    };
    let output = engine.run(RunContext::default(), request).await;

    assert_eq!(output.error, None);
    assert_eq!(output.result.execution.status, Status::Degraded);
    let attempts = &output.result.execution.attempts;
    assert_attempts(
        attempts,
        &[
            AttemptStatus::Failed,
            AttemptStatus::Succeeded,
            AttemptStatus::Failed,
            AttemptStatus::Succeeded,
            AttemptStatus::Succeeded,
            AttemptStatus::Succeeded,
            AttemptStatus::Succeeded,
        ],
    );
    assert_eq!(attempts[3].model, "a");
    assert!(!attempts[3].search_requested);
    assert_eq!(attempts[4].role, Role::Verifier);
    assert_eq!(attempts[5].role, Role::Verifier);
    assert_eq!(attempts[6].role, Role::Synthesizer);
}
