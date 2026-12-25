//! Bounded rolling scheduling; errors and quorum cutoff first cancel and then collect usage from all started attempts.
use super::content::CandidateIdentity;
use super::runner::{Stage, build_invocation, invoke_model, validate_citations};
use super::validation::{generated_protocol, search_requested};
use super::*;
use futures_util::{FutureExt, StreamExt, future::BoxFuture, stream::FuturesUnordered};
use std::{collections::BTreeSet, sync::Arc};

const TOOL_CANDIDATE_INSTRUCTION: &str = "Give brief advice about the next tool decision and its necessary arguments. If no tool is needed, say so briefly. You have no tools. Do not simulate calls or results, restate the conversation, or write the final answer.";

#[derive(Default)]
pub(crate) struct PanelResult {
    pub outputs: Vec<String>,
    pub content_candidates: Vec<CandidateIdentity>,
    pub citations: Vec<Citation>,
    pub degraded: bool,
}
struct PanelOutcome {
    index: usize,
    id: String,
    searched: bool,
    tool_candidate: bool,
    outcome: InvocationOutcome,
    capture: Option<Arc<InvocationContent>>,
}
struct PanelOutput {
    output: String,
    source: Option<CandidateIdentity>,
}
struct PanelJob {
    index: usize,
    id: String,
    text_fallback: bool,
}
struct Panels {
    pending: FuturesUnordered<BoxFuture<'static, PanelOutcome>>,
    context: RunContext,
    outputs: Vec<Option<PanelOutput>>,
    citations: Vec<Citation>,
    failed: bool,
    output_limit_missing: bool,
    search_succeeded: bool,
    search_resolved: bool,
    seen: BTreeSet<String>,
}
impl Panels {
    fn new(ctx: &RunContext, count: usize) -> Self {
        Self {
            pending: FuturesUnordered::new(),
            context: ctx.child(),
            outputs: (0..count).map(|_| None).collect(),
            citations: Vec::new(),
            failed: false,
            output_limit_missing: false,
            search_succeeded: false,
            search_resolved: false,
            seen: BTreeSet::new(),
        }
    }
    fn succeeded(&self) -> usize {
        self.outputs.iter().filter(|v| v.is_some()).count()
    }
    fn id(&mut self, engine: &Engine) -> Result<String, EngineError> {
        let id = (engine.ids)()?;
        if id.is_empty() || !self.seen.insert(id.clone()) {
            return Err(EngineError::Internal(
                "invalid or duplicate panel attempt id".into(),
            ));
        }
        Ok(id)
    }
    fn cutoff(&self, r: &RunRequest) -> bool {
        r.plan.composition_mode
            && search_requested(r)
            && !r.plan.search.require_evidence
            && self.search_resolved
            && self.succeeded() >= r.plan.quorum
    }
}
impl Engine {
    pub(crate) async fn run_panels(
        &self,
        ctx: &RunContext,
        execution: &mut Execution,
        r: &RunRequest,
    ) -> Result<PanelResult, EngineError> {
        let mut state = Panels::new(ctx, r.plan.panel_models.len());
        let result = self.panel_waves(ctx, execution, r, &mut state).await;
        if result.is_err() {
            let drain = self.drain_panels(ctx, execution, r, &mut state).await;
            drain?;
        }
        result?;
        if let Some(error) = ctx.error() {
            return Err(error);
        }
        let mut outputs = std::mem::take(&mut state.outputs)
            .into_iter()
            .flatten()
            .collect::<Vec<_>>();
        self.search_replacement(ctx, execution, r, &mut state, &mut outputs)
            .await?;
        if state.output_limit_missing {
            return Err(EngineError::ModelOutputLimitMissing);
        }
        if outputs.len() < r.plan.quorum {
            return Err(EngineError::QuorumNotMet);
        }
        let mut result = PanelResult {
            outputs: Vec::with_capacity(outputs.len()),
            citations: state.citations,
            degraded: state.failed,
            ..PanelResult::default()
        };
        for entry in outputs {
            result.outputs.push(entry.output);
            result.content_candidates.extend(entry.source);
        }
        Ok(result)
    }
    async fn panel_waves(
        &self,
        ctx: &RunContext,
        e: &mut Execution,
        r: &RunRequest,
        state: &mut Panels,
    ) -> Result<(), EngineError> {
        let mut ids = Vec::with_capacity(state.outputs.len());
        for _ in 0..state.outputs.len() {
            ids.push(state.id(self)?)
        }
        let mut next = 0;
        while next < ids.len() && state.pending.len() < r.plan.budget.max_parallel_panels {
            self.start_panel(
                ctx,
                e,
                r,
                state,
                PanelJob {
                    index: next,
                    id: ids[next].clone(),
                    text_fallback: false,
                },
            )
            .await?;
            next += 1
        }
        while let Some(outcome) = state.pending.next().await {
            self.finish_panel(ctx, e, r, state, outcome).await?;
            if state.cutoff(r) {
                self.drain_panels(ctx, e, r, state).await?;
                break;
            }
            if state.context.error().is_none() && next < ids.len() {
                self.start_panel(
                    ctx,
                    e,
                    r,
                    state,
                    PanelJob {
                        index: next,
                        id: ids[next].clone(),
                        text_fallback: false,
                    },
                )
                .await?;
                next += 1
            }
        }
        if r.plan.mode == PLAN_MODE_ACCURACY_RESEARCH_V2 {
            self.retry_researchers(ctx, e, r, state).await?
        }
        Ok(())
    }
    async fn start_panel(
        &self,
        ctx: &RunContext,
        e: &mut Execution,
        r: &RunRequest,
        state: &mut Panels,
        job: PanelJob,
    ) -> Result<(), EngineError> {
        let role = if r.plan.mode == PLAN_MODE_ACCURACY_RESEARCH_V2 {
            Role::Researcher
        } else {
            Role::Panel
        };
        let search = search_requested(r)
            && if role == Role::Researcher {
                !job.text_fallback
                    && r.plan
                        .search
                        .researcher_search
                        .get(job.index)
                        .copied()
                        .unwrap_or(false)
            } else {
                job.index == r.plan.search.primary_panel_index
            };
        let stage = Stage {
            role,
            model: r.plan.panel_models[job.index].clone(),
            prompt: r.plan.prompts.researcher.clone(),
            search,
            live: true,
            ..Stage::default()
        };
        let mut invocation = build_invocation(r, e, &job.id, &stage);
        let tool_candidate = role == Role::Panel
            && r.plan.composition_mode
            && r.execution_version == 9
            && !search
            && r.native_request["tools"]
                .as_array()
                .is_some_and(|tools| !tools.is_empty());
        if tool_candidate {
            invocation.instruction = TOOL_CANDIDATE_INSTRUCTION.into();
            let configured_limit = i64::from(self.composition_tool_candidate_max_output_tokens);
            let request_limit = invocation.max_output_tokens;
            let model_limit = r.tool_candidate_output_limits.get(&stage.model).copied();
            let existing_limit = model_limit
                .into_iter()
                .chain((request_limit > 0).then_some(request_limit))
                .min();
            if configured_limit > 0
                && let Some(limit) = existing_limit
            {
                invocation.max_output_tokens = configured_limit.min(limit);
                invocation.use_model_output_defaults = false;
            }
        }
        self.start(ctx, e, &invocation).await?;
        let invoke_ctx = if search && r.plan.search.attempt_timeout_ms > 0 {
            state.context.with_timeout(std::time::Duration::from_millis(
                r.plan.search.attempt_timeout_ms,
            ))
        } else {
            state.context.clone()
        };
        let invoker = self.invoker.clone();
        let capture = invocation.content_capture.clone();
        state.pending.push(
            async move {
                let outcome = invoke_model(invoker.as_ref(), invoke_ctx, invocation).await;
                PanelOutcome {
                    index: job.index,
                    id: job.id,
                    searched: search,
                    tool_candidate,
                    outcome,
                    capture,
                }
            }
            .boxed(),
        );
        Ok(())
    }
    async fn finish_panel(
        &self,
        ctx: &RunContext,
        e: &mut Execution,
        r: &RunRequest,
        state: &mut Panels,
        mut p: PanelOutcome,
    ) -> Result<(), EngineError> {
        if p.tool_candidate
            && p.outcome.error.is_none()
            && (p.outcome.response.output_limit_reached
                || p.outcome.response.responses_incomplete_details.is_some())
        {
            p.outcome.error = Some(EngineError::Invocation(
                "incomplete tool candidate advice".into(),
            ));
        }
        if p.outcome.error.is_none() && p.searched {
            if validate_citations(
                &p.outcome.response.citations,
                &p.id,
                &p.outcome.response.usage.provider,
            )
            .is_err()
                || r.plan.search.require_evidence && p.outcome.response.citations.is_empty()
            {
                p.outcome.error = Some(EngineError::SearchFailed)
            } else {
                state.search_succeeded = true;
                state.citations.extend(p.outcome.response.citations.clone());
            }
        }
        if let Some(error) = &p.outcome.error {
            state.failed = true;
            state.output_limit_missing |= *error == EngineError::ModelOutputLimitMissing
        }
        self.finish_attempt(ctx, e, &p.id, &p.outcome).await?;
        if p.outcome.error.is_none() {
            state.outputs[p.index] = Some(self.panel_output(p.outcome.response.output, p.capture));
        }
        if search_requested(r) && p.index == r.plan.search.primary_panel_index {
            state.search_resolved = true
        }
        Ok(())
    }
    fn panel_output(&self, output: String, capture: Option<Arc<InvocationContent>>) -> PanelOutput {
        let source = capture.map(|capture| {
            self.record_content(&capture, &output, None, &[], &[]);
            capture.candidate()
        });
        PanelOutput { output, source }
    }
    async fn drain_panels(
        &self,
        ctx: &RunContext,
        e: &mut Execution,
        r: &RunRequest,
        state: &mut Panels,
    ) -> Result<(), EngineError> {
        state.context.cancel.cancel();
        let mut error = None;
        while let Some(p) = state.pending.next().await {
            if let Err(e) = self.finish_panel(ctx, e, r, state, p).await {
                error.get_or_insert(e);
            }
        }
        match error {
            Some(e) => Err(e),
            None => Ok(()),
        }
    }
    async fn retry_researchers(
        &self,
        ctx: &RunContext,
        e: &mut Execution,
        r: &RunRequest,
        state: &mut Panels,
    ) -> Result<(), EngineError> {
        let budget = r
            .plan
            .budget
            .max_attempts
            .saturating_sub(r.plan.verification_rounds + 1);
        let mut started = r.plan.panel_models.len();
        while state.succeeded() < r.plan.quorum && started < budget {
            let indexes = state
                .outputs
                .iter()
                .enumerate()
                .filter(|(_, v)| v.is_none())
                .map(|(i, _)| i)
                .take(r.plan.budget.max_parallel_panels.min(budget - started))
                .collect::<Vec<_>>();
            if indexes.is_empty() {
                break;
            }
            for index in indexes {
                let id = state.id(self)?;
                self.start_panel(
                    ctx,
                    e,
                    r,
                    state,
                    PanelJob {
                        index,
                        id,
                        text_fallback: true,
                    },
                )
                .await?;
                started += 1
            }
            while let Some(p) = state.pending.next().await {
                self.finish_panel(ctx, e, r, state, p).await?;
                if state.succeeded() >= r.plan.quorum && !state.pending.is_empty() {
                    self.drain_panels(ctx, e, r, state).await?;
                    break;
                }
            }
        }
        Ok(())
    }
    async fn search_replacement(
        &self,
        ctx: &RunContext,
        e: &mut Execution,
        r: &RunRequest,
        state: &mut Panels,
        outputs: &mut Vec<PanelOutput>,
    ) -> Result<(), EngineError> {
        if r.plan.mode == PLAN_MODE_ACCURACY_RESEARCH_V2
            || !search_requested(r)
            || state.search_succeeded
        {
            return Ok(());
        }
        if !r.plan.search.require_evidence && outputs.len() >= r.plan.quorum {
            state.failed = true;
            return Ok(());
        }
        let Some(index) = r
            .plan
            .search
            .replacement_panel_index
            .filter(|_| r.plan.search.max_attempts >= 2)
        else {
            if r.plan.search.require_evidence {
                return Err(EngineError::SearchFailed);
            }
            state.failed = true;
            return Ok(());
        };
        let stage = Stage {
            role: Role::Panel,
            model: r.plan.panel_models[index].clone(),
            search: true,
            ..Stage::default()
        };
        let id = (self.ids)()?;
        let mut invocation = build_invocation(r, e, &id, &stage);
        invocation.protocol = generated_protocol(r, Role::Panel, &stage.model, true);
        self.start_direct(ctx, e, &invocation).await?;
        let invoke_ctx = if r.plan.search.attempt_timeout_ms > 0 {
            ctx.with_timeout(std::time::Duration::from_millis(
                r.plan.search.attempt_timeout_ms,
            ))
        } else {
            ctx.clone()
        };
        let capture = invocation.content_capture.clone();
        let mut outcome = invoke_model(self.invoker.as_ref(), invoke_ctx, invocation).await;
        let invalid = outcome.error.is_some()
            || validate_citations(
                &outcome.response.citations,
                &id,
                &outcome.response.usage.provider,
            )
            .is_err()
            || r.plan.search.require_evidence && outcome.response.citations.is_empty();
        if invalid {
            state.output_limit_missing |=
                outcome.error == Some(EngineError::ModelOutputLimitMissing);
            outcome.error = Some(EngineError::SearchFailed)
        }
        self.finish_attempt(ctx, e, &id, &outcome).await?;
        state.failed = true;
        if invalid {
            if r.plan.search.require_evidence {
                return Err(EngineError::SearchFailed);
            }
        } else {
            outputs.push(self.panel_output(outcome.response.output, capture));
            state.citations = outcome.response.citations
        }
        Ok(())
    }
}
