use super::native::valid_public_protocol;
use super::*;
use std::collections::BTreeSet;
/// Source: Go runner.go protocol limits for model identifiers, prompts, and search timeout.
const MODEL_ID_LIMIT: usize = 128;
const PROMPT_LIMIT: usize = 16_000;
const SEARCH_TIMEOUT_LIMIT_MS: u64 = 1_200_000;
const RESEARCHERS: usize = 3;
const VERIFICATION_ROUNDS_LIMIT: usize = 2;
const COMPOSITION_CANDIDATES_LIMIT: usize = 4;
pub fn supports_member_output(r: &RunRequest) -> bool {
    !search_requested(r)
        && r.plan.mode != PLAN_MODE_ACCURACY_RESEARCH_V2
        && (r.plan.composition_mode
            || r.plan
                .auto
                .as_ref()
                .is_some_and(|a| a.schema_version == AUTO_SCHEMA_VERSION))
}
pub(crate) fn search_requested(r: &RunRequest) -> bool {
    r.plan.search.enabled && r.search_requested.unwrap_or(true)
}
pub(crate) fn valid_model(model: &str) -> bool {
    let lower = model.to_lowercase();
    !model.is_empty()
        && model.trim() == model
        && model.len() <= MODEL_ID_LIMIT
        && !lower.starts_with("apigo/lyra-")
        && !lower.starts_with("lyra/")
}
pub(crate) fn valid_prompt(prompt: &str) -> bool {
    !prompt.is_empty() && prompt.trim() == prompt && prompt.len() <= PROMPT_LIMIT
}
pub(crate) fn valid_snapshot(r: &SnapshotRef) -> bool {
    !r.composition_id.is_empty()
        && r.composition_id.trim() == r.composition_id
        && r.composition_id.len() <= MODEL_ID_LIMIT
        && r.version > 0
        && r.hash.len() == 64
        && r.hash
            .bytes()
            .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
}
/// All plan validation completes before allocating IDs, writing the Journal, or calling upstream.
/// Insufficient budget returns AttemptBudgetExceeded; recursive Lyra models return InvalidRequest.
pub fn validate_request(r: &RunRequest) -> Result<(), EngineError> {
    validate_envelope(r)?;
    validate_attempt_protocols(r)?;
    if r.plan.mode == PLAN_MODE_AUTO_V1 {
        return super::auto::validate_auto(r);
    }
    if r.plan.mode == PLAN_MODE_ACCURACY_RESEARCH_V2 {
        validate_research(r)?
    } else if r.plan.composition_mode {
        validate_composition(r)?
    } else {
        validate_deliberation(r)?
    }
    validate_search(&r.plan.search, plan_panels(r).len())
}
fn validate_envelope(r: &RunRequest) -> Result<(), EngineError> {
    // Private raw RawMessage and public Go canonical JSON are each admitted by their actual UTF-8 size.
    if !r.native_request.is_null()
        && super::auto::native_len(r) > super::native::NATIVE_REQUEST_LIMIT
    {
        return Err(EngineError::InvalidRequest);
    }

    if r.member_output && (r.on_output.is_none() || !supports_member_output(r)) {
        return Err(EngineError::InvalidRequest);
    }
    if r.output_version != 0
        && (r.output_version != 2 || r.on_output.is_none() || !r.plan.composition_mode)
    {
        return Err(EngineError::InvalidRequest);
    }
    if (r.execution_version == 9
        || r.execution_version == 8 && (!r.public_protocol.is_empty() || r.affinity.is_some()))
        && !valid_public_protocol(&r.public_protocol)
    {
        return Err(EngineError::InvalidRequest);
    }
    let is_auto = r
        .plan
        .auto
        .as_ref()
        .is_some_and(|a| a.schema_version == AUTO_SCHEMA_VERSION);
    if r.execution_version != 9
        && !is_auto
        && (!r.native_request.is_null()
            || r.session.is_some()
            || r.plan
                .auto
                .as_ref()
                .is_some_and(|a| a.routing_policy.is_some()))
    {
        return Err(EngineError::InvalidRequest);
    }
    if r.execution_version == 9 {
        validate_v9(r)?
    }
    if !r.execution_id.is_empty()
        && (r.execution_id.trim() != r.execution_id || r.execution_id.len() > MODEL_ID_LIMIT)
        || r.input.is_empty()
        || r.search_requested == Some(true) && !r.plan.search.enabled
    {
        return Err(EngineError::InvalidRequest);
    }
    Ok(())
}
fn validate_v9(r: &RunRequest) -> Result<(), EngineError> {
    if r.session.is_some()
        || r.client_session
            .as_ref()
            .is_some_and(|s| !super::session::valid_client_session(s))
        || r.native_request.is_null()
    {
        return Err(EngineError::InvalidRequest);
    }
    let state = validate_native_tool_request(&r.public_protocol, &r.native_request)?;
    if r.plan.composition_mode && r.public_protocol == "openai_responses" && state.tools {
        return Err(EngineError::InvalidRequest);
    }
    if state.has_tool_history && r.client_session.is_none() && r.affinity.is_none() {
        return Err(EngineError::SessionParentUnavailable);
    }
    Ok(())
}
fn validate_research(r: &RunRequest) -> Result<(), EngineError> {
    let p = &r.plan;
    if p.composition_mode
        || p.researcher_models.len() != RESEARCHERS
        || !(1..=VERIFICATION_ROUNDS_LIMIT).contains(&p.verification_rounds)
        || p.quorum < 2
        || p.quorum > p.researcher_models.len()
        || !valid_model(&p.verifier_model)
        || !valid_model(&p.synthesizer_model)
        || ![
            &p.prompts.researcher,
            &p.prompts.verifier,
            &p.prompts.synthesizer,
        ]
        .into_iter()
        .all(|v| valid_prompt(v))
    {
        return Err(EngineError::InvalidRequest);
    }
    validate_models(&p.researcher_models, true)?;
    if p.researcher_models
        .iter()
        .map(|s| s.to_lowercase())
        .collect::<BTreeSet<_>>()
        .len()
        < 2
    {
        return Err(EngineError::InvalidRequest);
    }
    validate_budget(
        p,
        p.researcher_models.len() + p.verification_rounds + 1,
        p.researcher_models.len(),
    )
}
fn validate_composition(r: &RunRequest) -> Result<(), EngineError> {
    let p = &r.plan;
    if p.candidate_models.len() > COMPOSITION_CANDIDATES_LIMIT || !valid_model(&p.synthesizer_model)
    {
        return Err(EngineError::InvalidRequest);
    }
    validate_models(&p.candidate_models, false)?;
    let attempts = p.candidate_models.len()
        + 1
        + usize::from(search_requested(r) && p.search.max_attempts == 2);
    validate_budget(p, attempts, p.candidate_models.len())
}
fn validate_deliberation(r: &RunRequest) -> Result<(), EngineError> {
    let p = &r.plan;
    if p.panel_models.len() < 2
        || !p.panel_models.iter().all(|s| valid_model(s))
        || p.panel_models.iter().collect::<BTreeSet<_>>().len() < 2
        || !valid_model(&p.analyst_model)
        || !valid_model(&p.synthesizer_model)
        || p.quorum == 0
        || p.quorum > p.panel_models.len()
    {
        return Err(EngineError::InvalidRequest);
    }
    validate_budget(p, p.panel_models.len() + 2, p.panel_models.len())
}
fn validate_models(models: &[String], allow_duplicate: bool) -> Result<(), EngineError> {
    if !models.iter().all(|s| valid_model(s))
        || !allow_duplicate
            && models
                .iter()
                .map(|s| s.to_lowercase())
                .collect::<BTreeSet<_>>()
                .len()
                != models.len()
    {
        return Err(EngineError::InvalidRequest);
    }
    Ok(())
}
fn validate_budget(p: &Plan, attempts: usize, panels: usize) -> Result<(), EngineError> {
    if p.budget.max_attempts < attempts {
        return Err(EngineError::AttemptBudgetExceeded);
    }
    if panels == 0 && p.budget.max_parallel_panels != 0
        || panels > 0
            && (p.budget.max_parallel_panels == 0 || p.budget.max_parallel_panels > panels)
    {
        return Err(EngineError::InvalidRequest);
    }
    Ok(())
}
pub(crate) fn plan_panels(r: &RunRequest) -> &[String] {
    if r.plan.mode == PLAN_MODE_ACCURACY_RESEARCH_V2 {
        &r.plan.researcher_models
    } else if r.plan.composition_mode {
        &r.plan.candidate_models
    } else {
        &r.plan.panel_models
    }
}
fn validate_attempt_protocols(r: &RunRequest) -> Result<(), EngineError> {
    let Some(protocols) = &r.attempt_protocols else {
        return Ok(());
    };
    let mut models = BTreeSet::new();
    if r.plan.mode == PLAN_MODE_AUTO_V1 {
        if let Some(a) = &r.plan.auto {
            models.insert(a.router_model.as_str());
            models.extend(a.candidate_models.iter().map(|c| c.model.as_str()));
        }
    } else {
        models.extend(plan_panels(r).iter().map(String::as_str));
        models.insert(r.plan.synthesizer_model.as_str());
        if r.plan.mode == PLAN_MODE_ACCURACY_RESEARCH_V2 {
            models.insert(&r.plan.verifier_model);
        } else if !r.plan.composition_mode {
            models.insert(&r.plan.analyst_model);
        }
    }
    models.remove("");
    if models.len() != protocols.len()
        || models.iter().any(|m| {
            !protocols
                .get(*m)
                .is_some_and(|p| valid_public_protocol(p) || p == "gemini_generate_content")
        })
    {
        return Err(EngineError::InvalidRequest);
    }
    Ok(())
}
pub(crate) fn attempt_protocol(r: &RunRequest, model: &str) -> String {
    r.attempt_protocols.as_ref().map_or_else(
        || "openai_chat_completions".into(),
        |p| p.get(model).cloned().unwrap_or_default(),
    )
}
pub(crate) fn generated_protocol(r: &RunRequest, role: Role, model: &str, search: bool) -> String {
    if !search
        && matches!(role, Role::Router | Role::Panel)
        && r.generated_text_protocols
            .get(model)
            .is_some_and(|p| p == "openai_responses")
    {
        return "openai_responses".into();
    }
    attempt_protocol(r, model)
}
pub(crate) fn output_budget(r: &RunRequest) -> (i64, bool) {
    if r.execution_version >= 8
        || r.use_model_output_defaults
        || r.plan
            .auto
            .as_ref()
            .is_some_and(|a| a.schema_version == AUTO_SCHEMA_VERSION)
    {
        (r.max_output_tokens, r.use_model_output_defaults)
    } else {
        (0, false)
    }
}
pub(crate) fn normalize_search(p: &mut SearchPolicy) -> Result<(), EngineError> {
    if !p.enabled || p.version == 4 {
        return Ok(());
    }
    match p.version {
        1 => {
            if !legacy_adapter(&p.primary_adapter)
                || p.max_attempts == 2 && !legacy_adapter(&p.replacement_adapter)
                || p.max_attempts != 2 && !p.replacement_adapter.is_empty()
            {
                return Err(EngineError::InvalidRequest);
            }
        }
        2 => {
            p.researcher_search = normalize_adapters(&p.researcher_adapters)?;
            p.verifier_search = normalize_adapters(&p.verifier_adapters)?
        }
        _ => return Err(EngineError::InvalidRequest),
    }
    p.version = 4;
    p.primary_adapter.clear();
    p.replacement_adapter.clear();
    p.researcher_adapters.clear();
    p.verifier_adapters.clear();
    Ok(())
}
fn legacy_adapter(s: &str) -> bool {
    matches!(s, "openai_chat" | "zhipu_chat" | "alibaba_chat")
}
fn normalize_adapters(a: &[String]) -> Result<Vec<bool>, EngineError> {
    a.iter()
        .map(|s| {
            if s == "text_chat" {
                Ok(false)
            } else if legacy_adapter(s) {
                Ok(true)
            } else {
                Err(EngineError::InvalidRequest)
            }
        })
        .collect()
}
fn validate_search(p: &SearchPolicy, panels: usize) -> Result<(), EngineError> {
    if !p.enabled {
        if p.version != 0
            || p.require_evidence
            || p.primary_panel_index != 0
            || !p.primary_adapter.is_empty()
            || p.replacement_panel_index.is_some()
            || !p.replacement_adapter.is_empty()
            || p.max_attempts != 0
            || p.attempt_timeout_ms != 0
            || !p.researcher_adapters.is_empty()
            || !p.verifier_adapters.is_empty()
            || !p.researcher_search.is_empty()
            || !p.verifier_search.is_empty()
        {
            return Err(EngineError::InvalidRequest);
        }
        return Ok(());
    }
    if p.version != 4
        || !p.primary_adapter.is_empty()
        || !p.replacement_adapter.is_empty()
        || !p.researcher_adapters.is_empty()
        || !p.verifier_adapters.is_empty()
        || panels == 0
        || p.attempt_timeout_ms > SEARCH_TIMEOUT_LIMIT_MS
    {
        return Err(EngineError::InvalidRequest);
    }
    if !p.researcher_search.is_empty() {
        return validate_research_search(p, panels);
    }
    if !p.verifier_search.is_empty()
        || p.primary_panel_index >= panels
        || !matches!(p.max_attempts, 1 | 2)
    {
        return Err(EngineError::InvalidRequest);
    }
    match (p.max_attempts, p.replacement_panel_index) {
        (2, Some(i)) if i < panels => Ok(()),
        (1, None) => Ok(()),
        _ => Err(EngineError::InvalidRequest),
    }
}
fn validate_research_search(p: &SearchPolicy, panels: usize) -> Result<(), EngineError> {
    if p.researcher_search.len() != panels
        || p.max_attempts != 1
        || p.replacement_panel_index.is_some()
        || !p.researcher_search.iter().any(|s| *s)
        || p.require_evidence && p.researcher_search.iter().any(|s| !*s)
        || p.verifier_search.len() > VERIFICATION_ROUNDS_LIMIT
        || p.verifier_search.first() == Some(&false)
        || p.verifier_search.get(1) == Some(&true)
    {
        return Err(EngineError::InvalidRequest);
    }
    Ok(())
}
