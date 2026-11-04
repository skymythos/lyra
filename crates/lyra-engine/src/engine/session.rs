use super::*;
use std::time::Duration;
/// Source: Go SessionTTL, consistent with the Redis session Lua expiration.
pub const SESSION_TTL: Duration = Duration::from_secs(24 * 60 * 60);
/// Source: Go sessionWriteTimeout / clientSessionLease; writes are independent of request cancellation but must be bounded.
pub(crate) const SESSION_WRITE_TIMEOUT: Duration = Duration::from_secs(3);
const CLIENT_LEASE_DEFAULT: Duration = Duration::from_secs(15 * 60);
const CLIENT_LEASE_GRACE: Duration = Duration::from_secs(30);
const SESSION_ID_LIMIT: usize = 128;
const SCOPE_ID_LIMIT: usize = 256;
fn valid_scope(s: &str) -> bool {
    s.starts_with("apikey:") && s.len() > "apikey:".len() && s.len() <= SCOPE_ID_LIMIT
}
fn valid_id(s: &str) -> bool {
    !s.is_empty()
        && s.len() <= SESSION_ID_LIMIT
        && s.bytes()
            .all(|b| b.is_ascii_alphanumeric() || b == b'_' || b == b'-')
}
pub(crate) fn valid_session(s: &SessionRef) -> bool {
    valid_scope(&s.scope_id)
        && valid_id(&s.session_id)
        && valid_id(&s.turn_id)
        && (s.parent_turn_id.is_empty() || valid_id(&s.parent_turn_id))
        && s.turn_id != s.parent_turn_id
}
pub(crate) fn valid_client_session(s: &ClientSessionRef) -> bool {
    s.version == 1
        && valid_scope(&s.scope_id)
        && s.session_id.len() == 64
        && s.session_id
            .bytes()
            .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
}
fn lease(ctx: &RunContext) -> Duration {
    ctx.deadline
        .map(|d| d.saturating_duration_since(tokio::time::Instant::now()) + CLIENT_LEASE_GRACE)
        .filter(|v| *v > CLIENT_LEASE_GRACE)
        .unwrap_or(CLIENT_LEASE_DEFAULT)
}
impl Engine {
    pub(crate) async fn claim_client(
        &self,
        ctx: &RunContext,
        r: &mut RunRequest,
    ) -> Result<(), EngineError> {
        let Some(reference) = r.client_session.clone() else {
            return Ok(());
        };
        let store = self
            .client_sessions
            .as_ref()
            .ok_or(EngineError::SessionStoreUnavailable)?;
        let record = store
            .claim_client(
                ctx.with_timeout(SESSION_WRITE_TIMEOUT),
                reference,
                r.parent_request_id.clone(),
                lease(ctx),
            )
            .await?;
        r.client_claimed = record.status == "inflight";
        if record.status == "succeeded" && !valid_client_binding(r, &record) {
            return Err(EngineError::SessionParentUnavailable);
        }
        if r.affinity.is_none() {
            r.affinity = record.affinity.clone()
        }
        r.client_binding = record;
        Ok(())
    }
    pub(crate) async fn finish_client(
        &self,
        ctx: &RunContext,
        r: &RunRequest,
        outcome: &mut RunOutcome,
    ) {
        if !r.client_claimed {
            return;
        }
        let (Some(reference), Some(store)) = (r.client_session.clone(), &self.client_sessions)
        else {
            return;
        };
        let mut record = ClientSessionRecord {
            status: "failed".into(),
            ..ClientSessionRecord::default()
        };
        if outcome.error.is_none() {
            super::affinity::result_affinity(&mut outcome.result, r);
            record = ClientSessionRecord {
                status: "succeeded".into(),
                model: outcome.result.metadata.selected_model.clone(),
                protocol: r.public_protocol.clone(),
                mode: r.plan.mode.clone(),
                affinity: outcome.result.affinity.clone(),
            };
            if record.model.is_empty() && r.plan.composition_mode {
                record.model = r.plan.synthesizer_model.clone()
            }
        }
        if let Err(error) = store
            .finish_client(
                ctx.detached().with_timeout(SESSION_WRITE_TIMEOUT),
                reference.clone(),
                r.parent_request_id.clone(),
                record,
            )
            .await
            && outcome.error.is_none()
        {
            outcome.result.execution.status = Status::Failed;
            outcome.error = Some(error);
        } // Go's deferred failed cleanup is guarded by the store's atomic owner/status condition and must not overwrite success.
        let _ = store
            .finish_client(
                ctx.detached().with_timeout(SESSION_WRITE_TIMEOUT),
                reference,
                r.parent_request_id.clone(),
                ClientSessionRecord {
                    status: "failed".into(),
                    ..ClientSessionRecord::default()
                },
            )
            .await;
    }
}
fn valid_client_binding(r: &RunRequest, record: &ClientSessionRecord) -> bool {
    if record.protocol != r.public_protocol || record.mode != r.plan.mode || record.model.is_empty()
    {
        return false;
    }
    if r.plan.mode == PLAN_MODE_AUTO_V1 {
        return super::auto::eligible(r)
            .iter()
            .any(|c| c.model == record.model);
    }
    r.plan.composition_mode && r.plan.synthesizer_model == record.model
}
