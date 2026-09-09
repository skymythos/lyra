//! Redis-backed quota runtime coordinator.
//!
//! The request path never calls this adapter. One process-local quota actor
//! owns all calls and applies the returned grants to the local manager.

use std::collections::HashMap;

use sha2::{Digest as _, Sha256};
use thiserror::Error;

use crate::quota::{
    CONTRACT_VERSION, CoordinatorUsageSnapshot, Grant, ResourceUsageSnapshot, Scope, SyncEntry,
    SyncRequest, SyncResponse,
};

use super::redis_identity::RedisIdentityStore;

const LEASE_MS: i64 = 10_000;
const SYNC_LUA: &str = include_str!("redis_quota_v4.lua");

#[derive(Clone)]
pub(crate) struct RedisQuotaCoordinator {
    redis: RedisIdentityStore,
}

#[derive(Clone, Debug)]
struct Authority {
    workspace_id: i64,
    generation: i64,
    rpm: i64,
    tpm: i64,
    concurrency: i64,
}

impl RedisQuotaCoordinator {
    pub(crate) fn new(redis: RedisIdentityStore) -> Self {
        Self { redis }
    }

    pub(crate) async fn sync(
        &self,
        request: &SyncRequest,
    ) -> Result<SyncResponse, RedisQuotaError> {
        validate_request(request)?;
        let body = serde_json::to_vec(request).map_err(|_| RedisQuotaError::Protocol)?;
        let fingerprint = digest_hex(&body, 32);
        let owner = digest_hex(request.instance_id.as_bytes(), 16);
        let mut authorities = HashMap::<i64, (Authority, Authority)>::new();
        for entry in &request.entries {
            let authority_id = authority_apikey_id(entry)?;
            if authorities.contains_key(&authority_id) {
                continue;
            }
            let raw: HashMap<String, String> = self
                .redis
                .backend
                .command(redis::cmd("HGETALL").arg(format!("rl:apikey:{authority_id}:cfg")))
                .await
                .map_err(|_| RedisQuotaError::Transport)?;
            authorities.insert(authority_id, parse_authorities(authority_id, &raw)?);
        }

        let mut grouped = HashMap::<i64, Vec<usize>>::new();
        for (index, entry) in request.entries.iter().enumerate() {
            grouped
                .entry(authority_apikey_id(entry)?)
                .or_default()
                .push(index);
        }
        let mut grants: Vec<Option<Grant>> = (0..request.entries.len()).map(|_| None).collect();
        let mut server_time_ms = 0;
        for (authority_id, indexes) in grouped {
            if indexes.len() != 2
                || request.entries[indexes[0]].scope == request.entries[indexes[1]].scope
            {
                continue;
            }
            let (apikey, workspace) = authorities
                .get(&authority_id)
                .ok_or(RedisQuotaError::Protocol)?;
            let mut pair_grants = Vec::with_capacity(2);
            let mut commands = Vec::with_capacity(2);
            for index in &indexes {
                let entry = &request.entries[*index];
                let authority = match entry.scope {
                    Scope::ApiKey => apikey,
                    Scope::Workspace => workspace,
                };
                validate_entry_identity(entry, authority, authority_id)?;
                let grant = base_grant(request, entry, authority.generation);
                commands.push(sync_command(
                    &state_keys(entry, authority)?,
                    request,
                    entry,
                    authority,
                    &grant.grant_id,
                    &owner,
                    &fingerprint,
                ));
                pair_grants.push(grant);
            }
            let results: Vec<Vec<String>> = self
                .redis
                .backend
                .atomic_commands(commands)
                .await
                .map_err(|_| RedisQuotaError::Transport)?;
            if results.len() != pair_grants.len() {
                return Err(RedisQuotaError::Protocol);
            }
            for ((index, mut grant), raw) in indexes.into_iter().zip(pair_grants).zip(results) {
                apply_script_result(&mut grant, &raw)?;
                server_time_ms = server_time_ms.max(parse_i64(&raw, 7)?);
                grants[index] = Some(grant);
            }
        }

        for (index, entry) in request.entries.iter().enumerate() {
            if grants[index].is_some() {
                continue;
            }
            let authority_id = authority_apikey_id(entry)?;
            let (apikey, workspace) = authorities
                .get(&authority_id)
                .ok_or(RedisQuotaError::Protocol)?;
            let authority = match entry.scope {
                Scope::ApiKey => apikey,
                Scope::Workspace => workspace,
            };
            validate_entry_identity(entry, authority, authority_id)?;
            let mut grant = base_grant(request, entry, authority.generation);
            let keys = state_keys(entry, authority)?;
            let mut command = sync_command(
                &keys,
                request,
                entry,
                authority,
                &grant.grant_id,
                &owner,
                &fingerprint,
            );
            let raw: Vec<String> = self
                .redis
                .backend
                .command(&mut command)
                .await
                .map_err(|_| RedisQuotaError::Transport)?;
            apply_script_result(&mut grant, &raw)?;
            server_time_ms = server_time_ms.max(parse_i64(&raw, 7)?);
            grants[index] = Some(grant);
        }
        Ok(SyncResponse {
            contract_version: CONTRACT_VERSION,
            ack_sequence: request.sequence,
            server_time_ms,
            grants: grants
                .into_iter()
                .collect::<Option<Vec<_>>>()
                .ok_or(RedisQuotaError::Protocol)?,
        })
    }
}

fn base_grant(request: &SyncRequest, entry: &SyncEntry, generation: i64) -> Grant {
    Grant {
        grant_id: grant_id(request, entry, generation),
        scope: entry.scope,
        identity: entry.identity.clone(),
        generation,
        rpm: 0,
        tpm: 0,
        concurrency: 0,
        overdraft_rpm: 0,
        overdraft_tpm: 0,
        overdraft_concurrency: 0,
        expires_at_ms: 0,
        usage: None,
    }
}

fn state_keys(entry: &SyncEntry, authority: &Authority) -> Result<[String; 3], RedisQuotaError> {
    let identity_id = identity_id(&entry.identity, entry.scope)?;
    let state_key = format!(
        "rl:quota:{{ws:{}}}:{}:{identity_id}",
        authority.workspace_id,
        scope_name(entry.scope)
    );
    Ok([
        state_key.clone(),
        format!("{state_key}:grants"),
        format!("{state_key}:expiry"),
    ])
}

fn sync_command(
    keys: &[String; 3],
    request: &SyncRequest,
    entry: &SyncEntry,
    authority: &Authority,
    grant_id: &str,
    owner: &str,
    fingerprint: &str,
) -> redis::Cmd {
    let mut command = redis::cmd("EVAL");
    command
        .arg(SYNC_LUA)
        .arg(keys.len())
        .arg(keys)
        .arg(grant_id)
        .arg(owner)
        .arg(authority.generation)
        .arg(authority.rpm)
        .arg(authority.tpm)
        .arg(authority.concurrency)
        .arg(entry.used_requests_delta)
        .arg(entry.estimated_tokens_delta)
        .arg(entry.actual_tokens_delta)
        .arg(entry.emergency_requests_delta)
        .arg(entry.emergency_tokens_delta)
        .arg(entry.inflight)
        .arg(entry.demand_requests)
        .arg(entry.demand_tokens)
        .arg(entry.available_rpm)
        .arg(entry.available_tpm)
        .arg(entry.allocated_concurrency)
        .arg(entry.refund_tokens_delta)
        .arg(entry.debt_tokens_delta)
        .arg(entry.available_overdraft_rpm)
        .arg(entry.available_overdraft_tpm)
        .arg(entry.overdraft_concurrency)
        .arg(entry.overdraft_requests_delta)
        .arg(entry.overdraft_tokens_delta)
        .arg(entry.overdraft_refund_delta)
        .arg(entry.overdraft_debt_delta)
        .arg(entry.want_rpm)
        .arg(entry.want_tpm)
        .arg(entry.want_concurrency)
        .arg(LEASE_MS)
        .arg(entry.observed_requests_delta)
        .arg(request.sequence)
        .arg(fingerprint)
        .arg(entry.demand_input_tokens)
        .arg(entry.want_input_tpm)
        .arg(entry.generation)
        .arg(if is_stale(entry, authority) { 0 } else { 1 });
    command
}

fn apply_script_result(grant: &mut Grant, raw: &[String]) -> Result<(), RedisQuotaError> {
    if raw.len() != 22 {
        return Err(RedisQuotaError::Protocol);
    }
    grant.rpm = parse_i64(raw, 0)?;
    grant.tpm = parse_i64(raw, 1)?;
    grant.concurrency = parse_i64(raw, 2)?;
    grant.overdraft_rpm = parse_i64(raw, 3)?;
    grant.overdraft_tpm = parse_i64(raw, 4)?;
    grant.overdraft_concurrency = parse_i64(raw, 5)?;
    grant.expires_at_ms = parse_i64(raw, 6)?;
    let rpm_observed = parse_i64(raw, 10)?;
    let tpm_observed = parse_i64(raw, 15)?;
    grant.usage = Some(CoordinatorUsageSnapshot {
        snapshot_at_ms: parse_i64(raw, 7)?,
        rpm: ResourceUsageSnapshot {
            total_limit: parse_i64(raw, 8)?,
            current_usage: parse_i64(raw, 9)?,
            observed_usage: Some(rpm_observed),
            available: parse_i64(raw, 11)?,
            reserved: parse_i64(raw, 12)?,
            snapshot_at_ms: 0,
        },
        tpm: ResourceUsageSnapshot {
            total_limit: parse_i64(raw, 13)?,
            current_usage: parse_i64(raw, 14)?,
            observed_usage: Some(tpm_observed),
            available: parse_i64(raw, 16)?,
            reserved: parse_i64(raw, 17)?,
            snapshot_at_ms: 0,
        },
        concurrency: ResourceUsageSnapshot {
            total_limit: parse_i64(raw, 18)?,
            current_usage: parse_i64(raw, 19)?,
            observed_usage: None,
            available: parse_i64(raw, 20)?,
            reserved: parse_i64(raw, 21)?,
            snapshot_at_ms: 0,
        },
    });
    Ok(())
}

fn parse_authorities(
    apikey_id: i64,
    raw: &HashMap<String, String>,
) -> Result<(Authority, Authority), RedisQuotaError> {
    if raw.get("status").map(String::as_str) != Some("active") {
        return Err(RedisQuotaError::Configuration);
    }
    let workspace_id = field_i64(raw, "workspace_id")?;
    if workspace_id <= 0 {
        return Err(RedisQuotaError::Configuration);
    }
    let generation = field_i64(raw, "rate_limit_version")?;
    let apikey = Authority {
        workspace_id,
        generation,
        rpm: field_i64(raw, "apikey_rpm_limit")?,
        tpm: field_i64(raw, "apikey_tpm_limit")?,
        concurrency: field_i64(raw, "apikey_concurrency_limit")?,
    };
    let workspace = Authority {
        workspace_id,
        generation,
        rpm: field_i64(raw, "workspace_rpm_limit")?,
        tpm: field_i64(raw, "workspace_tpm_limit")?,
        concurrency: field_i64(raw, "workspace_concurrency_limit")?,
    };
    if [
        apikey.rpm,
        apikey.tpm,
        apikey.concurrency,
        workspace.rpm,
        workspace.tpm,
        workspace.concurrency,
    ]
    .into_iter()
    .any(|value| value < 0)
        || apikey_id <= 0
    {
        return Err(RedisQuotaError::Configuration);
    }
    Ok((apikey, workspace))
}

fn validate_request(request: &SyncRequest) -> Result<(), RedisQuotaError> {
    if request.contract_version != CONTRACT_VERSION
        || request.sequence == 0
        || request.instance_id.trim().is_empty()
        || request.entries.len() > 512
    {
        return Err(RedisQuotaError::Protocol);
    }
    Ok(())
}

fn authority_apikey_id(entry: &SyncEntry) -> Result<i64, RedisQuotaError> {
    let identity = if entry.authority_identity.trim().is_empty() && entry.scope == Scope::ApiKey {
        &entry.identity
    } else {
        &entry.authority_identity
    };
    parse_prefixed_id(identity, "apikey")
}

fn validate_entry_identity(
    entry: &SyncEntry,
    authority: &Authority,
    authority_id: i64,
) -> Result<(), RedisQuotaError> {
    match entry.scope {
        Scope::ApiKey if identity_id(&entry.identity, entry.scope)? != authority_id => {
            Err(RedisQuotaError::Configuration)
        }
        Scope::Workspace
            if identity_id(&entry.identity, entry.scope)? != authority.workspace_id =>
        {
            Err(RedisQuotaError::Configuration)
        }
        _ => Ok(()),
    }
}

fn identity_id(identity: &str, scope: Scope) -> Result<i64, RedisQuotaError> {
    parse_prefixed_id(identity, scope_name(scope))
}

fn parse_prefixed_id(identity: &str, prefix: &str) -> Result<i64, RedisQuotaError> {
    let value = identity
        .strip_prefix(prefix)
        .and_then(|value| value.strip_prefix(':'))
        .ok_or(RedisQuotaError::Protocol)?;
    let parsed = value
        .parse::<i64>()
        .map_err(|_| RedisQuotaError::Protocol)?;
    if parsed <= 0 || identity != format!("{prefix}:{parsed}") {
        return Err(RedisQuotaError::Protocol);
    }
    Ok(parsed)
}

fn is_stale(entry: &SyncEntry, authority: &Authority) -> bool {
    entry.generation != authority.generation
        || entry.rpm_limit != authority.rpm
        || entry.tpm_limit != authority.tpm
        || entry.concurrency_limit != authority.concurrency
}

fn field_i64(raw: &HashMap<String, String>, field: &'static str) -> Result<i64, RedisQuotaError> {
    raw.get(field)
        .ok_or(RedisQuotaError::Configuration)?
        .parse()
        .map_err(|_| RedisQuotaError::Configuration)
}

fn parse_i64(raw: &[String], index: usize) -> Result<i64, RedisQuotaError> {
    raw.get(index)
        .ok_or(RedisQuotaError::Protocol)?
        .parse()
        .map_err(|_| RedisQuotaError::Protocol)
}

fn grant_id(request: &SyncRequest, entry: &SyncEntry, generation: i64) -> String {
    digest_hex(
        format!(
            "{}:{}:{}:{generation}",
            request.instance_id,
            scope_name(entry.scope),
            entry.identity
        )
        .as_bytes(),
        16,
    )
}

fn digest_hex(input: &[u8], bytes: usize) -> String {
    let digest = Sha256::digest(input);
    digest[..bytes]
        .iter()
        .map(|byte| format!("{byte:02x}"))
        .collect()
}

const fn scope_name(scope: Scope) -> &'static str {
    match scope {
        Scope::ApiKey => "apikey",
        Scope::Workspace => "workspace",
    }
}

#[derive(Clone, Copy, Debug, Error, Eq, PartialEq)]
pub(crate) enum RedisQuotaError {
    #[error("Redis quota transport failed")]
    Transport,
    #[error("Redis quota configuration is invalid")]
    Configuration,
    #[error("Redis quota protocol failed")]
    Protocol,
}
